package rueidislock

import (
	"context"
	"errors"
	"math/rand"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/rueidis"
)

// hookClient lets a test run code right before and right after a command is executed.
type hookClient struct {
	rueidis.Client
	before func(ctx context.Context)
	after  func(ctx context.Context)
}

func (c *hookClient) Do(ctx context.Context, cmd rueidis.Completed) rueidis.RedisResult {
	if c.before != nil {
		c.before(ctx)
	}
	res := c.Client.Do(ctx, cmd)
	if c.after != nil {
		c.after(ctx)
	}
	return res
}

type ctxTag struct{}

func tagOf(ctx context.Context) string {
	s, _ := ctx.Value(ctxTag{}).(string)
	return s
}

func newHookedLocker(t *testing.T, prefix string, before, after func(ctx context.Context)) *locker {
	t.Helper()
	impl, err := NewLocker(LockerOption{
		KeyMajority:  1,
		KeyPrefix:    prefix,
		TryNextAfter: 5 * time.Second, // keep the context of a held back acquire alive
		ClientOption: rueidis.ClientOption{InitAddress: address, SelectDB: testDB},
		ClientBuilder: func(o rueidis.ClientOption) (rueidis.Client, error) {
			c, err := rueidis.NewClient(o)
			return &hookClient{Client: c, before: before, after: after}, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return impl.(*locker)
}

// warmup loads the lua scripts, otherwise the first command of a test is a NOSCRIPT retry.
func warmup(t *testing.T, l Locker, name string) {
	t.Helper()
	_, cancel, err := l.TryWithContext(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
}

// The deadline of a try may pass after the lock is granted but before try looks at its timer, for example
// when the goroutine is not scheduled for a while. try then returns ErrNotLocked, so its caller releases the gate.
// The monitoring of the lock must not release it for the second time.
func TestTryWithContextReleasesGateOnce(t *testing.T) {
	name := "gate-once-" + strconv.Itoa(rand.Int())
	var stall atomic.Bool
	var gate atomic.Pointer[gate]
	var l *locker
	l = newHookedLocker(t, "gateonce", nil, func(ctx context.Context) {
		if stall.CompareAndSwap(true, false) {
			l.mu.RLock()
			gate.Store(l.gates[name])
			l.mu.RUnlock()
			time.Sleep(250 * time.Millisecond) // the lock is granted, but the deadline passes
		}
	})
	defer l.Close()
	warmup(t, l, name)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	stall.Store(true)
	_, release, err := l.TryWithContext(ctx, name)
	if release != nil {
		release()
	}
	if !errors.Is(err, ErrNotLocked) {
		t.Fatalf("unexpected err %v", err)
	}
	g := gate.Load()
	if g == nil {
		t.Fatal("the stall did not happen")
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	if g.w != 0 {
		t.Fatalf("the reference count of the gate is %d, but nobody uses it", g.w)
	}
}

// A gate must stay registered as long as someone waits on it. Otherwise, invalidations of the lock are delivered to
// another gate, and the waiter is never woken up even though the lock is free.
func TestWaiterIsWokenAfterTryExpiredWhileGranted(t *testing.T) {
	name := "gate-wake-" + strconv.Itoa(rand.Int())
	const prefix = "gatewake"
	var stall, hold atomic.Bool
	var gateOfT atomic.Pointer[gate]
	held := make(chan struct{})
	proceed := make(chan struct{})
	var heldOnce atomic.Bool
	var l *locker
	l = newHookedLocker(t, prefix,
		func(ctx context.Context) {
			if tagOf(ctx) == "waiter" && hold.Load() { // hold back the next attempt of the waiter before it reaches redis
				if heldOnce.CompareAndSwap(false, true) {
					close(held)
				}
				<-proceed
			}
		},
		func(ctx context.Context) {
			if tagOf(ctx) == "try" && stall.CompareAndSwap(true, false) {
				l.mu.RLock()
				gateOfT.Store(l.gates[name])
				l.mu.RUnlock()
				time.Sleep(250 * time.Millisecond)
			}
		})
	defer l.Close()
	other, err := NewLocker(LockerOption{KeyMajority: 1, KeyPrefix: prefix, ClientOption: rueidis.ClientOption{InitAddress: address, SelectDB: testDB}})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	warmup(t, l, name)
	warmup(t, other, name)
	bg := context.Background()

	// the lock is held by another locker, so the waiter has to wait for it.
	_, releaseOther, err := other.WithContext(bg, name)
	if err != nil {
		t.Fatal(err)
	}
	src, cancelSrc := context.WithCancel(context.WithValue(bg, ctxTag{}, "waiter"))
	defer cancelSrc()
	type result struct {
		release context.CancelFunc
		err     error
	}
	got := make(chan result, 1)
	go func() {
		_, release, err := l.WithContext(src, name)
		got <- result{release, err}
	}()
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		l.mu.RLock()
		g := l.gates[name]
		waiting := g != nil && g.w == 1
		l.mu.RUnlock()
		if waiting {
			break
		}
		if time.Since(start) > 3*time.Second {
			t.Fatal("the waiter is not waiting")
		}
	}
	time.Sleep(100 * time.Millisecond)

	// the lock is released and the waiter retries, but its attempt is held back for now.
	hold.Store(true)
	releaseOther()
	select {
	case <-held:
	case <-time.After(3 * time.Second):
		t.Fatal("the waiter did not retry")
	}

	// then a try gets the lock, but its deadline passes before it can return the lock.
	stall.Store(true)
	ctx, cancel := context.WithTimeout(context.WithValue(bg, ctxTag{}, "try"), 100*time.Millisecond)
	_, release, err := l.TryWithContext(ctx, name)
	if release != nil {
		release()
	}
	cancel()
	if !errors.Is(err, ErrNotLocked) {
		t.Fatalf("unexpected err %v", err)
	}
	l.mu.RLock()
	registered := l.gates[name] != nil
	l.mu.RUnlock()
	if !registered {
		t.Fatal("the gate is removed while the waiter still uses it")
	}
	// A wake-up token that is left in the gate by the try would wake the waiter by accident and hide the problem.
	// Remove it, so that the waiter depends on the invalidation of the lock only.
	select {
	case <-gateOfT.Load().ch:
	default:
	}

	// the lock is taken by another locker again, and the attempt of the waiter fails.
	_, releaseOther, err = other.WithContext(bg, name)
	if err != nil {
		t.Fatal(err)
	}
	close(proceed)
	time.Sleep(200 * time.Millisecond)

	// when the lock is released at last, the waiter must get it.
	releaseOther()
	select {
	case r := <-got:
		if r.err != nil {
			t.Fatal(r.err)
		}
		r.release()
	case <-time.After(3 * time.Second):
		t.Fatal("the waiter is not woken up although the lock is free")
	}
}
