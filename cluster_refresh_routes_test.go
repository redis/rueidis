package rueidis

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRefreshAmbiguousShardsUsesSlots(t *testing.T) {
	for _, tc := range []struct {
		name     string
		slots    [][2]int64
		health   string
		fallback bool
	}{
		{"two online", [][2]int64{{0, 16383}}, "online", true},
		{"missing slots", nil, "fail", true},
		{"one failing with slots", [][2]int64{{0, 16383}}, "fail", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shards := NewResult(slicemsg(typeArray, []RedisMessage{testShard(tc.slots, testShardNode{endpoint: "old", role: "master", health: tc.health, port: 7000}, testShardNode{endpoint: "new", role: "master", health: "online", port: 7001})}), nil)
			var requests atomic.Int32
			conn := &mockConn{VersionFn: func() int { return 8 }, AddrFn: func() string { return "source:7000" }, DoFn: func(cmd Completed) RedisResult {
				requests.Add(1)
				if cmd.Commands()[1] == "SHARDS" {
					return shards
				}
				return NewResult(slicemsg(typeArray, []RedisMessage{reviewSlotsEntry(0, 16383, [2]any{"new", int64(7001)})}), nil)
			}}
			r := getClusterSlots(conn, time.Second, false).resolveAmbiguous(time.Second)
			groups, _ := r.parse(false)
			g := groups["new:7001"]
			if len(g.slots) != 1 || g.slots[0] != [2]int64{0, 16383} {
				t.Fatalf("resolved slots: %v", g.slots)
			}
			want := int32(1)
			if tc.fallback {
				want = 2
			}
			if requests.Load() != want {
				t.Fatalf("requests=%d", requests.Load())
			}
		})
	}
}

func TestRefreshUnknownOwnerPreservesOnlyAffectedRoutes(t *testing.T) {
	f := &noPrimaryCluster{}
	lower := func(endpoint string) RedisMessage {
		return testShard([][2]int64{{0, 8191}}, testShardNode{endpoint: endpoint, role: "master", health: "online", port: 7000})
	}
	upper := func(endpoint string) RedisMessage {
		return testShard([][2]int64{{8192, 16383}}, testShardNode{endpoint: endpoint, role: "master", health: "online", port: 7001})
	}
	f.set(lower("old"), upper("upper"))
	c := f.client(t, ClientOption{})
	old := c._pick(0, false)
	f.set(lower("?"), upper("promoted"))
	start := time.Now()
	if err := c.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= noSlotRetryInterval {
		t.Fatalf("unrelated update delayed %v", elapsed)
	}
	if c._pick(0, false) != old {
		t.Fatal("unknown owner's old route was dropped")
	}
	if c._pick(10000, false) == nil || c._pick(10000, false).Addr() != "promoted:7001" {
		t.Fatal("unrelated promotion was held back")
	}
	// A genuinely removed shard must not retain its old route.
	f.set(upper("promoted"))
	if err := c.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c._pick(0, false) != nil {
		t.Fatal("kept a route for an absent shard")
	}
}

func TestRefreshInitiatorHonorsDeadline(t *testing.T) {
	release, started := make(chan struct{}), make(chan struct{})
	defer close(release)
	var sg call
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sg.Do(ctx, func() error { close(started); <-release; return nil }) }()
	<-started
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("refresh initiator ignored its deadline")
	}
}

func TestRefreshAmbiguousBatchAddsOneSlotsRequest(t *testing.T) {
	ambiguous := NewResult(slicemsg(typeArray, []RedisMessage{testShard([][2]int64{{0, 16383}}, testShardNode{endpoint: "old", role: "master", health: "online", port: 7000}, testShardNode{endpoint: "new", role: "master", health: "online", port: 7001})}), nil)
	var slots atomic.Int32
	opt := &ClientOption{InitAddress: []string{"a:0", "b:0", "c:0", "d:0"}, ConnWriteTimeout: time.Second}
	makeConn := func(dst string, _ *ClientOption) conn {
		return &mockConn{AddrFn: func() string { return dst }, VersionFn: func() int { return 8 }, DoFn: func(cmd Completed) RedisResult {
			if cmd.Commands()[1] == "SHARDS" {
				return ambiguous
			}
			slots.Add(1)
			return slotsResp
		}}
	}
	c := &clusterClient{opt: opt, connFn: makeConn, conns: make(map[string]connrole)}
	for _, addr := range opt.InitAddress {
		c.conns[addr] = connrole{conn: makeConn(addr, opt)}
	}
	if err := c._refresh(); err != nil {
		t.Fatal(err)
	}
	if n := slots.Load(); n != 1 {
		t.Fatalf("sent %d SLOTS fallback requests, want one for the selected reply", n)
	}
}
