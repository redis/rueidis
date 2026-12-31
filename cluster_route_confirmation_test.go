package rueidis

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestClusterClientUnknownPrimaryConfirmationIsBounded(t *testing.T) {
	for name, run := range unknownEndpointOperations() {
		for _, redirected := range []bool{false, true} {
			label := "fresh"
			if redirected {
				label = "after MOVED"
			}
			t.Run(name+"/"+label, func(t *testing.T) {
				t.Parallel()
				all := [][2]int64{{0, 16383}}
				unknown := testShard(all, testShardNode{endpoint: "?", role: "master", health: "online", port: 7001})
				f := &noPrimaryCluster{}
				if redirected {
					f.set(testShard(all, testShardNode{endpoint: "127.0.0.1", role: "master", health: "online", port: 7001}))
				} else {
					f.set(unknown)
				}
				c := f.client(t, ClientOption{})
				if redirected {
					old := c._pick(15495, false).(*mockConn)
					original := old.DoFn
					moved := func() RedisResult { return NewResult(strmsg('-', "MOVED 15495 ?:7001"), nil) }
					old.DoFn = func(cmd Completed) RedisResult {
						if cmd.Commands()[0] == "CLUSTER" {
							return original(cmd)
						}
						return moved()
					}
					old.DoCacheFn = func(Cacheable, time.Duration) RedisResult { return moved() }
					old.DoMultiFn = func(cmds ...Completed) *redisresults {
						r := make([]RedisResult, len(cmds))
						for i := range r {
							r[i] = moved()
						}
						return &redisresults{s: r}
					}
					old.DoMultiCacheFn = func(cmds ...CacheableTTL) *redisresults {
						r := make([]RedisResult, len(cmds))
						for i := range r {
							r[i] = moved()
						}
						return &redisresults{s: r}
					}
					old.ReceiveFn = func(context.Context, Completed, func(PubSubMessage)) error { return moved().Error() }
					f.set(unknown)
				}
				done := make(chan []error, 1)
				start := time.Now()
				go func() { done <- run(context.Background(), c) }()
				select {
				case errs := <-done:
					for _, err := range errs {
						if !errors.Is(err, ErrNoSlot) {
							t.Fatalf("permanently unknown endpoint: %v", err)
						}
					}
					if elapsed := time.Since(start); elapsed < 5*time.Second || elapsed > 7*time.Second {
						t.Fatalf("hostname confirmation took %s", elapsed)
					}
				case <-time.After(7 * time.Second):
					c.Close()
					<-done
					t.Fatal("unknown hostname wait was not bounded")
				}
			})
		}
	}
}

func TestClusterClientAmbiguousInitialRoutesRecover(t *testing.T) {
	for name, run := range unknownEndpointOperations() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &noPrimaryCluster{}
			f.set(
				testShard([][2]int64{{0, 8192}}, testShardNode{endpoint: "127.0.0.1", role: "master", health: "online", port: 7001}),
				testShard(nil, testShardNode{endpoint: "127.0.0.2", role: "master", health: "online", port: 7002}, testShardNode{endpoint: "?", role: "master", health: "online", port: 7003}),
			)
			c := f.client(t, ClientOption{})
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			done := make(chan []error, 1)
			go func() { done <- run(ctx, c) }()
			select {
			case errs := <-done:
				t.Fatalf("temporary ambiguous topology failed early: %v", errs)
			case <-time.After(150 * time.Millisecond):
			}
			// The next reply can omit the ambiguous shard entirely. Keep the same grace period.
			f.set(testShard([][2]int64{{0, 8192}}, testShardNode{endpoint: "127.0.0.1", role: "master", health: "online", port: 7001}))
			select {
			case errs := <-done:
				t.Fatalf("omitted shard lost its confirmation window: %v", errs)
			case <-time.After(150 * time.Millisecond):
			}
			f.set(testShard([][2]int64{{0, 16383}}, testShardNode{endpoint: "127.0.0.3", role: "master", health: "online", port: 7003}))
			for _, err := range <-done {
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestClusterClientAmbiguousInitialRouteConfirmationIsBounded(t *testing.T) {
	t.Parallel()
	f := &noPrimaryCluster{}
	f.set(testShard(nil, testShardNode{endpoint: "127.0.0.1", role: "master", health: "online", port: 7001}, testShardNode{endpoint: "?", role: "master", health: "online", port: 7002}))
	c := f.client(t, ClientOption{})
	start := time.Now()
	err := c.Do(context.Background(), c.B().Get().Key("a").Build()).Error()
	if !errors.Is(err, ErrNoSlot) {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 5*time.Second || elapsed > 7*time.Second {
		t.Fatalf("ambiguous slot absence confirmed too early/late: %s", elapsed)
	}
}

func TestClusterClientUnknownPrimaryKeepsReplicaReads(t *testing.T) {
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}}, testShardNode{endpoint: "?", role: "master", health: "online", port: 7001}, testShardNode{endpoint: "127.0.0.2", role: "replica", health: "online", port: 7002}))
	c := f.client(t, ClientOption{SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() }})
	start := time.Now()
	if err := c.Do(context.Background(), c.B().Get().Key("a").Build()).Error(); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("known replica read waited for unknown primary")
	}
}

