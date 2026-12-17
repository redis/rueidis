package rueidis

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Exercise the public entry points with the same topology sequence. Batch calls use ten
// replies so a refresh per reply fails the exact refresh-count assertion.
func unknownEndpointOperations() map[string]func(context.Context, *clusterClient) []error {
	return map[string]func(context.Context, *clusterClient) []error{
		"Do": func(ctx context.Context, c *clusterClient) []error {
			return []error{c.Do(ctx, c.B().Set().Key("a").Value("v").Build()).Error()}
		},
		"DoCache": func(ctx context.Context, c *clusterClient) []error {
			return []error{c.DoCache(ctx, c.B().Get().Key("a").Cache(), time.Second).Error()}
		},
		"DoMulti": func(ctx context.Context, c *clusterClient) []error {
			multi := make([]Completed, 10)
			for i := range multi {
				multi[i] = c.B().Set().Key("a").Value("v").Build()
			}
			return unknownEndpointErrors(c.DoMulti(ctx, multi...))
		},
		"DoMultiCache": func(ctx context.Context, c *clusterClient) []error {
			multi := make([]CacheableTTL, 10)
			for i := range multi {
				multi[i] = CT(c.B().Get().Key("a").Cache(), time.Second)
			}
			return unknownEndpointErrors(c.DoMultiCache(ctx, multi...))
		},
		"Receive": func(ctx context.Context, c *clusterClient) []error {
			return []error{c.Receive(ctx, c.B().Ssubscribe().Channel("a").Build(), func(PubSubMessage) {})}
		},
	}
}

func TestClusterClientMovedUnknownEndpoint(t *testing.T) {
	for name, run := range unknownEndpointOperations() {
		t.Run(name, func(t *testing.T) {
			for _, stale := range []int64{0, 2} {
				t.Run(fmt.Sprintf("stale refreshes %d", stale), func(t *testing.T) {
					var calls atomic.Int64
					var firstStale, lastStale time.Time
					c := newUnknownEndpointClient(t, func() RedisResult {
						n := calls.Add(1)
						if n <= 1+stale {
							if n == 2 {
								firstStale = time.Now()
							}
							lastStale = time.Now()
							return slotsResp
						}
						return slotsMultiResp
					})
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					for _, err := range run(ctx, c) {
						if err != nil {
							t.Fatalf("unexpected error: %v", err)
						}
					}
					if n := calls.Load(); n != stale+2 {
						t.Fatalf("got %d topology calls, want %d (init plus shared refresh rounds)", n, stale+2)
					}
					if stale > 1 && lastStale.Sub(firstStale) < noSlotRetryInterval {
						t.Fatal("refreshed without a pause")
					}
					// The refreshed route must also serve the next command without a redirect.
					if err := c.Do(ctx, c.B().Set().Key("a").Value("next").Build()).Error(); err != nil {
						t.Fatal(err)
					}
				})
			}
			for _, stop := range []string{"cancel", "close", "refresh error"} {
				t.Run(stop, func(t *testing.T) {
					refreshed := make(chan struct{}, 1)
					var calls atomic.Int64
					failed := errors.New("topology unavailable")
					c := newUnknownEndpointClient(t, func() RedisResult {
						if calls.Add(1) > 1 {
							select {
							case refreshed <- struct{}{}:
							default:
							}
							if stop == "refresh error" {
								return NewErrorResult(failed)
							}
						}
						return slotsResp
					})
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					done := make(chan []error, 1)
					go func() { done <- run(ctx, c) }()
					select {
					case <-refreshed:
					case <-ctx.Done():
						t.Fatal("no foreground refresh")
					}
					want := failed
					if stop == "cancel" {
						cancel()
						want = context.Canceled
					}
					if stop == "close" {
						c.Close()
						want = ErrClosing
					}
					select {
					case errs := <-done:
						for _, err := range errs {
							if !errors.Is(err, want) {
								t.Fatalf("got %v, want %v", err, want)
							}
						}
					case <-time.After(time.Second):
						t.Fatal("caller did not stop")
					}
					if calls.Load() != 2 {
						t.Fatalf("unexpected extra refreshes: %d", calls.Load())
					}
				})
			}
		})
	}
}

func unknownEndpointErrors(results []RedisResult) []error {
	errs := make([]error, len(results))
	for i := range results {
		errs[i] = results[i].Error()
	}
	return errs
}

