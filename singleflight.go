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
	err error
	ch  chan struct{}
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
	c.mu.Lock()
	c.cn++
	fl := c.fl
	if fl == nil {
		fl = &flight{ch: make(chan struct{})}
		c.fl = fl
		go c.do(fl, fn)
	}
	c.mu.Unlock()
	select {
	case <-fl.ch:
		return fl.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// DelayDo sleeps for delay then runs fn, deduping concurrent callers via singleflight.
func (c *call) DelayDo(delay time.Duration, fn func() error) {
	c.mu.Lock()
	if c.fl != nil {
		c.mu.Unlock()
		return
	}
	fl := &flight{ch: make(chan struct{})}
	c.fl = fl
	c.cn++
	c.mu.Unlock()
	go func(delay time.Duration, fl *flight, fn func() error) {
		time.Sleep(delay)
		c.do(fl, fn)
	}(delay, fl, fn)
}

func (c *call) do(fl *flight, fn func() error) error {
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
