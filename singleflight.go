package rueidis

import (
	"context"
	"sync"
	"time"
)

// flight is the shared state of one fn execution. err is written exactly once,
// before ch is closed, so any goroutine that observed the close may read err
// without further synchronization.
type flight struct {
	err       error
	ch        chan struct{}
	now       chan struct{} // closes when a delayed run should start immediately
	cut       bool          // guarded by call.mu
	notBefore time.Time     // guarded by call.mu
	started   bool          // guarded by call.mu
}

type call struct {
	ts time.Time
	fl *flight
	cn int
	mu sync.Mutex
}

// Do runs fn, deduping concurrent callers: a caller that arrives while fn is
// already running does not start a second run — it waits for the running one
// and returns its error.
//
// The waiting caller must get the real error. It used to get nil even when fn
// failed, and nil looks like success. sentinelClient.refreshRetry retries
// refresh() until it returns nil, so a refreshRetry that waited on someone
// else's failed refresh stopped retrying while the master was still
// unresolved. clusterClient.pick reported the same failure as ErrNoSlot rather
// than the refresh error behind it.
func (c *call) Do(ctx context.Context, fn func() error) error {
	return c.join(ctx, fn, false, 0)
}

// DoNow joins or starts a background run, ending a pending DelayDo delay immediately.
// Each caller can stop waiting without cancelling the shared run.
func (c *call) DoNow(ctx context.Context, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.join(ctx, fn, true, 0)
}

// DoNowInterval bounds successive refresh rounds while sharing concurrent callers.
func (c *call) DoNowInterval(ctx context.Context, fn func() error, interval time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.join(ctx, fn, true, interval)
}
func (c *call) join(ctx context.Context, fn func() error, now bool, interval time.Duration) error {
	c.mu.Lock()
	c.cn++
	fl := c.fl
	if fl == nil {
		fl = &flight{ch: make(chan struct{}), notBefore: c.ts.Add(interval)}
		c.fl = fl
		c.mu.Unlock()
		// The caller starting a foreground refresh must be able to cancel its
		// wait too. The shared work continues for any other callers.
		go c.do(fl, fn)
	} else {
		// Capture and wake the same flight under the lock. Calling Do after waking
		// could start a second run if the first finished before Do acquired the lock.
		if now && !fl.started && interval > 0 {
			fl.notBefore = c.ts.Add(interval)
		}
		if now && fl.now != nil && !fl.cut {
			fl.cut = true
			close(fl.now)
		}
		c.mu.Unlock()
	}
	if ctxCh := ctx.Done(); ctxCh != nil {
		select {
		case <-fl.ch:
		case <-ctxCh:
			return ctx.Err()
		}
	} else {
		<-fl.ch
	}
	return fl.err
}

// DelayDo sleeps for delay then runs fn, deduping concurrent callers via singleflight.
func (c *call) DelayDo(delay time.Duration, fn func() error) {
	c.mu.Lock()
	if c.fl != nil {
		c.mu.Unlock()
		return
	}
	fl := &flight{ch: make(chan struct{}), now: make(chan struct{})}
	c.fl = fl
	c.cn++
	c.mu.Unlock()
	go func(delay time.Duration, fl *flight, fn func() error) {
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-fl.now:
			timer.Stop()
		}
		c.do(fl, fn)
	}(delay, fl, fn)
}

func (c *call) do(fl *flight, fn func() error) error {
	c.mu.Lock()
	fl.started = true
	delay := time.Until(fl.notBefore)
	c.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	fl.err = fn()
	c.mu.Lock()
	c.fl = nil
	c.cn = 0
	c.ts = time.Now()
	c.mu.Unlock()
	close(fl.ch)
	return fl.err
}

func (c *call) suppressing() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cn
}