func newUnknownEndpointClient(t *testing.T, topology func() RedisResult) *clusterClient {
	t.Helper()
	c, err := newClusterClient(&ClientOption{InitAddress: []string{":0"}, ClusterOption: ClusterOption{PreferInitAddressRefresh: true}}, func(dst string, opt *ClientOption) conn {
		if strings.HasPrefix(dst, "?") {
			t.Errorf("dialed unknown endpoint %q", dst)
		}
		reply := func(cmd Completed) RedisResult {
			if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
				return topology()
			}
			if dst == "127.0.0.1:0" {
				return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
			}
			return NewResult(strmsg('+', "OK"), nil)
		}
		return &mockConn{
			DoFn:      reply,
			DoCacheFn: func(cmd Cacheable, _ time.Duration) RedisResult { return reply(Completed(cmd)) },
			DoMultiFn: func(multi ...Completed) *redisresults {
				results := make([]RedisResult, len(multi))
				for i, cmd := range multi {
					results[i] = reply(cmd)
				}
				return &redisresults{s: results}
			},
			DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
				results := make([]RedisResult, len(multi))
				for i, cmd := range multi {
					results[i] = reply(Completed(cmd.Cmd))
				}
				return &redisresults{s: results}
			},
			ReceiveFn: func(_ context.Context, cmd Completed, _ func(PubSubMessage)) error { return reply(cmd).Error() },
		}
	}, newRetryer(defaultRetryDelayFn))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestClusterClientMovedUnknownEndpointBatchOwners(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cached %v", cached), func(t *testing.T) {
			var topologyCalls atomic.Int64
			c := newUnknownEndpointClient(t, func() RedisResult {
				if topologyCalls.Add(1) == 1 {
					return slotsResp
				}
				var ranges []RedisMessage
				for i, host := range []string{"127.0.4.1", "127.0.2.1"} {
					ranges = append(ranges, slicemsg('*', []RedisMessage{
						{typ: ':', intlen: int64(i * 8192)}, {typ: ':', intlen: int64((i+1)*8192 - 1)},
						slicemsg('*', []RedisMessage{strmsg('+', host), {typ: ':', intlen: 0}}),
					}))
				}
				return NewResult(slicemsg('*', ranges), nil)
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			var results []RedisResult
			if cached {
				results = c.DoMultiCache(ctx, CT(c.B().Get().Key("a").Cache(), time.Second), CT(c.B().Get().Key("bar").Cache(), time.Second))
			} else {
				results = c.DoMulti(ctx, c.B().Set().Key("a").Value("v").Build(), c.B().Set().Key("bar").Value("v").Build())
			}
			for _, err := range unknownEndpointErrors(results) {
				if err != nil {
					t.Fatal(err)
				}
			}
			if n := topologyCalls.Load(); n != 2 {
				t.Fatalf("got %d topology calls, want init plus one refresh for both slots", n)
			}
			if c._pick(15495, false) == c._pick(5061, false) {
				t.Fatal("the two slots should have different owners")
			}
		})
	}
}

func TestClusterClientMovedUnknownEndpointDisableRetry(t *testing.T) {
	var calls atomic.Int64
	c := newUnknownEndpointClient(t, func() RedisResult {
		if calls.Add(1) == 1 {
			return slotsResp
		}
		return slotsMultiResp
	})
	c.retry = false
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := c.Receive(ctx, c.B().Ssubscribe().Channel("a").Build(), func(PubSubMessage) {})
	if re, ok := IsRedisErr(err); !ok {
		t.Fatalf("want original MOVED, got %v", err)
	} else if _, moved := re.IsMoved(); !moved {
		t.Fatalf("want original MOVED, got %v", err)
	}
	if err := c.Receive(ctx, c.B().Ssubscribe().Channel("a").Build(), func(PubSubMessage) {}); err != nil {
		t.Fatalf("next Receive did not use the new route: %v", err)
	}
}

