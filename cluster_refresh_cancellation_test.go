package rueidis

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestClusterClientMovedUnknownEndpointCancelDuringRefresh(t *testing.T) {
	for name, run := range unknownEndpointOperations() {
		t.Run(name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			released := false
			defer func() {
				if !released {
					close(release)
				}
			}()
			var queries atomic.Int64
			c := newUnknownEndpointClient(t, func() RedisResult {
				switch queries.Add(1) {
				case 1:
					return slotsResp
				case 2:
					close(entered)
					<-release
				}
				return slotsMultiResp
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			first := make(chan []error, 1)
			go func() { first <- run(ctx, c) }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("topology query did not start")
			}
			liveCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			follower := make(chan []error, 1)
			go func() { follower <- run(liveCtx, c) }()
			deadline := time.Now().Add(time.Second)
			for c.sc.suppressing() < 2 {
				if time.Now().After(deadline) {
					t.Fatal("follower did not join the refresh")
				}
				runtime.Gosched()
			}
			cancel()
			select {
			case errs := <-first:
				for _, err := range errs {
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("cancelled caller got %v", err)
					}
				}
			case <-time.After(time.Second):
				t.Fatal("caller stayed blocked on the topology query after cancellation")
			}
			select {
			case errs := <-follower:
				t.Fatalf("follower stopped before the shared query completed: %v", errs)
			default:
			}
			close(release)
			released = true
			select {
			case errs := <-follower:
				for _, err := range errs {
					if err != nil {
						t.Fatalf("cancelling the initiator broke another caller: %v", err)
					}
				}
			case <-time.After(time.Second):
				t.Fatal("follower did not finish after the query completed")
			}
			if n := queries.Load(); n != 2 {
				t.Fatalf("got %d topology queries, want initialization plus one shared refresh", n)
			}
		})
	}
}
