package rueidis

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"testing"
	"time"
)

func reviewSlotsEntry(start, end int64, nodes ...[2]any) RedisMessage {
	v := []RedisMessage{{typ: ':', intlen: start}, {typ: ':', intlen: end}}
	for _, n := range nodes {
		v = append(v, slicemsg('*', []RedisMessage{strmsg('+', n[0].(string)), {typ: ':', intlen: n[1].(int64)}, strmsg('+', "")}))
	}
	return slicemsg('*', v)
}

func reviewClient(shards, slots RedisResult) *clusterClient {
	opt := &ClientOption{InitAddress: []string{"seed:0"}, ConnWriteTimeout: time.Second}
	makeConn := func(dst string, _ *ClientOption) conn {
		return &mockConn{AddrFn: func() string { return dst }, VersionFn: func() int { return 8 }, DoFn: func(cmd Completed) RedisResult {
			if cmd.Commands()[1] == "SHARDS" {
				return shards
			}
			return slots
		}}
	}
	c := &clusterClient{opt: opt, connFn: makeConn, conns: make(map[string]connrole), retry: true}
	c.conns["seed:0"] = connrole{conn: makeConn("seed:0", opt)}
	return c
}

// Shard A (0-8191) is mid-failover: two online primaries. Shard B (8192-16383) has a failed
// primary and an online replica. Redis CLUSTER SLOTS still lists B's failed primary as owner.
var reviewShards = NewResult(slicemsg('*', []RedisMessage{
	testShard([][2]int64{{0, 8191}}, testShardNode{endpoint: "old", role: "master", health: "online", port: 7000}, testShardNode{endpoint: "new", role: "master", health: "online", port: 7001}),
	testShard([][2]int64{{8192, 16383}}, testShardNode{endpoint: "dead", role: "master", health: "fail", port: 7002}, testShardNode{endpoint: "rep", role: "replica", health: "online", port: 7003}),
}), nil)

func TestReviewAmbiguousFallbackRoutesWritesToFailedPrimary(t *testing.T) {
	slots := NewResult(slicemsg('*', []RedisMessage{
		reviewSlotsEntry(0, 8191, [2]any{"new", int64(7001)}),
		reviewSlotsEntry(8192, 16383, [2]any{"dead", int64(7002)}, [2]any{"rep", int64(7003)}),
	}), nil)
	c := reviewClient(reviewShards, slots)
	if err := c._refresh(); err != nil {
		t.Fatal(err)
	}
	if p := c._pick(9000, false); p != nil {
		t.Fatalf("write for shard B routed to %s; SHARDS says its primary failed", p.Addr())
	}
}

func TestReviewAmbiguousFallbackErrorFailsRefresh(t *testing.T) {
	for name, failure := range map[string]RedisResult{
		"network": NewErrorResult(errors.New("i/o timeout")),
		"redis":   NewResult(strmsg('-', "NOPERM CLUSTER SLOTS"), nil),
	} {
		t.Run(name, func(t *testing.T) {
			c := reviewClient(reviewShards, failure)
			if err := c._refresh(); err != nil {
				t.Fatalf("refresh failed although the SHARDS reply was usable: %v", err)
			}
			if p := c._pick(100, false); p == nil || p.Addr() != "new:7001" {
				t.Fatalf("usable SHARDS route was lost: %v", p)
			}
			if p := c._pick(9000, false); p != nil {
				t.Fatalf("failed primary restored: %s", p.Addr())
			}
		})
	}
}

func TestReviewFallbackPreservesOtherShards(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing=%v", missing), func(t *testing.T) {
			ranges := [][2]int64{{0, 8191}}
			if missing {
				ranges = nil
			}
			shards := NewResult(slicemsg(typeArray, []RedisMessage{
				testShard(ranges, testShardNode{endpoint: "old", role: "master", health: "online", port: 7000}, testShardNode{endpoint: "new", role: "master", health: "online", port: 7001}),
				testShard([][2]int64{{8192, 16383}}, testShardNode{endpoint: "live", role: "master", health: "online", port: 7002}, testShardNode{endpoint: "stale", role: "replica", health: "online", port: 7003}),
			}), nil)
			// Even a SLOTS range that extends past the ambiguous shard cannot replace B.
			slots := NewResult(slicemsg(typeArray, []RedisMessage{reviewSlotsEntry(0, 16383, [2]any{"old", int64(7000)})}), nil)
			c := reviewClient(shards, slots)
			if err := c._refresh(); err != nil {
				t.Fatal(err)
			}
			if p := c._pick(100, false); p == nil || p.Addr() != "old:7000" {
				t.Fatalf("ambiguous owner: %v", p)
			}
			if p := c._pick(9000, false); p == nil || p.Addr() != "live:7002" {
				t.Fatalf("non-ambiguous owner changed: %v", p)
			}
		})
	}
}

