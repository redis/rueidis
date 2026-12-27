package rueidis

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Slot 15495 ("a") has no owner after this refresh; slot 5061 ("bar") does.
func unknownEndpointPartialTopology(withReplica bool) RedisResult {
	node := func(host string, port int64) RedisMessage {
		return slicemsg(typeArray, []RedisMessage{strmsg('+', host), {typ: typeInteger, intlen: port}})
	}
	shard := []RedisMessage{{typ: typeInteger, intlen: 0}, {typ: typeInteger, intlen: 8192}, node("127.0.0.1", 0)}
	if withReplica {
		shard = append(shard, node("127.0.1.1", 1))
	}
	return NewResult(slicemsg(typeArray, []RedisMessage{slicemsg(typeArray, shard)}), nil)
}

func unknownEndpointBatch(ctx context.Context, c *clusterClient, cached, write bool) []RedisResult {
	if cached {
		return c.DoMultiCache(ctx, CT(c.B().Get().Key("bar").Cache(), time.Second), CT(c.B().Get().Key("a").Cache(), time.Second))
	}
	if write {
		return c.DoMulti(ctx, c.B().Set().Key("bar").Value("v").Build(), c.B().Get().Key("a").Build())
	}
	return c.DoMulti(ctx, c.B().Get().Key("bar").Build(), c.B().Get().Key("a").Build())
}

func awaitUnknownEndpointBatch(t *testing.T, done <-chan []RedisResult) []RedisResult {
	t.Helper()
	select {
	case results := <-done:
		return results
	case <-time.After(time.Second):
		t.Fatal("batch did not stop after cancellation")
		return nil
	}
}

func TestClusterClientMovedUnknownEndpointReplicaOnlyWriteReachesPrimaryWhileOtherSlotParked(t *testing.T) {
	for _, cached := range []bool{false, true} {
		name := "DoMulti"
		if cached {
			name = "DoMultiCache"
		}
		t.Run(name, func(t *testing.T) {
			var queries, primarySends, replicaSends atomic.Int32
			primaryReached := make(chan struct{})
			c := newMovedEndpointClient(t, ClientOption{ReplicaOnly: true}, func() RedisResult {
				if queries.Add(1) == 1 {
					return slotsResp
				}
				return unknownEndpointPartialTopology(true)
			}, func(dst string, cmd Completed) RedisResult {
				if cmd.Commands()[1] == "a" {
					return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
				}
				switch dst {
				case "127.0.1.1:1":
					replicaSends.Add(1)
					return NewResult(strmsg('-', "MOVED 5061 127.0.0.1:0"), nil)
				case "127.0.0.1:0":
					if primarySends.Add(1) == 1 {
						close(primaryReached)
					}
					return NewResult(strmsg('+', "OK"), nil)
				}
				return NewResult(strmsg('+', "OK"), nil)
			})
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			done := make(chan []RedisResult, 1)
			go func() { done <- unknownEndpointBatch(ctx, c, cached, true) }()
			progressed := false
			select {
			case <-primaryReached:
				progressed = ctx.Err() == nil
			case <-time.After(time.Second):
			}
			cancel()
			results := awaitUnknownEndpointBatch(t, done)
			if !progressed {
				t.Fatalf("redirect did not reach primary while the other slot was parked: replica=%d primary=%d", replicaSends.Load(), primarySends.Load())
			}
			if err := results[0].Error(); err != nil {
				t.Fatalf("redirected command: %v", err)
			}
			if !errors.Is(results[1].Error(), context.Canceled) {
				t.Fatalf("parked slot: %v", results[1].Error())
			}
			if primarySends.Load() != 1 || replicaSends.Load() != 1 {
				t.Fatalf("redirect bounced: replica=%d primary=%d", replicaSends.Load(), primarySends.Load())
			}
		})
	}
}

