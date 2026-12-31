package rueidis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newMovedEndpointClient(t *testing.T, opt ClientOption, topology func() RedisResult, reply func(string, Completed) RedisResult) *clusterClient {
	t.Helper()
	opt.InitAddress = []string{":0"}
	opt.ClusterOption.PreferInitAddressRefresh = true
	c, err := newClusterClient(&opt, func(dst string, _ *ClientOption) conn {
		run := func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return topology()
			}
			return reply(dst, cmd)
		}
		return &mockConn{AddrFn: func() string { return dst }, DoFn: run, DoCacheFn: func(cmd Cacheable, _ time.Duration) RedisResult { return run(Completed(cmd)) }, DoMultiFn: func(commands ...Completed) *redisresults {
			out := make([]RedisResult, len(commands))
			for i, cmd := range commands {
				out[i] = run(cmd)
			}
			return &redisresults{s: out}
		}, DoMultiCacheFn: func(commands ...CacheableTTL) *redisresults {
			out := make([]RedisResult, len(commands))
			for i, cmd := range commands {
				out[i] = run(Completed(cmd.Cmd))
			}
			return &redisresults{s: out}
		}, ReceiveFn: func(_ context.Context, cmd Completed, _ func(PubSubMessage)) error { return run(cmd).Error() }}
	}, newRetryer(defaultRetryDelayFn))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestClusterClientMovedUnknownEndpointSameOwnerAfterFailback(t *testing.T) {
	for name, run := range unknownEndpointOperations() {
		t.Run(name, func(t *testing.T) {
			var refreshed atomic.Bool
			var queries atomic.Int32
			c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
				if queries.Add(1) > 1 {
					refreshed.Store(true)
				}
				return slotsResp
			}, func(string, Completed) RedisResult {
				if !refreshed.Load() {
					return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
				}
				return NewResult(strmsg('+', "OK"), nil)
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			for _, err := range run(ctx, c) {
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestClusterClientMovedUnknownEndpointReplicaOnlyWrite(t *testing.T) {
	c := newMovedEndpointClient(t, ClientOption{ReplicaOnly: true}, func() RedisResult { return slotsResp }, func(dst string, _ Completed) RedisResult {
		if dst != "127.0.0.1:0" {
			return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
		}
		return NewResult(strmsg('+', "OK"), nil)
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.Do(ctx, c.B().Set().Key("a").Value("v").Build()).Error(); err != nil {
		t.Fatal(err)
	}
}

func TestClusterClientMovedUnknownEndpointSingleReadUsesKnownReplica(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprint(cached), func(t *testing.T) {
			var queries atomic.Int32
			replicaOnly := NewResult(slicemsg(typeArray, []RedisMessage{testShard([][2]int64{{0, 16383}}, testShardNode{endpoint: "127.0.0.1", role: "master", health: "fail", port: 0}, testShardNode{endpoint: "127.0.1.1", role: "replica", health: "online", port: 1})}), nil)
			c := newMovedEndpointClient(t, ClientOption{SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() }}, func() RedisResult { queries.Add(1); return slotsResp }, func(dst string, _ Completed) RedisResult { return NewResult(strmsg('+', dst), nil) })
			// The first replica redirects; the refresh publishes a readable replica but no writable primary.
			first := c._pick(15495, true).(*mockConn)
			first.DoFn = func(Completed) RedisResult { return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil) }
			first.DoCacheFn = func(Cacheable, time.Duration) RedisResult { return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil) }
			seed := c.conns[":0"].conn.(*mockConn)
			seed.VersionFn = func() int { return 8 }
			seed.DoFn = func(Completed) RedisResult { return replicaOnly }
			// Reuse the same replica connection, which is allowed after refreshing.
			first.DoFn = func(cmd Completed) RedisResult {
				if queries.Add(1) == 2 {
					return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
				}
				return NewResult(strmsg('+', "read"), nil)
			}
			first.DoCacheFn = func(cmd Cacheable, _ time.Duration) RedisResult { return first.DoFn(Completed(cmd)) }
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			var err error
			if cached {
				err = c.DoCache(ctx, c.B().Get().Key("a").Cache(), time.Second).Error()
			} else {
				err = c.Do(ctx, c.B().Get().Key("a").Build()).Error()
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestClusterClientMovedUnknownEndpointArbitraryUsesRedirectSlot(t *testing.T) {
	var queries, sends atomic.Int32
	c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
		if queries.Add(1) == 1 {
			return slotsResp
		}
		return slotsMultiResp
	}, func(dst string, _ Completed) RedisResult {
		sends.Add(1)
		if dst == "127.0.2.1:0" {
			return NewResult(strmsg('+', "OK"), nil)
		}
		return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.Do(ctx, c.B().Arbitrary("GET").Args("a").Build()).Error(); err != nil {
		t.Fatal(err)
	}
	if n := sends.Load(); n != 2 {
		t.Fatalf("sent %d commands, want initial plus resolved retry", n)
	}
}

func TestClusterClientMovedUnknownEndpointRefreshRateAcrossCalls(t *testing.T) {
	var queries, sends atomic.Int32
	c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult { queries.Add(1); return slotsResp }, func(string, Completed) RedisResult {
		sends.Add(1)
		return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
	})
	before := queries.Load()
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Do(ctx, c.B().Get().Key("a").Build()).Error(); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if n := queries.Load() - before; n > 4 {
		t.Fatalf("%d refreshes in 350ms", n)
	}
	if n := sends.Load(); n > 500 {
		t.Fatalf("busy retries: %d sends", n)
	}
}

func TestClusterClientMovedUnknownEndpointTransactionAndFollowingRead(t *testing.T) {
	var queries atomic.Int32
	c := newMovedEndpointClient(t, ClientOption{SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() }}, func() RedisResult {
		if queries.Add(1) == 1 {
			return slotsResp
		}
		return slotsMultiResp
	}, func(dst string, cmd Completed) RedisResult {
		if dst == "127.0.0.1:0" {
			switch cmd.Commands()[0] {
			case "MULTI":
				return NewResult(strmsg('+', "OK"), nil)
			case "EXEC":
				return NewResult(strmsg('-', "EXECABORT discarded"), nil)
			default:
				return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
			}
		}
		if dst == "127.0.3.1:0" {
			return NewResult(strmsg('+', "stale"), nil)
		}
		return NewResult(strmsg('+', "new"), nil)
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	results := c.DoMulti(ctx, c.B().Multi().Build(), c.B().Set().Key("a").Value("new").Build(), c.B().Exec().Build(), c.B().Get().Key("a").Build())
	if value, err := results[3].ToString(); err != nil || value != "new" {
		t.Fatalf("following read=%q %v", value, err)
	}
}

func TestClusterClientMovedUnknownEndpointTransactionTimeout(t *testing.T) {
	c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult { return slotsResp }, func(_ string, cmd Completed) RedisResult {
		switch cmd.Commands()[0] {
		case "MULTI":
			return NewResult(strmsg('+', "OK"), nil)
		case "EXEC":
			return NewResult(strmsg('-', "EXECABORT discarded"), nil)
		default:
			return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	results := c.DoMulti(ctx, c.B().Multi().Build(), c.B().Set().Key("a").Value("v").Build(), c.B().Exec().Build())
	for i, result := range results {
		if !errors.Is(result.Error(), context.DeadlineExceeded) {
			t.Fatalf("transaction result %d: %v", i, result.Error())
		}
	}
}

func TestClusterClientMovedUnknownEndpointMixedRedirectWriteOrder(t *testing.T) {
	var queries atomic.Int32
	var order []string
	c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
		if queries.Add(1) == 1 {
			return slotsResp
		}
		return slotsMultiResp
	}, func(dst string, cmd Completed) RedisResult {
		if dst == "127.0.0.1:0" {
			addr := "?:6379"
			if cmd.Commands()[2] == "second" {
				addr = "127.0.2.1:0"
			}
			return NewResult(strmsg('-', "MOVED 15495 "+addr), nil)
		}
		order = append(order, cmd.Commands()[2])
		return NewResult(strmsg('+', "OK"), nil)
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, r := range c.DoMulti(ctx, c.B().Set().Key("a").Value("first").Build(), c.B().Set().Key("a").Value("second").Build()) {
		if r.Error() != nil {
			t.Fatal(r.Error())
		}
	}
	if strings.Join(order, ",") != "first,second" {
		t.Fatalf("write order=%v", order)
	}
}

func TestClusterClientMovedUnknownEndpointCanceledBatchStillRefreshes(t *testing.T) {
	var queries atomic.Int32
	c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult { queries.Add(1); return slotsResp }, func(string, Completed) RedisResult { return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil) })

	before := queries.Load()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.DoMulti(ctx, c.B().Get().Key("a").Build())
	deadline := time.Now().Add(2 * time.Second)
	for queries.Load() == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if queries.Load() == before {
		t.Fatal("no refresh scheduled after canceled batch")
	}
}

func TestClusterClientMovedUnknownEndpointOrdinaryRedirectSurvivesRefreshError(t *testing.T) {
	for _, kind := range []string{"MOVED", "ASK"} {
		t.Run(kind, func(t *testing.T) {
			var queries atomic.Int32
			failed := errors.New("topology unavailable")
			c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
				if queries.Add(1) == 1 {
					return slotsResp
				}
				return NewResult(RedisMessage{}, failed)
			}, func(dst string, cmd Completed) RedisResult {
				if dst == "127.0.0.1:0" {
					if cmd.Commands()[1] == "a" {
						return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
					}
					return NewResult(strmsg('-', kind+" 5061 127.0.4.1:0"), nil)
				}
				return NewResult(strmsg('+', "OK"), nil)
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			results := c.DoMulti(ctx, c.B().Get().Key("a").Build(), c.B().Get().Key("bar").Build())
			if !errors.Is(results[0].Error(), failed) {
				t.Fatalf("unknown redirect: %v", results[0].Error())
			}
			if err := results[1].Error(); err != nil {
				t.Fatalf("ordinary %s: %v", kind, err)
			}
		})
	}
}

func TestClusterClientMovedUnknownEndpointMissingRouteDoesNotBlockOtherSlot(t *testing.T) {
	for _, cached := range []bool{false, true} {
		for _, heals := range []bool{false, true} {
			t.Run(fmt.Sprintf("cached=%v/heals=%v", cached, heals), func(t *testing.T) {
				var queries, oldSends, ordinarySends atomic.Int32
				topology := func(last int64) RedisResult {
					return NewResult(slicemsg(typeArray, []RedisMessage{slicemsg(typeArray, []RedisMessage{{typ: typeInteger, intlen: 0}, {typ: typeInteger, intlen: last}, slicemsg(typeArray, []RedisMessage{strmsg('+', "127.0.4.1"), {typ: typeInteger, intlen: 0}})})}), nil)
				}
				c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
					n := queries.Add(1)
					if n == 1 {
						return slotsResp
					}
					if heals && n >= 4 {
						return topology(16383)
					}
					return topology(8192)
				}, func(dst string, cmd Completed) RedisResult {
					if dst == "127.0.0.1:0" {
						if cmd.Commands()[1] == "a" {
							if oldSends.Add(1) > 1 {
								return NewErrorResult(io.EOF)
							}
							return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
						}
						return NewResult(strmsg('-', "MOVED 5061 127.0.4.1:0"), nil)
					}
					if cmd.Commands()[1] == "bar" {
						ordinarySends.Add(1)
					}
					return NewResult(strmsg('+', "OK"), nil)
				})
				timeout := 350 * time.Millisecond
				if heals {
					timeout = time.Second
				}
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				var results []RedisResult
				if cached {
					results = c.DoMultiCache(ctx, CT(c.B().Get().Key("a").Cache(), time.Second), CT(c.B().Get().Key("bar").Cache(), time.Second))
				} else {
					results = c.DoMulti(ctx, c.B().Get().Key("a").Build(), c.B().Get().Key("bar").Build())
				}
				if heals {
					if err := results[0].Error(); err != nil {
						t.Fatal(err)
					}
				} else if !errors.Is(results[0].Error(), context.DeadlineExceeded) {
					t.Fatalf("missing route: %v", results[0].Error())
				}
				if err := results[1].Error(); err != nil {
					t.Fatalf("ordinary redirect: %v", err)
				}
				if n := oldSends.Load(); n != 1 {
					t.Fatalf("resent to old node %d times while the route was missing", n)
				}
				if n := ordinarySends.Load(); n != 1 {
					t.Fatalf("ordinary redirected command sent %d times", n)
				}
			})
		}
	}
}

func TestClusterClientMovedUnknownEndpointDisableRetryPartialResolutionKeepsSelectorChoice(t *testing.T) {
	var queries, selections, wrongTarget atomic.Int32
	partial := NewResult(slicemsg(typeArray, []RedisMessage{slicemsg(typeArray, []RedisMessage{{typ: typeInteger, intlen: 8192}, {typ: typeInteger, intlen: 16383}, slicemsg(typeArray, []RedisMessage{strmsg('+', "127.0.2.1"), {typ: typeInteger, intlen: 0}}), slicemsg(typeArray, []RedisMessage{strmsg('+', "127.0.3.1"), {typ: typeInteger, intlen: 1}})})}), nil)
	c := newMovedEndpointClient(t, ClientOption{DisableRetry: true, SendToReplicas: func(Completed) bool { return true }, ReadNodeSelector: func(uint16, []NodeInfo) int {
		if queries.Load() == 1 {
			return 0
		}
		return int((selections.Add(1) - 1) % 2)
	}}, func() RedisResult {
		if queries.Add(1) == 1 {
			return slotsResp
		}
		return partial
	}, func(dst string, cmd Completed) RedisResult {
		if dst == "127.0.0.1:0" || dst == "127.0.3.1:1" {
			if dst == "127.0.3.1:1" {
				wrongTarget.Add(1)
			}
			return NewResult(strmsg('-', fmt.Sprintf("MOVED %d ?:6379", cmd.Slot())), nil)
		}
		return NewResult(strmsg('+', "OK"), nil)
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	results := c.DoMulti(ctx, c.B().Get().Key("a").Build(), c.B().Get().Key("bar").Build())
	if err := results[0].Error(); err != nil {
		t.Fatal(err)
	}
	if _, ok := IsRedisErr(results[1].Error()); !ok {
		t.Fatalf("unresolved slot should retain MOVED: %v", results[1].Error())
	}
	if queries.Load() != 2 || selections.Load() != 1 || wrongTarget.Load() != 0 {
		t.Fatalf("queries=%d selections=%d wrong-target=%d", queries.Load(), selections.Load(), wrongTarget.Load())
	}
}

func TestClusterClientTransactionRetryReplaysSuccessfulFollowingReads(t *testing.T) {
	for _, redirect := range []string{"unknown failback", "unknown new primary", "MOVED", "ASK"} {
		t.Run(redirect, func(t *testing.T) {
			var writes, reads, increments atomic.Int32
			var queries atomic.Int32
			c := newMovedEndpointClient(t, ClientOption{SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() }}, func() RedisResult {
				if queries.Add(1) == 1 || redirect == "unknown failback" {
					return slotsResp
				}
				return slotsMultiResp
			}, func(_ string, cmd Completed) RedisResult {
				switch cmd.Commands()[0] {
				case "MULTI", "ASKING":
					return NewResult(strmsg('+', "OK"), nil)
				case "SET":
					if writes.Add(1) == 1 {
						address := "?:6379"
						kind := "MOVED"
						if redirect == "MOVED" || redirect == "ASK" {
							address = "127.0.2.1:0"
						}
						if redirect == "ASK" {
							kind = "ASK"
						}
						return NewResult(strmsg('-', kind+" 15495 "+address), nil)
					}
					return NewResult(strmsg('+', "QUEUED"), nil)
				case "EXEC":
					if writes.Load() == 1 {
						return NewResult(strmsg('-', "EXECABORT discarded"), nil)
					}
					return NewResult(slicemsg(typeArray, []RedisMessage{strmsg('+', "OK")}), nil)
				case "GET":
					reads.Add(1)
					if writes.Load() <= 1 {
						return NewResult(strmsg('+', "old"), nil)
					}
					return NewResult(strmsg('+', "new"), nil)
				case "INCR":
					return NewResult(RedisMessage{typ: typeInteger, intlen: int64(increments.Add(1))}, nil)
				}
				t.Fatalf("unexpected command %v", cmd.Commands())
				return RedisResult{}
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			results := c.DoMulti(ctx, c.B().Get().Key("a").Build(), c.B().Multi().Build(), c.B().Set().Key("a").Value("new").Build(), c.B().Exec().Build(), c.B().Get().Key("a").Build(), c.B().Get().Key("a").Build(), c.B().Incr().Key("{a}:counter").Build())
			if value, err := results[0].ToString(); err != nil || value != "old" {
				t.Errorf("read before transaction = %q, %v; it must not be replayed", value, err)
			}
			for i := 4; i <= 5; i++ {
				if value, err := results[i].ToString(); err != nil || value != "new" {
					t.Errorf("following read %d = %q, %v; want replayed value", i, value, err)
				}
			}
			if reads.Load() != 5 {
				t.Errorf("reads sent %d times, want original and replay for both", reads.Load())
			}
			if writes.Load() != 2 || increments.Load() != 1 {
				t.Errorf("writes=%d increment=%d; only replay the transaction and dependent reads", writes.Load(), increments.Load())
			}
		})
	}
}

func TestClusterClientTransactionRetryFollowingReadWaitFailure(t *testing.T) {
	c := newMovedEndpointClient(t, ClientOption{SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() }}, func() RedisResult { return unknownEndpointPartialTopology(false) }, func(_ string, cmd Completed) RedisResult {
		switch cmd.Commands()[0] {
		case "MULTI":
			return NewResult(strmsg('+', "OK"), nil)
		case "EXEC":
			return NewResult(strmsg('-', "EXECABORT discarded"), nil)
		case "GET":
			return NewResult(strmsg('+', "old"), nil)
		default:
			return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
		}
	})
	// Start with a route that becomes unavailable on the MOVED refresh.
	seed := c.conns[":0"].conn
	c.mu.Lock()
	c.wslots[15495] = seed
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	results := c.DoMulti(ctx, c.B().Multi().Build(), c.B().Set().Key("a").Value("new").Build(), c.B().Exec().Build(), c.B().Get().Key("a").Build())
	for i, result := range results {
		if !errors.Is(result.Error(), context.DeadlineExceeded) {
			t.Errorf("result %d = %v, want deadline error instead of a stale success", i, result.Error())
		}
	}
}

func TestClusterClientUnknownPrimaryWithoutUsableReplicaWaits(t *testing.T) {
	operations := unknownEndpointOperations()
	operations["DoGET"] = func(ctx context.Context, c *clusterClient) []error {
		return []error{c.Do(ctx, c.B().Get().Key("a").Build()).Error()}
	}
	for _, replica := range []string{"absent", "loading", "unknown endpoint"} {
		t.Run(replica, func(t *testing.T) {
			for name, run := range operations {
				t.Run(name, func(t *testing.T) {
					all := [][2]int64{{0, 16383}}
					nodes := []testShardNode{{endpoint: "?", role: "master", health: "online", port: 7001}}
					switch replica {
					case "loading":
						nodes = append(nodes, testShardNode{endpoint: "127.0.0.2", role: "replica", health: "loading", port: 7002})
					case "unknown endpoint":
						nodes = append(nodes, testShardNode{endpoint: "?", role: "replica", health: "online", port: 7002})
					}
					f := &noPrimaryCluster{}
					f.set(testShard(all, nodes...))
					c := f.client(t, ClientOption{SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() }})
					ctx, cancel := context.WithTimeout(context.Background(), time.Second)
					defer cancel()
					done := make(chan []error, 1)
					go func() { done <- run(ctx, c) }()
					select {
					case errs := <-done:
						t.Fatalf("advertised online primary lost its slot range: %v", errs)
					case <-time.After(30 * time.Millisecond):
					}
					f.set(testShard(all, testShardNode{endpoint: "127.0.0.1", role: "master", health: "online", port: 7001}))
					select {
					case errs := <-done:
						for _, err := range errs {
							if err != nil {
								t.Fatal(err)
							}
						}
					case <-time.After(time.Second):
						t.Fatal("command did not resume after the hostname became known")
					}
				})
			}
		})
	}
}