func TestClusterClientAmbiguousInitialCallsShareRefresh(t *testing.T) {
	f := &noPrimaryCluster{}
	f.set(testShard(nil, testShardNode{endpoint: "127.0.0.1", role: "master", health: "online", port: 7001}, testShardNode{endpoint: "?", role: "master", health: "online", port: 7002}))
	c := f.client(t, ClientOption{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 50)
	for range 50 {
		go func() { done <- c.Do(ctx, c.B().Get().Key("a").Build()).Error() }()
	}
	time.Sleep(250 * time.Millisecond)
	f.set(testShard([][2]int64{{0, 16383}}, testShardNode{endpoint: "127.0.0.2", role: "master", health: "online", port: 7002}))
	for range 50 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if n := f.refresh.Load(); n > 6 {
		t.Fatalf("50 waiting calls produced %d seed refreshes; want shared 100 ms rounds", n)
	}
}

func TestClusterClientKnownUnassignedSlotStillFailsFast(t *testing.T) {
	for _, health := range []string{"online", "fail"} {
		t.Run(health, func(t *testing.T) {
			f := &noPrimaryCluster{}
			f.set(testShard([][2]int64{{0, 8192}}, testShardNode{endpoint: "127.0.0.1", role: "master", health: "online", port: 7001}), testShard(nil, testShardNode{endpoint: "127.0.0.2", role: "master", health: health, port: 7002}))
			c := f.client(t, ClientOption{})
			start := time.Now()
			if err := c.Do(context.Background(), c.B().Get().Key("a").Build()).Error(); err != ErrNoSlot {
				t.Fatal(err)
			}
			if time.Since(start) > time.Second {
				t.Fatal("unassigned slot without ambiguous ownership gained a confirmation delay")
			}
		})
	}
}

func TestClusterClientRetainedUnknownPrimaryRouteDoesNotResetConfirmation(t *testing.T) {
	old := &mockConn{}
	c := &clusterClient{opt: &ClientOption{}, retry: true, unresolved: [][2]int64{{0, 16383}}, uncertain: routeUncertainty{unknownPrimary: [][2]int64{{0, 16383}}}}
	c.wslots[15495] = old
	moved := []unknownMoved{{slot: 15495, prev: old, missingSince: time.Now().Add(-missingSlotConfirmTimeout - time.Second)}}
	if !c.resolveMoved(moved) || !moved[0].noSlot || moved[0].target != nil {
		t.Fatalf("retained route bypassed confirmation: %+v", moved[0])
	}
	c.uncertain = routeUncertainty{}
	c.unresolved = nil
	if !c.resolveMoved(moved) || moved[0].target != old || moved[0].noSlot {
		t.Fatal("known same-owner failback did not become usable")
	}
	c.uncertain = routeUncertainty{unknownPrimary: [][2]int64{{0, 16383}}}
	c.rslots = make([][]NodeInfo, 16384)
	c.rslots[15495] = nodes{{conn: old}}
	moved[0].replica = true
	if !c.resolveMoved(moved) || moved[0].target != old || moved[0].noSlot {
		t.Fatal("known readable replica was blocked by the unknown primary")
	}
	c.opt.ReplicaOnly = true
	c.rslots = nil
	moved[0].replica = false // ReplicaOnly stores its read routes in wslots.
	if !c.resolveMoved(moved) || moved[0].target != old || moved[0].noSlot {
		t.Fatal("retained ReplicaOnly read was blocked")
	}
	moved[0].primary = true
	moved[0].missingSince = time.Now().Add(-missingSlotConfirmTimeout - time.Second)
	if !c.resolveMoved(moved) || !moved[0].noSlot || moved[0].target != nil {
		t.Fatal("ReplicaOnly write used a retained replica instead of confirming its unknown primary")
	}
}

func TestClusterClientRetainedSlotlessAmbiguityDoesNotResetConfirmation(t *testing.T) {
	old := &mockConn{}
	c := &clusterClient{opt: &ClientOption{}, retry: true}
	empty := testShard(nil, testShardNode{endpoint: "127.0.0.1", role: "master", health: "online", port: 7001}, testShardNode{endpoint: "?", role: "master", health: "online", port: 7002})
	result := clusterslots{useShards: true, reply: NewResult(slicemsg(typeArray, []RedisMessage{empty}), nil)}
	c.uncertain = result.routeUncertainty()
	c.wslots[15495] = old
	moved := []unknownMoved{{slot: 15495, prev: old, missingSince: time.Now().Add(-missingSlotConfirmTimeout - time.Second)}}
	if !c.resolveMoved(moved) || !moved[0].noSlot || moved[0].target != nil {
		t.Fatal("retained route bypassed a permanently slotless ambiguous shard")
	}
	// A different ambiguous shard must not prevent a known same-owner failback.
	known := testShard([][2]int64{{8193, 16383}}, testShardNode{endpoint: "127.0.0.1", role: "master", health: "online", port: 7001})
	result.reply = NewResult(slicemsg(typeArray, []RedisMessage{known, empty}), nil)
	c.uncertain = result.routeUncertainty()
	if !c.resolveMoved(moved) || moved[0].target != old || moved[0].noSlot {
		t.Fatal("unrelated slotless shard blocked a known failback")
	}
}