func TestReviewPartialFallbackKeepsUnreplacedRanges(t *testing.T) {
	slots := NewResult(slicemsg(typeArray, []RedisMessage{reviewSlotsEntry(2000, 3999, [2]any{"old", int64(7000)})}), nil)
	c := reviewClient(reviewShards, slots)
	if err := c._refresh(); err != nil {
		t.Fatal(err)
	}
	for slot, want := range map[uint16]string{100: "new:7001", 3000: "old:7000", 6000: "new:7001"} {
		if p := c._pick(slot, false); p == nil || p.Addr() != want {
			t.Fatalf("slot %d: want %s, got %v", slot, want, p)
		}
	}
	if p := c._pick(9000, false); p != nil {
		t.Fatalf("failed primary restored: %s", p.Addr())
	}
}

func TestReviewFallbackKeepsReplicaReadsForFailedShard(t *testing.T) {
	slots := NewResult(slicemsg(typeArray, []RedisMessage{reviewSlotsEntry(0, 8191, [2]any{"old", int64(7000)}), reviewSlotsEntry(8192, 16383, [2]any{"dead", int64(7002)}, [2]any{"rep", int64(7003)})}), nil)
	c := reviewClient(reviewShards, slots)
	c.opt.SendToReplicas = func(cmd Completed) bool { return cmd.IsReadOnly() }
	c.opt.ReplicaSelector = func(uint16, []NodeInfo) int { return 0 }
	if err := c._refresh(); err != nil {
		t.Fatal(err)
	}
	if p := c._pick(9000, false); p != nil {
		t.Fatalf("write routed to %s", p.Addr())
	}
	if p := c._pick(9000, true); p == nil || p.Addr() != "rep:7003" {
		t.Fatalf("healthy replica lost: %v", p)
	}
}

func TestReviewFallbackUsesNodeIDWhenSlotsAndHostnameAreMissing(t *testing.T) {
	shard := testShard(nil, testShardNode{endpoint: "old", role: "master", health: "online", port: 7000}, testShardNode{endpoint: "?", role: "master", health: "online", port: 7001})
	ns := topologyField(shard, "nodes")
	for i, id := range []string{"old-id", "new-id"} {
		fields := append([]RedisMessage(nil), ns.values()[i].values()...)
		fields = append(fields, strmsg('+', "id"), strmsg('+', id))
		ns.values()[i] = slicemsg(typeMap, fields)
	}
	entry := reviewSlotsEntry(0, 8191, [2]any{"new-hostname", int64(7001)})
	v := entry.values()
	owner := v[2].values()
	owner[2] = strmsg('+', "new-id")
	c := reviewClient(NewResult(slicemsg(typeArray, []RedisMessage{shard}), nil), NewResult(slicemsg(typeArray, []RedisMessage{entry}), nil))
	if err := c._refresh(); err != nil {
		t.Fatal(err)
	}
	if p := c._pick(100, false); p == nil || p.Addr() != "new-hostname:7001" {
		t.Fatalf("new owner not identified by ID: %v", p)
	}
}

func TestReviewFallbackUsesTLSNodePorts(t *testing.T) {
	shards := []RedisMessage{
		testShard(nil, testShardNode{endpoint: "old", role: "master", health: "online", port: 7000}, testShardNode{endpoint: "new", role: "master", health: "online", port: 7001}),
		testShard([][2]int64{{8192, 16383}}, testShardNode{endpoint: "dead", role: "master", health: "fail", port: 7002}, testShardNode{endpoint: "rep", role: "replica", health: "online", port: 7003}),
	}
	for _, shard := range shards {
		ns := topologyField(shard, "nodes")
		for i, node := range ns.values() {
			port := topologyField(node, "port")
			fields := append([]RedisMessage(nil), node.values()...)
			fields = append(fields, strmsg('+', "tls-port"), RedisMessage{typ: typeInteger, intlen: port.intlen + 10000})
			ns.values()[i] = slicemsg(typeMap, fields)
		}
	}
	slots := NewResult(slicemsg(typeArray, []RedisMessage{reviewSlotsEntry(0, 8191, [2]any{"new", int64(17001)}), reviewSlotsEntry(8192, 16383, [2]any{"dead", int64(17002)}, [2]any{"rep", int64(17003)})}), nil)
	c := reviewClient(NewResult(slicemsg(typeArray, shards), nil), slots)
	c.opt.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if err := c._refresh(); err != nil {
		t.Fatal(err)
	}
	if p := c._pick(100, false); p == nil || p.Addr() != "new:17001" {
		t.Fatalf("TLS owner: %v", p)
	}
	if p := c._pick(9000, false); p != nil {
		t.Fatalf("failed TLS primary restored: %s", p.Addr())
	}
}

func TestReviewFallbackStillWaitsForPromotion(t *testing.T) {
	slots := NewResult(slicemsg(typeArray, []RedisMessage{reviewSlotsEntry(0, 8191, [2]any{"old", int64(7000)}), reviewSlotsEntry(8192, 16383, [2]any{"dead", int64(7002)}, [2]any{"rep", int64(7003)})}), nil)
	c := reviewClient(reviewShards, slots)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := c.pick(ctx, 9000, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("should wait for promotion, got %v", err)
	}
}