func TestClusterClientMovedUnknownEndpointChain(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cached %v", cached), func(t *testing.T) {
			var calls, intermediateCalls atomic.Int64
			c := newUnknownEndpointClient(t, func() RedisResult {
				switch calls.Add(1) {
				case 1:
					return slotsResp
				case 2, 3:
					return slotsMultiResp
				default:
					return NewResult(slicemsg('*', []RedisMessage{slicemsg('*', []RedisMessage{
						{typ: ':', intlen: 0}, {typ: ':', intlen: 16383},
						slicemsg('*', []RedisMessage{strmsg('+', "127.0.4.1"), {typ: ':', intlen: 0}}),
					})}), nil)
				}
			})
			makeConn := c.connFn
			c.connFn = func(dst string, opt *ClientOption) conn {
				p := makeConn(dst, opt).(*mockConn)
				if dst == "127.0.2.1:0" {
					reply := p.DoFn
					p.DoFn = func(cmd Completed) RedisResult {
						if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
							return reply(cmd)
						}
						intermediateCalls.Add(1)
						return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
					}
					p.DoCacheFn = func(cmd Cacheable, _ time.Duration) RedisResult { return p.DoFn(Completed(cmd)) }
				}
				return p
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			var err error
			if cached {
				err = c.DoCache(ctx, c.B().Get().Key("a").Cache(), time.Second).Error()
			} else {
				err = c.Do(ctx, c.B().Set().Key("a").Value("v").Build()).Error()
			}
			if err != nil {
				t.Fatal(err)
			}
			if n := intermediateCalls.Load(); n != 1 {
				t.Fatalf("sent %d commands to the intermediate owner, want 1; its MOVED must wait for another owner", n)
			}
		})
	}
}

func TestClusterClientMovedUnknownEndpointWholeBatch(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cached %v", cached), func(t *testing.T) {
			var calls atomic.Int64
			refresh := make(chan struct{}, 1)
			c := newUnknownEndpointClient(t, func() RedisResult {
				if calls.Add(1) == 1 {
					return slotsMultiResp
				}
				select {
				case refresh <- struct{}{}:
				default:
				}
				return unknownEndpointTwoOwners()
			})
			first, second, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			defer close(release)
			for i, slot := range []uint16{15495, 5061} {
				old := c._pick(slot, false).(*mockConn)
				reply := func(n int) *redisresults {
					if i == 0 {
						close(first)
					} else {
						close(second)
						<-release
					}
					results := make([]RedisResult, n)
					for j := range results {
						results[j] = NewResult(strmsg('-', fmt.Sprintf("MOVED %d ?:6379", slot)), nil)
					}
					return &redisresults{s: results}
				}
				old.DoMultiFn = func(cmds ...Completed) *redisresults { return reply(len(cmds)) }
				old.DoMultiCacheFn = func(cmds ...CacheableTTL) *redisresults { return reply(len(cmds)) }
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			done := make(chan []RedisResult, 1)
			go func() {
				if cached {
					done <- c.DoMultiCache(ctx, CT(c.B().Get().Key("a").Cache(), time.Second), CT(c.B().Get().Key("bar").Cache(), time.Second))
				} else {
					done <- c.DoMulti(ctx, c.B().Get().Key("a").Build(), c.B().Get().Key("bar").Build())
				}
			}()
			<-first
			<-second
			select {
			case <-refresh:
				t.Error("refreshed while another node's batch replies were still pending")
			case <-time.After(30 * time.Millisecond):
			}
			// Unblock the second node and require one refresh for the combined batch.
			release <- struct{}{}
			for _, err := range unknownEndpointErrors(<-done) {
				if err != nil {
					t.Fatal(err)
				}
			}
			if n := calls.Load(); n != 2 {
				t.Fatalf("got %d topology calls, want initialization plus one whole-batch refresh", n)
			}
		})
	}
}

func unknownEndpointTwoOwners() RedisResult {
	var ranges []RedisMessage
	for i, host := range []string{"127.0.4.1", "127.0.5.1"} {
		ranges = append(ranges, slicemsg('*', []RedisMessage{
			{typ: ':', intlen: int64(i * 8192)}, {typ: ':', intlen: int64((i+1)*8192 - 1)},
			slicemsg('*', []RedisMessage{strmsg('+', host), {typ: ':', intlen: 0}}),
		}))
	}
	return NewResult(slicemsg('*', ranges), nil)
}

func TestClusterClientMovedUnknownEndpointNoRetry(t *testing.T) {
	for name, run := range unknownEndpointOperations() {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int64
			c := newUnknownEndpointClient(t, func() RedisResult { calls.Add(1); return slotsResp })
			c.retry = false
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			for _, err := range run(ctx, c) {
				re, ok := IsRedisErr(err)
				if !ok {
					t.Fatalf("want original MOVED, got %v", err)
				}
				if _, moved := re.IsMoved(); !moved {
					t.Fatalf("want original MOVED, got %v", err)
				}
			}
			if n := calls.Load(); n != 2 {
				t.Fatalf("got %d topology calls with retries disabled, want 2", n)
			}
		})
	}
}

