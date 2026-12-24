package rueidis

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClusterClientMovedUnknownEndpointReadSelectorRecovery(t *testing.T) {
	// After failover A remains a replica of B. Its presence in the candidate list
	// must not block a retry that selects B, nor may dispatch select again.
	recovered := NewResult(slicemsg('*', []RedisMessage{slicemsg('*', []RedisMessage{
		{typ: ':', intlen: 0}, {typ: ':', intlen: 16383},
		slicemsg('*', []RedisMessage{strmsg('+', "127.0.1.1"), {typ: ':', intlen: 1}}),
		slicemsg('*', []RedisMessage{strmsg('+', "127.0.0.1"), {typ: ':', intlen: 0}}),
	})}), nil)
	for _, policy := range []string{"primary", "changing", "stale"} {
		t.Run(policy, func(t *testing.T) {
			for _, api := range []string{"DoMulti", "DoMultiCache", "Receive"} {
				t.Run(api, func(t *testing.T) {
					var queries, selections, oldCalls, newCalls atomic.Int64
					c, err := newClusterClient(&ClientOption{
						InitAddress:    []string{":0"},
						SendToReplicas: func(Completed) bool { return true },
						ReadNodeSelector: func(_ uint16, _ []NodeInfo) int {
							if queries.Load() == 1 {
								return 0
							}
							n := selections.Add(1)
							if policy == "stale" {
								return 1
							}
							if policy == "changing" {
								return int((n - 1) % 2)
							}
							return 0
						},
						ClusterOption: ClusterOption{PreferInitAddressRefresh: true},
					}, func(dst string, _ *ClientOption) conn {
						reply := func(cmd Completed) RedisResult {
							if strings.Join(cmd.Commands(), " ") == "CLUSTER SLOTS" {
								if queries.Add(1) == 1 {
									return slotsResp
								}
								return recovered
							}
							if dst == "127.0.0.1:0" {
								oldCalls.Add(1)
								return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
							}
							newCalls.Add(1)
							return NewResult(strmsg('+', "OK"), nil)
						}
						return &mockConn{
							DoFn: reply,
							DoMultiFn: func(cmds ...Completed) *redisresults {
								results := make([]RedisResult, len(cmds))
								for i, cmd := range cmds {
									results[i] = reply(cmd)
								}
								return &redisresults{s: results}
							},
							DoMultiCacheFn: func(cmds ...CacheableTTL) *redisresults {
								results := make([]RedisResult, len(cmds))
								for i, cmd := range cmds {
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
					defer c.Close()
					timeout := time.Second
					if policy == "stale" {
						timeout = 250 * time.Millisecond
					}
					ctx, cancel := context.WithTimeout(context.Background(), timeout)
					defer cancel()
					var errs []error
					count := 10
					switch api {
					case "DoMulti":
						cmds := make([]Completed, count)
						for i := range cmds {
							cmds[i] = c.B().Get().Key("a").Build()
						}
						errs = unknownEndpointErrors(c.DoMulti(ctx, cmds...))
					case "DoMultiCache":
						cmds := make([]CacheableTTL, count)
						for i := range cmds {
							cmds[i] = CT(c.B().Get().Key("a").Cache(), time.Second)
						}
						errs = unknownEndpointErrors(c.DoMultiCache(ctx, cmds...))
					case "Receive":
						count = 1
						errs = []error{c.Receive(ctx, c.B().Ssubscribe().Channel("a").Build(), func(PubSubMessage) {})}
					}
					for _, err := range errs {
						if policy == "stale" {
							if !errors.Is(err, context.DeadlineExceeded) {
								t.Fatalf("want deadline while the selector still chooses A, got %v", err)
							}
						} else if err != nil {
							t.Fatalf("healthy selected route did not recover: %v", err)
						}
					}
					if n := oldCalls.Load(); policy != "stale" && n != int64(count) {
						t.Fatalf("sent %d commands to A, want only the initial %d", n, count)
					}
					if policy == "stale" {
						if n := queries.Load(); n > 5 {
							t.Fatalf("refreshed %d times in 250 ms without waiting", n)
						}
						if n := newCalls.Load(); n != 0 {
							t.Fatalf("ignored the selector and sent %d commands to B", n)
						}
					} else {
						if n := queries.Load(); n != 2 {
							t.Fatalf("got %d topology queries, want initialization plus one refresh", n)
						}
						if n := selections.Load(); n != 1 {
							t.Fatalf("selected a retry route %d times, want one retained choice", n)
						}
						if n := newCalls.Load(); n != int64(count) {
							t.Fatalf("sent %d commands to B, want %d", n, count)
						}
					}
				})
			}
		})
	}
}