func TestClusterClientMovedUnknownEndpointRetryPolicyHonoredWhileOtherSlotParked(t *testing.T) {
	for _, cached := range []bool{false, true} {
		name := "DoMulti"
		if cached {
			name = "DoMultiCache"
		}
		t.Run(name, func(t *testing.T) {
			var queries, sends, policyCalls atomic.Int32
			rounds := make(chan struct{})
			var once sync.Once
			c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
				n := queries.Add(1)
				if n == 1 {
					return slotsResp
				}
				if n >= 4 {
					once.Do(func() { close(rounds) })
				}
				return unknownEndpointPartialTopology(false)
			}, func(_ string, cmd Completed) RedisResult {
				if cmd.Commands()[1] == "a" {
					return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
				}
				sends.Add(1)
				return NewErrorResult(io.EOF)
			})
			c.retryHandler = newRetryer(func(int, Completed, error) time.Duration { policyCalls.Add(1); return -1 })
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			done := make(chan []RedisResult, 1)
			go func() { done <- unknownEndpointBatch(ctx, c, cached, false) }()
			waited := false
			select {
			case <-rounds:
				waited = true
			case results := <-done:
				t.Fatalf("batch returned before its parked slot was canceled: %v", unknownEndpointErrors(results))
			case <-time.After(time.Second):
			}
			cancel()
			results := awaitUnknownEndpointBatch(t, done)
			if !waited {
				t.Fatal("parked slot did not keep refreshing")
			}
			if sends.Load() != 1 || policyCalls.Load() != 1 {
				t.Fatalf("rejected command was retried: sends=%d policy calls=%d", sends.Load(), policyCalls.Load())
			}
			if !errors.Is(results[0].Error(), io.EOF) {
				t.Fatalf("rejected command lost its result: %v", results[0].Error())
			}
			if !errors.Is(results[1].Error(), context.Canceled) {
				t.Fatalf("parked slot: %v", results[1].Error())
			}
		})
	}
}

type unknownEndpointRetryObserver struct {
	retryHandler
	waits atomic.Int32
}

func (r *unknownEndpointRetryObserver) WaitForRetry(ctx context.Context, d time.Duration) {
	r.waits.Add(1)
	r.retryHandler.WaitForRetry(ctx, d)
}

func TestClusterClientMovedUnknownEndpointResumedRetryWaitsAndAdvancesAttempt(t *testing.T) {
	for _, cached := range []bool{false, true} {
		name := "DoMulti"
		if cached {
			name = "DoMultiCache"
		}
		t.Run(name, func(t *testing.T) {
			var queries, sends, lastAttempt atomic.Int32
			advanced := make(chan struct{})
			var once sync.Once
			c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
				if queries.Add(1) == 1 {
					return slotsResp
				}
				return unknownEndpointPartialTopology(false)
			}, func(_ string, cmd Completed) RedisResult {
				if cmd.Commands()[1] == "a" {
					return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
				}
				sends.Add(1)
				return NewErrorResult(io.EOF)
			})
			observer := &unknownEndpointRetryObserver{retryHandler: newRetryer(func(attempt int, _ Completed, _ error) time.Duration {
				lastAttempt.Store(int32(attempt))
				if attempt >= 2 {
					once.Do(func() { close(advanced) })
					return -1
				}
				return 20 * time.Millisecond
			})}
			c.retryHandler = observer
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			done := make(chan []RedisResult, 1)
			go func() { done <- unknownEndpointBatch(ctx, c, cached, false) }()
			progressed := false
			select {
			case <-advanced:
				progressed = true
			case <-time.After(time.Second):
			}
			cancel()
			results := awaitUnknownEndpointBatch(t, done)
			if !progressed || lastAttempt.Load() != 2 || observer.waits.Load() == 0 {
				t.Fatalf("retry policy bypassed: attempt=%d waits=%d sends=%d", lastAttempt.Load(), observer.waits.Load(), sends.Load())
			}
			if sends.Load() > 3 {
				t.Fatalf("too many sends before policy rejection: %d", sends.Load())
			}
			if !errors.Is(results[0].Error(), io.EOF) {
				t.Fatalf("retry result: %v", results[0].Error())
			}
			if !errors.Is(results[1].Error(), context.Canceled) {
				t.Fatalf("parked slot: %v", results[1].Error())
			}
		})
	}
}