func TestClusterClientMovedUnknownEndpointTransaction(t *testing.T) {
	var calls, transactions atomic.Int64
	c := newUnknownEndpointClient(t, func() RedisResult {
		if calls.Add(1) == 1 {
			return slotsResp
		}
		return slotsMultiResp
	})
	c._pick(15495, false).(*mockConn).DoMultiFn = func(cmds ...Completed) *redisresults {
		return &redisresults{s: []RedisResult{NewResult(strmsg('+', "OK"), nil), NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil), NewResult(strmsg('-', "EXECABORT Transaction discarded"), nil)}}
	}
	makeConn := c.connFn
	c.connFn = func(dst string, opt *ClientOption) conn {
		p := makeConn(dst, opt).(*mockConn)
		if dst == "127.0.2.1:0" {
			p.DoMultiFn = func(cmds ...Completed) *redisresults {
				transactions.Add(1)
				if len(cmds) != 3 || !isMulti(cmds[0]) || !isExec(cmds[2]) {
					t.Errorf("transaction split across retries: %v", cmds)
				}
				results := make([]RedisResult, len(cmds))
				for i := range results {
					results[i] = NewResult(strmsg('+', "OK"), nil)
				}
				return &redisresults{s: results}
			}
		}
		return p
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, err := range unknownEndpointErrors(c.DoMulti(ctx, c.B().Multi().Build(), c.B().Get().Key("a").Build(), c.B().Exec().Build())) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if transactions.Load() != 1 || calls.Load() != 2 {
		t.Fatalf("transactions=%d, topology calls=%d", transactions.Load(), calls.Load())
	}
}

func TestClusterClientMovedUnknownEndpointRedirectLimit(t *testing.T) {
	for name, run := range unknownEndpointOperations() {
		if name == "Receive" {
			continue
		} // Receive has no MaxMovedRedirections policy.
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int64
			c := newUnknownEndpointClient(t, func() RedisResult {
				if calls.Add(1) == 1 {
					return slotsResp
				}
				return slotsMultiResp
			})
			c.opt.ClusterOption.MaxMovedRedirections = 1
			makeConn := c.connFn
			c.connFn = func(dst string, opt *ClientOption) conn {
				p := makeConn(dst, opt).(*mockConn)
				if dst == "127.0.2.1:0" {
					original := p.DoFn
					p.DoFn = func(cmd Completed) RedisResult {
						if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
							return original(cmd)
						}
						return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
					}
					p.DoCacheFn = func(cmd Cacheable, _ time.Duration) RedisResult { return p.DoFn(Completed(cmd)) }
					p.DoMultiFn = func(cmds ...Completed) *redisresults {
						results := make([]RedisResult, len(cmds))
						for i := range results {
							results[i] = NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
						}
						return &redisresults{s: results}
					}
					p.DoMultiCacheFn = func(cmds ...CacheableTTL) *redisresults {
						results := make([]RedisResult, len(cmds))
						for i := range results {
							results[i] = NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
						}
						return &redisresults{s: results}
					}
				}
				return p
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			for _, err := range run(ctx, c) {
				re, ok := IsRedisErr(err)
				if !ok {
					t.Fatalf("redirect limit should return MOVED without waiting for another owner: %v", err)
				}
				if _, moved := re.IsMoved(); !moved {
					t.Fatalf("want MOVED, got %v", err)
				}
			}
		})
	}
}

