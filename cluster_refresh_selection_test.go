package rueidis

import (
	"fmt"
	"testing"
	"time"
)

func TestRefreshReplyCoverage(t *testing.T) {
	for _, health := range []string{"fail", "loading", "online"} {
		t.Run(health, func(t *testing.T) {
			release := make(chan struct{})
			defer close(release)
			reply := NewResult(slicemsg(typeArray, []RedisMessage{testShard([][2]int64{{0, 16383}}, testShardNode{endpoint: "node", role: "master", health: health, port: 7000})}), nil)
			c := &clusterClient{opt: &ClientOption{ConnWriteTimeout: time.Second}}
			pending := []conn{&mockConn{VersionFn: func() int { return 8 }, DoFn: func(Completed) RedisResult { return reply }}, &mockConn{DoFn: func(Completed) RedisResult { <-release; return slotsResp }}}
			start := time.Now()
			result, err := c.refreshConns(pending, 0)
			if err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(start); elapsed >= noSlotRetryInterval {
				t.Fatalf("complete advertised coverage waited %v", elapsed)
			}
			if result.groups == nil {
				t.Fatal("parsed groups were not returned")
			}
		})
	}
}

func TestRefreshUnknownOwnerWaitsForKnownReply(t *testing.T) {
	unknown := NewResult(slicemsg(typeArray, []RedisMessage{testShard([][2]int64{{0, 16383}}, testShardNode{endpoint: "?", role: "master", health: "online", port: 7000})}), nil)
	known := NewResult(slicemsg(typeArray, []RedisMessage{testShard([][2]int64{{0, 16383}}, testShardNode{endpoint: "new", role: "master", health: "online", port: 7000})}), nil)
	first := make(chan struct{})
	c := &clusterClient{opt: &ClientOption{}}
	result, err := c.refreshConns([]conn{
		&mockConn{VersionFn: func() int { return 8 }, DoFn: func(Completed) RedisResult { close(first); return unknown }},
		&mockConn{VersionFn: func() int { return 8 }, DoFn: func(Completed) RedisResult { <-first; time.Sleep(10 * time.Millisecond); return known }},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := result.groups["new:7000"]; !ok {
		t.Fatal("did not wait for the known owner")
	}
}

func TestRefreshPartialReplyWaitIsBounded(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	partial := NewResult(slicemsg(typeArray, []RedisMessage{testShard([][2]int64{{0, 8191}}, testShardNode{endpoint: "node", role: "master", health: "online", port: 7000})}), nil)
	c := &clusterClient{opt: &ClientOption{ConnWriteTimeout: 10 * time.Second}}
	start := time.Now()
	result, err := c.refreshConns([]conn{
		&mockConn{VersionFn: func() int { return 8 }, DoFn: func(Completed) RedisResult { return partial }},
		&mockConn{DoFn: func(Completed) RedisResult { <-release; return slotsResp }},
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < noSlotRetryInterval || elapsed > 5*noSlotRetryInterval {
		t.Fatalf("partial reply waited %v", elapsed)
	}
	if _, ok := result.groups["node:7000"]; !ok {
		t.Fatal("lost the best partial reply")
	}
}

func BenchmarkRefreshReply500Shards(b *testing.B) {
	shards := make([]RedisMessage, 500)
	for i := range shards {
		shards[i] = testShard([][2]int64{{int64(i * 16384 / 500), int64((i+1)*16384/500 - 1)}}, testShardNode{endpoint: fmt.Sprintf("node%d", i), role: "master", health: "online", port: 7000})
	}
	reply := NewResult(slicemsg(typeArray, shards), nil)
	c := &clusterClient{opt: &ClientOption{}}
	pending := []conn{&mockConn{VersionFn: func() int { return 8 }, DoFn: func(Completed) RedisResult { return reply }}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.refreshConns(pending, 0); err != nil {
			b.Fatal(err)
		}
	}
}
