package rueidis

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestClusterClientMovedMissingSlotConfirmation(t *testing.T) {
	for name, run := range unknownEndpointOperations() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var queries atomic.Int32
			c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
				if queries.Add(1) == 1 {
					return slotsResp
				}
				return unknownEndpointPartialTopology(false)
			}, func(string, Completed) RedisResult { return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil) })
			done := make(chan []error, 1)
			start := time.Now()
			go func() { done <- run(context.Background(), c) }()
			select {
			case errs := <-done:
				for _, err := range errs {
					if !errors.Is(err, ErrNoSlot) {
						t.Fatalf("confirmed missing slot: %v, want ErrNoSlot", err)
					}
				}
				elapsed := time.Since(start)
				if elapsed < 5*time.Second || elapsed > 7*time.Second {
					t.Fatalf("confirmation lasted %s, want about 5 seconds", elapsed)
				}
				if n := queries.Load(); n < 40 || n > 60 {
					t.Fatalf("topology replies=%d, want paced confirmation", n)
				}
				t.Logf("background call returned ErrNoSlot in %s after %d topology replies", elapsed, queries.Load())
			case <-time.After(7 * time.Second):
				c.Close()
				<-done
				t.Fatal("background call outlived missing-slot confirmation")
			}
		})
	}
}

func TestClusterClientMovedMissingSlotTemporaryOmission(t *testing.T) {
	for name, run := range unknownEndpointOperations() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var queries atomic.Int32
			start := time.Now()
			c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
				if queries.Add(1) == 1 {
					return slotsResp
				}
				if time.Since(start) < 3200*time.Millisecond {
					return unknownEndpointPartialTopology(false)
				}
				return slotsMultiResp
			}, func(dst string, _ Completed) RedisResult {
				if dst == "127.0.0.1:0" {
					return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
				}
				return NewResult(strmsg('+', "OK"), nil)
			})
			ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
			defer cancel()
			for _, err := range run(ctx, c) {
				if err != nil {
					t.Fatal(err)
				}
			}
			t.Logf("recovered after %s of temporary omission", time.Since(start))
		})
	}
}

func TestClusterClientMissingSlotConfirmationResetsAndIsIndependent(t *testing.T) {
	now := time.Now()
	c := &clusterClient{retry: true}
	moved := []unknownMoved{
		{slot: 15495, index: 0, missingSince: now.Add(-missingSlotConfirmTimeout - time.Second)},
		{slot: 5061, index: 1, missingSince: now},
	}
	if c.resolveMoved(moved) || !moved[0].noSlot || moved[1].noSlot {
		t.Fatalf("different missing ranges must keep independent confirmation windows: %+v", moved)
	}
	// An explicitly advertised failover must reset even an expired missing-range timer.
	c.unresolved = [][2]int64{{8193, 16383}}
	if c.resolveMoved(moved) || moved[0].noSlot || !moved[0].missingSince.IsZero() {
		t.Fatalf("advertised unresolved range was treated as removed: %+v", moved[0])
	}
	c.unresolved = nil
	c.resolveMoved(moved)
	if moved[0].noSlot || moved[0].missingSince.Before(now) {
		t.Fatal("absence did not begin a new confirmation window")
	}
	// A usable read route also interrupts confirmation, even for a write waiting on its primary.
	c.rslots = make([][]NodeInfo, 16384)
	c.rslots[15495] = nodes{{conn: &mockConn{}}}
	moved[0].missingSince = now.Add(-missingSlotConfirmTimeout - time.Second)
	c.resolveMoved(moved)
	if moved[0].noSlot || !moved[0].missingSince.IsZero() {
		t.Fatal("known read route did not reset missing-range confirmation")
	}
	c.rslots = nil
	target := &mockConn{}
	c.wslots[15495] = target
	moved[0].missingSince = now.Add(-missingSlotConfirmTimeout - time.Second)
	c.resolveMoved(moved)
	if moved[0].target != target || moved[0].noSlot || !moved[0].missingSince.IsZero() {
		t.Fatal("recovered route lost to an expired confirmation timer")
	}
}

func TestClusterClientMissingSlotConfirmationKeepsOtherBatchReplies(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cached=%v", cached), func(t *testing.T) {
			t.Parallel()
			var queries, otherSends atomic.Int32
			c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
				if queries.Add(1) == 1 {
					return slotsResp
				}
				return unknownEndpointPartialTopology(false)
			}, func(dst string, cmd Completed) RedisResult {
				if cmd.Commands()[1] == "a" {
					return NewResult(strmsg('-', "MOVED 15495 ?:6379"), nil)
				}
				if dst == "127.0.0.1:0" {
					return NewResult(strmsg('-', "MOVED 5061 127.0.4.1:0"), nil)
				}
				otherSends.Add(1)
				return NewResult(strmsg('+', "OK"), nil)
			})
			ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
			defer cancel()
			var results []RedisResult
			if cached {
				results = c.DoMultiCache(ctx, CT(c.B().Get().Key("a").Cache(), time.Second), CT(c.B().Get().Key("bar").Cache(), time.Second))
			} else {
				results = c.DoMulti(ctx, c.B().Get().Key("a").Build(), c.B().Get().Key("bar").Build())
			}
			if !errors.Is(results[0].Error(), ErrNoSlot) {
				t.Fatalf("missing slot: %v", results[0].Error())
			}
			if err := results[1].Error(); err != nil {
				t.Fatalf("unrelated redirected slot: %v", err)
			}
			if otherSends.Load() != 1 {
				t.Fatalf("successful ordinary redirect sent %d times", otherSends.Load())
			}
		})
	}
}

func TestClusterClientMissingSlotConfirmationFailsTransactionAndFollowingRead(t *testing.T) {
	t.Parallel()
	var queries atomic.Int32
	c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult {
		if queries.Add(1) == 1 {
			return slotsResp
		}
		return unknownEndpointPartialTopology(false)
	}, func(_ string, cmd Completed) RedisResult {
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
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	results := c.DoMulti(ctx, c.B().Multi().Build(), c.B().Set().Key("a").Value("new").Build(), c.B().Exec().Build(), c.B().Get().Key("a").Build())
	for i, r := range results {
		if !errors.Is(r.Error(), ErrNoSlot) {
			t.Errorf("result %d = %v, want ErrNoSlot", i, r.Error())
		}
	}
}