func TestClusterClientMovedUnknownEndpointPreservesOtherReplies(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cached %v", cached), func(t *testing.T) {
			c := newUnknownEndpointClient(t, func() RedisResult { return slotsResp })
			var resends atomic.Int64
			owner := c._pick(15495, false).(*mockConn)
			replies := func() *redisresults {
				return &redisresults{s: []RedisResult{
					NewResult(strmsg('+', "saved"), nil),
					NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil),
					NewResult(strmsg('-', "MOVED 5061 127.0.4.1:0"), nil),
				}}
			}
			owner.DoMultiFn = func(...Completed) *redisresults { return replies() }
			owner.DoMultiCacheFn = func(...CacheableTTL) *redisresults { return replies() }
			makeConn := c.connFn
			c.connFn = func(dst string, opt *ClientOption) conn {
				p := makeConn(dst, opt).(*mockConn)
				if dst == "127.0.4.1:0" {
					p.DoMultiFn = func(cmds ...Completed) *redisresults {
						resends.Add(1)
						return &redisresults{s: make([]RedisResult, len(cmds))}
					}
					p.DoMultiCacheFn = func(cmds ...CacheableTTL) *redisresults {
						resends.Add(1)
						return &redisresults{s: make([]RedisResult, len(cmds))}
					}
				}
				return p
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			var results []RedisResult
			if cached {
				results = c.DoMultiCache(ctx, CT(c.B().Get().Key("c").Cache(), time.Second), CT(c.B().Get().Key("a").Cache(), time.Second), CT(c.B().Get().Key("bar").Cache(), time.Second))
			} else {
				results = c.DoMulti(ctx, c.B().Get().Key("c").Build(), c.B().Get().Key("a").Build(), c.B().Get().Key("bar").Build())
			}
			if value, err := results[0].ToString(); err != nil || value != "saved" {
				t.Fatalf("lost successful reply: %v %v", value, err)
			}
			if err := results[1].Error(); err != context.DeadlineExceeded {
				t.Fatalf("unknown owner: want deadline error, got %v", err)
			}
			if re, ok := IsRedisErr(results[2].Error()); !ok {
				t.Fatalf("lost other redirect: %v", results[2].Error())
			} else if addr, moved := re.IsMoved(); !moved || addr != "127.0.4.1:0" {
				t.Fatalf("changed other redirect: %v", re)
			}
			if n := resends.Load(); n != 0 {
				t.Fatalf("resent other redirected commands %d times after the wait failed", n)
			}
		})
	}
}

// A replica that answers MOVED ? while the topology still lists it for the slot must not be retried without a pause.
func TestClusterClientMovedUnknownEndpointReplicaRead(t *testing.T) {
	for _, name := range []string{"DoMulti", "DoMultiCache", "ReplicaOnly Do", "ReplicaOnly DoMulti"} {
		t.Run(name, func(t *testing.T) {
			opt := &ClientOption{InitAddress: []string{"127.0.0.1:0"}}
			if strings.HasPrefix(name, "ReplicaOnly") {
				opt.ReplicaOnly = true
			} else {
				opt.SendToReplicas = func(cmd Completed) bool { return cmd.IsReadOnly() }
			}
			var refreshes atomic.Int64
			c, err := newClusterClient(opt, func(dst string, opt *ClientOption) conn {
				reply := func(cmd Completed) RedisResult {
					if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
						if dst != "127.0.0.1:0" {
							return NewResult(slicemsg('*', nil), nil)
						}
						refreshes.Add(1)
						return slotsResp
					}
					if dst == "127.0.1.1:1" {
						return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
					}
					return NewResult(strmsg('+', "OK"), nil)
				}
				return &mockConn{
					DoFn: reply,
					DoMultiFn: func(multi ...Completed) *redisresults {
						results := make([]RedisResult, len(multi))
						for i, cmd := range multi {
							results[i] = reply(cmd)
						}
						return &redisresults{s: results}
					},
					DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
						results := make([]RedisResult, len(multi))
						for i, cmd := range multi {
							results[i] = reply(Completed(cmd.Cmd))
						}
						return &redisresults{s: results}
					},
				}
			}, newRetryer(defaultRetryDelayFn))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			before := refreshes.Load()
			ctx, cancel := context.WithTimeout(context.Background(), 5*noSlotRetryInterval)
			defer cancel()
			var result RedisResult
			switch name {
			case "DoMultiCache":
				result = c.DoMultiCache(ctx, CT(c.B().Get().Key("a").Cache(), time.Second))[0]
			case "ReplicaOnly Do":
				result = c.Do(ctx, c.B().Get().Key("a").Build())
			default:
				result = c.DoMulti(ctx, c.B().Get().Key("a").Build())[0]
			}
			if !errors.Is(result.Error(), context.DeadlineExceeded) {
				t.Fatalf("got %v, want the context error", result.Error())
			}
			// One refresh per pause, plus the first one.
			if n := refreshes.Load() - before; n > 7 {
				t.Fatalf("got %d refreshes in %v, want one per %v pause", n, 5*noSlotRetryInterval, noSlotRetryInterval)
			}
		})
	}
}
