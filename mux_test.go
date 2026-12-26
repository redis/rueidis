package rueidis

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"reflect"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/redis/rueidis/internal/cmds"
)

func setupMux(wires []*mockWire) (conn *mux, checkClean func(t *testing.T)) {
	return setupMuxWithOption(wires, &ClientOption{})
}

func setupMuxWithOption(wires []*mockWire, option *ClientOption) (conn *mux, checkClean func(t *testing.T)) {
	var mu sync.Mutex
	var count = -1
	wfn := func(_ context.Context) wire {
		mu.Lock()
		defer mu.Unlock()
		count++
		return wires[count]
	}
	if option.BlockingPipeline == 0 {
		option.BlockingPipeline = DefaultBlockingPipeline
	}
	return newMux("", option, (*mockWire)(nil), (*mockWire)(nil), wfn, wfn), func(t *testing.T) {
		if count != len(wires)-1 {
			t.Fatalf("there is %d remaining unused wires", len(wires)-count-1)
		}
	}
}

func TestNewMuxDailErr(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	synctest.Test(t, func(t *testing.T) {
		var c atomic.Int64
		e := errors.New("any")
		m := makeMux("", &ClientOption{}, func(ctx context.Context, dst string, opt *ClientOption) (net.Conn, error) {
			timer := time.NewTimer(time.Millisecond * 10) // delay time
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-timer.C:
				// noop
			}
			c.Add(1)
			return nil, e
		})
		if err := m.Dial(); err != e {
			t.Fatalf("unexpected return %v", err)
		}
		ctx1, cancel1 := context.WithTimeout(context.Background(), time.Millisecond)
		defer cancel1()
		if _, err := m._pipe(ctx1, 0); err != context.DeadlineExceeded {
			t.Fatalf("unexpected return %v", err)
		}
		if c.Load() != 1 {
			t.Fatalf("dialFn not called")
		}
		if w := m.pipe(context.Background(), 0); w != m.dead { // c = 2
			t.Fatalf("unexpected wire %v", w)
		}
		ctx2, cancel2 := context.WithTimeout(context.Background(), time.Millisecond)
		defer cancel2()
		if w := m.pipe(ctx2, 0); w.Error() != context.DeadlineExceeded {
			t.Fatalf("unexpected wire %v", w)
		}
		if err := m.Dial(); err != e { // c = 3
			t.Fatalf("unexpected return %v", err)
		}
		if w := m.Acquire(context.Background()); w != m.dead {
			t.Fatalf("unexpected wire %v", w)
		}
		ctx3, cancel3 := context.WithTimeout(context.Background(), time.Millisecond)
		defer cancel3()
		if w := m.Acquire(ctx3); w != m.dead {
			t.Fatalf("unexpected wire %v", w)
		}
		ctx4, cancel4 := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel4()
		if w := m.Acquire(ctx4); w != m.dead {
			t.Fatalf("unexpected wire %v", w)
		}
		if c.Load() != 5 {
			t.Fatalf("dialFn not called %v", c.Load())
		}
	})
}

func TestMuxClosedStaysClosed(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	e := errors.New("any")
	var dials int64
	dial := func(ctx context.Context, dst string, opt *ClientOption) (net.Conn, error) {
		atomic.AddInt64(&dials, 1)
		return nil, e
	}

	m := makeMux("", &ClientOption{}, dial)
	m.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.Do(ctx, cmds.NewCompleted([]string{"PING"}))
	m.Do(context.Background(), cmds.NewCompleted([]string{"PING"}))
	if n := atomic.LoadInt64(&dials); n != 0 {
		t.Fatalf("closed mux dialed %d times", n)
	}

	m2 := makeMux("", &ClientOption{}, dial)
	if err := m2.Dial(); err != e {
		t.Fatalf("unexpected dial error %v", err)
	}
	atomic.StoreInt64(&dials, 0)
	m2.Close()
	m2.Do(context.Background(), cmds.NewCompleted([]string{"PING"}))
	m2.Do(context.Background(), cmds.NewCompleted([]string{"PING"}))
	if n := atomic.LoadInt64(&dials); n != 0 {
		t.Fatalf("closed mux dialed %d times after a failed dial", n)
	}
}

func TestNewMux(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	n1, n2 := net.Pipe()
	mock := &redisMock{t: t, buf: bufio.NewReader(n2), conn: n2}
	go func() {
		mock.Expect("HELLO", "3").
			Reply(slicemsg(
				'%',
				[]RedisMessage{
					strmsg('+', "proto"),
					{typ: ':', intlen: 3},
				},
			))
		mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
			ReplyString("OK")
		mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
			ReplyError("UNKNOWN COMMAND")
		mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
			ReplyError("UNKNOWN COMMAND")
		mock.Expect("PING").ReplyString("OK")
		mock.Close()
	}()
	m := makeMux("", &ClientOption{}, func(_ context.Context, dst string, opt *ClientOption) (net.Conn, error) {
		return n1, nil
	})
	if err := m.Dial(); err != nil {
		t.Fatalf("unexpected error %v", err)
	}

	t.Run("Override with previous mux", func(t *testing.T) {
		m2 := makeMux("", &ClientOption{}, func(_ context.Context, dst string, opt *ClientOption) (net.Conn, error) {
			return n1, nil
		})
		m2.Override(m)
		if err := m2.Dial(); err != nil {
			t.Fatalf("unexpected error %v", err)
		}
		m2.Close()
	})
}

func TestNewMuxPipelineMultiplex(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	for _, v := range []int{-1, 0, 1, 2} {
		m := makeMux("", &ClientOption{PipelineMultiplex: v}, func(_ context.Context, dst string, opt *ClientOption) (net.Conn, error) { return nil, nil })
		if (v < 0 && len(m.muxwires) != 1) || (v >= 0 && len(m.muxwires) != 1<<v) {
			t.Fatalf("unexpected len(m.muxwires): %v", len(m.muxwires))
		}
	}
}

func TestMuxAddr(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	m := makeMux("dst1", &ClientOption{}, nil)
	if m.Addr() != "dst1" {
		t.Fatalf("unexpected m.Addr != dst1")
	}
}

func TestMuxOptInCmd(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	if m := makeMux("dst1", &ClientOption{
		ClientTrackingOptions: []string{"OPTOUT"},
	}, nil); m.OptInCmd() != cmds.OptInNopCmd {
		t.Fatalf("unexpected OptInCmd")
	}
	if m := makeMux("dst1", &ClientOption{
		ClientTrackingOptions: []string{"PREFIX", "a", "BCAST"},
	}, nil); m.OptInCmd() != cmds.OptInNopCmd {
		t.Fatalf("unexpected OptInCmd")
	}
	if m := makeMux("dst1", &ClientOption{
		ClientTrackingOptions: nil,
	}, nil); m.OptInCmd() != cmds.OptInCmd {
		t.Fatalf("unexpected OptInCmd")
	}
}

func TestMuxDialSuppress(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	var wires, waits, done int64
	blocking := make(chan struct{})
	m := newMux("", &ClientOption{}, (*mockWire)(nil), (*mockWire)(nil), func(_ context.Context) wire {
		atomic.AddInt64(&wires, 1)
		<-blocking
		return &mockWire{}
	}, func(_ context.Context) wire {
		return &mockWire{}
	})
	for range 1000 {
		go func() {
			atomic.AddInt64(&waits, 1)
			m.Info()
			atomic.AddInt64(&done, 1)
		}()
	}
	for atomic.LoadInt64(&waits) != 1000 {
		runtime.Gosched()
	}
	close(blocking)
	for atomic.LoadInt64(&done) != 1000 {
		runtime.Gosched()
	}
	if atomic.LoadInt64(&wires) != 1 {
		t.Fatalf("wireFn is not suppressed")
	}
}

func TestMuxSharedDialContext(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	type key struct{}
	// setup starts a dial from a first caller and lets a second caller wait for it.
	setup := func(t *testing.T, first context.Context, result *mockWire) (m *mux, dials *atomic.Int64, release chan struct{}, errs [2]chan error) {
		dials = &atomic.Int64{}
		release = make(chan struct{})
		m = newMux("", &ClientOption{}, (*mockWire)(nil), (*mockWire)(nil), func(ctx context.Context) wire {
			dials.Add(1)
			if ctx.Value(key{}) != "first" {
				t.Errorf("the dial lost the context values")
			}
			select {
			case <-release:
				return result
			case <-ctx.Done():
				t.Errorf("the dial was stopped by its caller: %v", ctx.Err())
				return &mockWire{}
			}
		}, nil)
		for i, ctx := range []context.Context{first, context.Background()} {
			errs[i] = make(chan error, 1)
			go func() {
				_, err := m._pipe(ctx, 0)
				errs[i] <- err
			}()
			synctest.Wait()
		}
		return m, dials, release, errs
	}

	t.Run("canceled caller", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "first"))
			w := &mockWire{}
			m, dials, release, errs := setup(t, ctx, w)
			cancel()
			if err := <-errs[0]; err != context.Canceled {
				t.Fatalf("unexpected err %v", err)
			}
			close(release)
			if err := <-errs[1]; err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			if got := m.pipe(context.Background(), 0); got != w || dials.Load() != 1 {
				t.Fatalf("the shared wire is not kept: %v, %d dials", got, dials.Load())
			}
		})
	})

	t.Run("expired caller", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), key{}, "first"), time.Second)
			defer cancel()
			_, _, release, errs := setup(t, ctx, &mockWire{})
			start := time.Now()
			if err := <-errs[0]; err != context.DeadlineExceeded || time.Since(start) != time.Second {
				t.Fatalf("unexpected err %v after %v", err, time.Since(start))
			}
			close(release)
			if err := <-errs[1]; err != nil {
				t.Fatalf("unexpected err %v", err)
			}
		})
	})

	t.Run("expired waiter", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, _, release, errs := setup(t, context.WithValue(context.Background(), key{}, "first"), &mockWire{})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			start := time.Now()
			if w, err := m._pipe(ctx, 0); err != context.DeadlineExceeded || w.Error() != err || time.Since(start) != time.Second {
				t.Fatalf("unexpected err %v after %v", err, time.Since(start))
			}
			close(release)
			for _, ch := range errs {
				if err := <-ch; err != nil {
					t.Fatalf("unexpected err %v", err)
				}
			}
		})
	})

	t.Run("canceled before the dial", func(t *testing.T) {
		m := newMux("", &ClientOption{}, (*mockWire)(nil), (*mockWire)(nil), func(context.Context) wire {
			t.Errorf("unexpected dial")
			return &mockWire{}
		}, nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := m._pipe(ctx, 0); err != context.Canceled {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("dial without the caller's deadline", func(t *testing.T) {
		e := errors.New("any")
		m := makeMux("", &ClientOption{}, func(ctx context.Context, _ string, _ *ClientOption) (net.Conn, error) {
			if _, ok := ctx.Deadline(); ok {
				t.Errorf("unexpected deadline")
			}
			return nil, e
		})
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, err := m._pipe(ctx, 0); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})
}

//gocyclo:ignore
func TestMuxReuseWire(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("reuse wire if no error", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewResult(strmsg('+', "PONG"), nil)
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		for range 2 {
			if err := m.Do(context.Background(), cmds.NewCompleted([]string{"PING"})).Error(); err != nil {
				t.Fatalf("unexpected error %v", err)
			}
		}
		m.Close()
	})

	t.Run("reuse blocking (dpool) pool", func(t *testing.T) {
		blocking := make(chan struct{})
		response := make(chan RedisResult)
		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewResult(strmsg('+', "ACQUIRED"), nil)
				},
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					blocking <- struct{}{}
					return <-response
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wire1 := m.dpool.Acquire(context.Background())

		go func() {
			// this should use the second wire
			if val, err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"PING"})).ToString(); err != nil {
				t.Errorf("unexpected error %v", err)
			} else if val != "BLOCK_RESPONSE" {
				t.Errorf("unexpected response %v", val)
			}
			close(blocking)
		}()
		<-blocking

		m.dpool.Store(wire1)
		// this should use the first wire
		if val, err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"PING"})).ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "ACQUIRED" {
			t.Fatalf("unexpected response %v", val)
		}

		response <- NewResult(strmsg('+', "BLOCK_RESPONSE"), nil)
		<-blocking
	})

	t.Run("reuse blocking (spool) pool", func(t *testing.T) {
		blocking := make(chan struct{})
		response := make(chan RedisResult)
		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
				DoFn: func(cmd Completed) RedisResult {
					return NewResult(strmsg('+', "PIPELINED"), nil)
				},
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewResult(strmsg('+', "ACQUIRED"), nil)
				},
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					blocking <- struct{}{}
					return <-response
				},
			},
		})
		m.usePool = true // switch to spool
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wire1 := m.spool.Acquire(context.Background())

		go func() {
			// this should use the second wire
			if val, err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"PING"})).ToString(); err != nil {
				t.Errorf("unexpected error %v", err)
			} else if val != "BLOCK_RESPONSE" {
				t.Errorf("unexpected response %v", val)
			}
			close(blocking)
		}()
		<-blocking

		m.spool.Store(wire1)
		// this should use the first wire
		if val, err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"PING"})).ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "ACQUIRED" {
			t.Fatalf("unexpected response %v", val)
		}

		// this should use auto pipeline
		if val, err := m.Do(context.Background(), cmds.NewCompleted([]string{"PING"}).ToPipe()).ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "PIPELINED" {
			t.Fatalf("unexpected response %v", val)
		}

		response <- NewResult(strmsg('+', "BLOCK_RESPONSE"), nil)
		<-blocking
	})

	t.Run("reuse blocking (dpool) pool DoMulti", func(t *testing.T) {
		blocking := make(chan struct{})
		response := make(chan RedisResult)
		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
				DoMultiFn: func(cmd ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{NewResult(strmsg('+', "PIPELINED"), nil)}}
				},
			},
			{
				DoMultiFn: func(cmd ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{NewResult(strmsg('+', "ACQUIRED"), nil)}}
				},
			},
			{
				DoMultiFn: func(cmd ...Completed) *redisresults {
					blocking <- struct{}{}
					return &redisresults{s: []RedisResult{<-response}}
				},
			},
		})
		m.usePool = true // switch to spool
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wire1 := m.spool.Acquire(context.Background())

		go func() {
			// this should use the second wire
			if val, err := m.DoMulti(context.Background(), cmds.NewBlockingCompleted([]string{"PING"})).s[0].ToString(); err != nil {
				t.Errorf("unexpected error %v", err)
			} else if val != "BLOCK_RESPONSE" {
				t.Errorf("unexpected response %v", val)
			}
			close(blocking)
		}()
		<-blocking

		m.spool.Store(wire1)
		// this should use the first wire
		if val, err := m.DoMulti(context.Background(), cmds.NewBlockingCompleted([]string{"PING"})).s[0].ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "ACQUIRED" {
			t.Fatalf("unexpected response %v", val)
		}

		// this should use auto pipeline
		if val, err := m.DoMulti(context.Background(), cmds.NewCompleted([]string{"PING"}).ToPipe()).s[0].ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "PIPELINED" {
			t.Fatalf("unexpected response %v", val)
		}

		response <- NewResult(strmsg('+', "BLOCK_RESPONSE"), nil)
		<-blocking
	})

	t.Run("reuse blocking (spool) pool DoMulti", func(t *testing.T) {
		blocking := make(chan struct{})
		response := make(chan RedisResult)
		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				DoMultiFn: func(cmd ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{NewResult(strmsg('+', "ACQUIRED"), nil)}}
				},
			},
			{
				DoMultiFn: func(cmd ...Completed) *redisresults {
					blocking <- struct{}{}
					return &redisresults{s: []RedisResult{<-response}}
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wire1 := m.dpool.Acquire(context.Background())

		go func() {
			// this should use the second wire
			if val, err := m.DoMulti(context.Background(), cmds.NewBlockingCompleted([]string{"PING"})).s[0].ToString(); err != nil {
				t.Errorf("unexpected error %v", err)
			} else if val != "BLOCK_RESPONSE" {
				t.Errorf("unexpected response %v", val)
			}
			close(blocking)
		}()
		<-blocking

		m.dpool.Store(wire1)
		// this should use the first wire
		if val, err := m.DoMulti(context.Background(), cmds.NewBlockingCompleted([]string{"PING"})).s[0].ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "ACQUIRED" {
			t.Fatalf("unexpected response %v", val)
		}

		response <- NewResult(strmsg('+', "BLOCK_RESPONSE"), nil)
		<-blocking
	})

	t.Run("unsubscribe blocking pool", func(t *testing.T) {
		cleaned := false
		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				CleanSubscriptionsFn: func() {
					cleaned = true
				},
			},
		})
		defer checkClean(t)
		defer m.Close()

		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wire1 := m.Acquire(context.Background())
		m.Store(wire1)

		if !cleaned {
			t.Fatalf("CleanSubscriptions not called")
		}
	})

	t.Run("send CLIENT TRACKING OFF on store when onInvalidations was set", func(t *testing.T) {
		cleaned := false
		trackingOffCalls := 0

		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				GetPubSubHooksFn: func() PubSubHooks {
					return PubSubHooks{onInvalidations: func([]RedisMessage) {}}
				},
				CleanSubscriptionsFn: func() {
					cleaned = true
				},
				DoFn: func(cmd Completed) RedisResult {
					got := cmd.Commands()
					if len(got) == 3 && got[0] == "CLIENT" && got[1] == "TRACKING" && got[2] == "OFF" {
						trackingOffCalls++
						return NewResult(strmsg('+', "OK"), nil)
					}
					t.Fatalf("unexpected command: %v", got)
					return RedisResult{}
				},
			},
		})
		defer checkClean(t)
		defer m.Close()

		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wire1 := m.Acquire(context.Background())
		m.Store(wire1)

		if !cleaned {
			t.Fatalf("CleanSubscriptions not called")
		}
		if trackingOffCalls != 1 {
			t.Fatalf("unexpected CLIENT TRACKING OFF calls: %d", trackingOffCalls)
		}
	})

	t.Run("skip CLIENT TRACKING OFF on store when no onInvalidations was set", func(t *testing.T) {
		cleaned := false
		doCalled := false

		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				GetPubSubHooksFn: func() PubSubHooks {
					return PubSubHooks{OnMessage: func(PubSubMessage) {}}
				},
				CleanSubscriptionsFn: func() {
					cleaned = true
				},
				DoFn: func(cmd Completed) RedisResult {
					doCalled = true
					return NewResult(strmsg('+', "OK"), nil)
				},
			},
		})
		defer checkClean(t)
		defer m.Close()

		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wire1 := m.Acquire(context.Background())
		m.Store(wire1)

		if !cleaned {
			t.Fatalf("CleanSubscriptions not called")
		}
		if doCalled {
			t.Fatalf("CLIENT TRACKING OFF should not be sent when onInvalidations was not set")
		}
	})
}

//gocyclo:ignore
func TestMuxDelegation(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("wire info", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				InfoFn: func() map[string]RedisMessage {
					return map[string]RedisMessage{"key": strmsg('+', "value")}
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if info := m.Info(); info == nil {
			t.Fatalf("unexpected info %v", info)
		} else if infoKey := info["key"]; infoKey.string() != "value" {
			t.Fatalf("unexpected info %v", info)
		}
	})

	t.Run("wire version", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				VersionFn: func() int {
					return 7
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if version := m.Version(); version != 7 {
			t.Fatalf("unexpected version %v", version)
		}
	})

	t.Run("wire az", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				AZFn: func() string {
					return "az"
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if az := m.AZ(); az != "az" {
			t.Fatalf("unexpected az %v", az)
		}
	})

	t.Run("wire err", func(t *testing.T) {
		e := errors.New("err")
		m, checkClean := setupMux([]*mockWire{
			{
				ErrorFn: func() error {
					return e
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Error(); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("wire do", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewErrorResult(context.DeadlineExceeded)
				},
				ErrorFn: func() error {
					return context.DeadlineExceeded
				},
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					if cmd.Commands()[0] != "READONLY_COMMAND" {
						t.Fatalf("command should be READONLY_COMMAND")
					}
					return NewResult(strmsg('+', "READONLY_COMMAND_RESPONSE"), nil)
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Do(context.Background(), cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})).Error(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error %v", err)
		}
		if val, err := m.Do(context.Background(), cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})).ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "READONLY_COMMAND_RESPONSE" {
			t.Fatalf("unexpected response %v", val)
		}
	})

	t.Run("wire do stream", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				DoStreamFn: func(pool *pool, cmd Completed) RedisResultStream {
					return NewErrorResultStream(errors.New(cmd.Commands()[0]))
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if s := m.DoStream(context.Background(), cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})); s.Error().Error() != "READONLY_COMMAND" {
			t.Fatalf("unexpected error %v", s.Error())
		}
	})

	t.Run("wire do multi", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{NewErrorResult(context.DeadlineExceeded)}}
				},
				ErrorFn: func() error {
					return context.DeadlineExceeded
				},
			},
			{
				DoMultiFn: func(multi ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{NewResult(strmsg('+', "MULTI_COMMANDS_RESPONSE"), nil)}}
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.DoMulti(context.Background(), cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})).s[0].Error(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error %v", err)
		}
		if val, err := m.DoMulti(context.Background(), cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})).s[0].ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "MULTI_COMMANDS_RESPONSE" {
			t.Fatalf("unexpected response %v", val)
		}
	})

	t.Run("wire do multi stream", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				DoMultiStreamFn: func(pool *pool, cmd ...Completed) MultiRedisResultStream {
					return MultiRedisResultStream{e: errors.New(cmd[0].Commands()[0])}
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if s := m.DoMultiStream(context.Background(), cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})); s.Error().Error() != "READONLY_COMMAND" {
			t.Fatalf("unexpected error %v", s.Error())
		}
	})

	t.Run("wire do cache", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
					return NewErrorResult(context.DeadlineExceeded)
				},
				ErrorFn: func() error {
					return context.DeadlineExceeded
				},
			},
			{
				DoCacheFn: func(cmd Cacheable, ttl time.Duration) RedisResult {
					return NewResult(strmsg('+', "READONLY_COMMAND_RESPONSE"), nil)
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.DoCache(context.Background(), Cacheable(cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})), time.Second).Error(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error %v", err)
		}
		if val, err := m.DoCache(context.Background(), Cacheable(cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})), time.Second).ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "READONLY_COMMAND_RESPONSE" {
			t.Fatalf("unexpected response %v", val)
		}
	})

	t.Run("wire do multi cache", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
					return &redisresults{s: []RedisResult{NewErrorResult(context.DeadlineExceeded)}}
				},
				ErrorFn: func() error {
					return context.DeadlineExceeded
				},
			},
			{
				DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
					return &redisresults{s: []RedisResult{NewResult(strmsg('+', "MULTI_COMMANDS_RESPONSE"), nil)}}
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.DoMultiCache(context.Background(), CT(Cacheable(cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})), time.Second)).s[0].Error(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error %v", err)
		}
		if val, err := m.DoMultiCache(context.Background(), CT(Cacheable(cmds.NewReadOnlyCompleted([]string{"READONLY_COMMAND"})), time.Second)).s[0].ToString(); err != nil {
			t.Fatalf("unexpected error %v", err)
		} else if val != "MULTI_COMMANDS_RESPONSE" {
			t.Fatalf("unexpected response %v", val)
		}
	})

	t.Run("wire do multi cache multiple slots", func(t *testing.T) {
		multiplex := 1
		wires := make([]*mockWire, 1<<multiplex)
		for i := range wires {
			idx := uint16(i)
			wires[i] = &mockWire{
				DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
					result := make([]RedisResult, len(multi))
					for j, cmd := range multi {
						if s := cmd.Cmd.Slot() & uint16(len(wires)-1); s != idx {
							result[j] = NewErrorResult(fmt.Errorf("wrong slot %v %v", s, idx))
						} else {
							result[j] = NewResult(strmsg('+', cmd.Cmd.Commands()[1]), nil)
						}
					}
					return &redisresults{s: result}
				},
			}
		}
		m, checkClean := setupMuxWithOption(wires, &ClientOption{PipelineMultiplex: multiplex})
		defer checkClean(t)
		defer m.Close()

		for i := range wires {
			m._pipe(context.Background(), uint16(i))
		}

		builder := cmds.NewBuilder(cmds.NoSlot)

		for count := 1; count <= 3; count++ {
			commands := make([]CacheableTTL, count)
			for c := 0; c < count; c++ {
				commands[c] = CT(builder.Get().Key(strconv.Itoa(c)).Cache(), time.Second)
			}
			for i, resp := range m.DoMultiCache(context.Background(), commands...).s {
				if v, err := resp.ToString(); err != nil || v != strconv.Itoa(i) {
					t.Fatalf("unexpected resp %v %v", v, err)
				}
			}
		}
	})

	t.Run("wire do multi cache multiple slots fail", func(t *testing.T) {
		multiplex := 1
		wires := make([]*mockWire, 1<<multiplex)
		for i := range wires {
			idx := uint16(i)
			wires[i] = &mockWire{
				DoMultiCacheFn: func(multi ...CacheableTTL) *redisresults {
					for _, cmd := range multi {
						if s := cmd.Cmd.Slot() & uint16(len(wires)-1); s != idx {
							return &redisresults{s: []RedisResult{NewErrorResult(fmt.Errorf("wrong slot %v %v", s, idx))}}
						}
					}
					return &redisresults{s: []RedisResult{NewErrorResult(context.DeadlineExceeded)}}
				},
				ErrorFn: func() error {
					return context.DeadlineExceeded
				},
			}
		}
		m, checkClean := setupMuxWithOption(wires, &ClientOption{PipelineMultiplex: multiplex})
		defer checkClean(t)
		defer m.Close()

		for i := range wires {
			m._pipe(context.Background(), uint16(i))
		}

		builder := cmds.NewBuilder(cmds.NoSlot)
		commands := make([]CacheableTTL, 4)
		for c := range commands {
			commands[c] = CT(builder.Get().Key(strconv.Itoa(c)).Cache(), time.Second)
		}
		if err := m.DoMultiCache(context.Background(), commands...).s[0].Error(); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error %v", err)
		}
	})

	t.Run("wire receive", func(t *testing.T) {
		m, checkClean := setupMux([]*mockWire{
			{
				ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
					return context.DeadlineExceeded
				},
				ErrorFn: func() error {
					return context.DeadlineExceeded
				},
			},
			{
				ReceiveFn: func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
					if subscribe.Commands()[0] != "SUBSCRIBE" {
						t.Fatalf("command should be SUBSCRIBE")
					}
					return nil
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Receive(context.Background(), cmds.NewCompleted([]string{"SUBSCRIBE"}), func(message PubSubMessage) {}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected error %v", err)
		}
		if err := m.Receive(context.Background(), cmds.NewCompleted([]string{"SUBSCRIBE"}), func(message PubSubMessage) {}); err != nil {
			t.Fatalf("unexpected error %v", err)
		}
	})

	t.Run("single blocking", func(t *testing.T) {
		blocked := make(chan struct{})
		responses := make(chan RedisResult)

		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					blocked <- struct{}{}
					return <-responses
				},
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					blocked <- struct{}{}
					return <-responses
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wg := sync.WaitGroup{}
		wg.Add(2)
		for range 2 {
			go func() {
				if val, err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"})).ToString(); err != nil {
					t.Errorf("unexpected error %v", err)
				} else if val != "BLOCK_COMMANDS_RESPONSE" {
					t.Errorf("unexpected response %v", val)
				} else {
					wg.Done()
				}
			}()
		}
		for range 2 {
			<-blocked
		}
		for range 2 {
			responses <- NewResult(strmsg('+', "BLOCK_COMMANDS_RESPONSE"), nil)
		}
		wg.Wait()
	})

	t.Run("single blocking no recycle the wire if err", func(t *testing.T) {
		closed := false
		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewErrorResult(context.DeadlineExceeded)
				},
				ErrorFn: func() error {
					return context.DeadlineExceeded
				},
				CloseFn: func() {
					closed = true
				},
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewResult(strmsg('+', "OK"), nil)
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}
		if err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"})).Error(); err != context.DeadlineExceeded {
			t.Errorf("unexpected error %v", err)
		}
		if val, err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"})).ToString(); err != nil || val != "OK" {
			t.Errorf("unexpected response %v %v", err, val)
		}
		if !closed {
			t.Errorf("wire not closed")
		}
	})

	t.Run("single blocking unblock and recycle the wire if canceled", func(t *testing.T) {
		for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
			var blocks, closes int32
			stored := make(chan struct{}, 1)
			m, checkClean := setupMux([]*mockWire{
				{
					DoFn: func(cmd Completed) RedisResult {
						if !reflect.DeepEqual(cmd.Commands(), []string{"CLIENT", "UNBLOCK", "42"}) {
							t.Errorf("unexpected command %v", cmd.Commands())
						}
						return NewResult(RedisMessage{typ: ':', intlen: 1}, nil)
					},
				},
				{
					DoFn: func(cmd Completed) RedisResult {
						if atomic.AddInt32(&blocks, 1) == 1 {
							return NewErrorResult(ctxErr)
						}
						return NewResult(strmsg('+', "OK"), nil)
					},
					InfoFn: func() map[string]RedisMessage {
						return map[string]RedisMessage{"id": {typ: ':', intlen: 42}}
					},
					CloseFn: func() {
						atomic.AddInt32(&closes, 1)
					},
					ResetTimerFn: func() bool {
						stored <- struct{}{}
						return true
					},
				},
			})
			if err := m.Dial(); err != nil {
				t.Fatalf("unexpected dial error %v", err)
			}
			if err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"}).UnblockOnCancel()).Error(); err != ctxErr {
				t.Errorf("unexpected error %v", err)
			}
			<-stored // the wire is returned to the pool after the CLIENT UNBLOCK
			if val, err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"})).ToString(); err != nil || val != "OK" {
				t.Errorf("unexpected response %v %v", err, val)
			}
			<-stored
			if atomic.LoadInt32(&closes) != 0 {
				t.Errorf("wire should not be closed")
			}
			m.Close()
			checkClean(t)
		}
	})

	t.Run("single blocking no unblock without UnblockOnCancel", func(t *testing.T) {
		closed := make(chan struct{}, 1)
		m, checkClean := setupMux([]*mockWire{
			{
				DoFn: func(cmd Completed) RedisResult {
					t.Errorf("unexpected command %v", cmd.Commands())
					return NewErrorResult(errors.New("unexpected"))
				},
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewErrorResult(context.Canceled)
				},
				InfoFn: func() map[string]RedisMessage {
					return map[string]RedisMessage{"id": {typ: ':', intlen: 42}}
				},
				CloseFn: func() {
					closed <- struct{}{}
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}
		if err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"})).Error(); err != context.Canceled {
			t.Errorf("unexpected error %v", err)
		}
		<-closed
	})

	t.Run("single blocking no recycle the wire if unblock failed", func(t *testing.T) {
		for _, reply := range []RedisResult{
			NewResult(RedisMessage{typ: ':', intlen: 0}, nil), // not blocked yet
			NewErrorResult(errors.New("broken")),
			NewResult(strmsg('-', "NOPERM this user has no permissions to run the 'client|unblock' command"), nil),
		} {
			closed := make(chan struct{}, 2)
			m, checkClean := setupMux([]*mockWire{
				{
					DoFn: func(cmd Completed) RedisResult {
						return reply
					},
				},
				{
					DoFn: func(cmd Completed) RedisResult {
						return NewErrorResult(context.Canceled)
					},
					InfoFn: func() map[string]RedisMessage {
						return map[string]RedisMessage{"id": {typ: ':', intlen: 42}}
					},
					CloseFn: func() {
						closed <- struct{}{}
					},
				},
			})
			if err := m.Dial(); err != nil {
				t.Fatalf("unexpected dial error %v", err)
			}
			if err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"}).UnblockOnCancel()).Error(); err != context.Canceled {
				t.Errorf("unexpected error %v", err)
			}
			<-closed
			m.Close()
			checkClean(t)
		}
	})

	t.Run("multiple blocking", func(t *testing.T) {
		blocked := make(chan struct{})
		responses := make(chan RedisResult)

		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				DoMultiFn: func(cmd ...Completed) *redisresults {
					blocked <- struct{}{}
					return &redisresults{s: []RedisResult{<-responses}}
				},
			},
			{
				DoMultiFn: func(cmd ...Completed) *redisresults {
					blocked <- struct{}{}
					return &redisresults{s: []RedisResult{<-responses}}
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wg := sync.WaitGroup{}
		wg.Add(2)
		for range 2 {
			go func() {
				if val, err := m.DoMulti(
					context.Background(),
					cmds.NewReadOnlyCompleted([]string{"READONLY"}),
					cmds.NewBlockingCompleted([]string{"BLOCK"}),
				).s[0].ToString(); err != nil {
					t.Errorf("unexpected error %v", err)
				} else if val != "BLOCK_COMMANDS_RESPONSE" {
					t.Errorf("unexpected response %v", val)
				} else {
					wg.Done()
				}
			}()
		}
		for range 2 {
			<-blocked
		}
		for range 2 {
			responses <- NewResult(strmsg('+', "BLOCK_COMMANDS_RESPONSE"), nil)
		}
		wg.Wait()
	})

	t.Run("multiple long pipeline", func(t *testing.T) {
		blocked := make(chan struct{})
		responses := make(chan RedisResult)

		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				DoMultiFn: func(cmd ...Completed) *redisresults {
					blocked <- struct{}{}
					return &redisresults{s: []RedisResult{<-responses}}
				},
			},
			{
				DoMultiFn: func(cmd ...Completed) *redisresults {
					blocked <- struct{}{}
					return &redisresults{s: []RedisResult{<-responses}}
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}

		wg := sync.WaitGroup{}
		wg.Add(2)
		for range 2 {
			go func() {
				pipeline := make(Commands, DefaultBlockingPipeline)
				for i := range pipeline {
					pipeline[i] = cmds.NewCompleted([]string{"SET"})
				}
				if val, err := m.DoMulti(context.Background(), pipeline...).s[0].ToString(); err != nil {
					t.Errorf("unexpected error %v", err)
				} else if val != "BLOCK_COMMANDS_RESPONSE" {
					t.Errorf("unexpected response %v", val)
				} else {
					wg.Done()
				}
			}()
		}
		for range 2 {
			<-blocked
		}
		for range 2 {
			responses <- NewResult(strmsg('+', "BLOCK_COMMANDS_RESPONSE"), nil)
		}
		wg.Wait()
	})

	t.Run("multi blocking no recycle the wire if err", func(t *testing.T) {
		closed := false
		m, checkClean := setupMux([]*mockWire{
			{
				// leave first wire for pipeline calls
			},
			{
				DoMultiFn: func(cmd ...Completed) *redisresults {
					return &redisresults{s: []RedisResult{NewErrorResult(context.DeadlineExceeded)}}
				},
				ErrorFn: func() error {
					return context.DeadlineExceeded
				},
				CloseFn: func() {
					closed = true
				},
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewResult(strmsg('+', "OK"), nil)
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if err := m.Dial(); err != nil {
			t.Fatalf("unexpected dial error %v", err)
		}
		if err := m.DoMulti(
			context.Background(),
			cmds.NewReadOnlyCompleted([]string{"READONLY"}),
			cmds.NewBlockingCompleted([]string{"BLOCK"}),
		).s[0].Error(); err != context.DeadlineExceeded {
			t.Errorf("unexpected error %v", err)
		}
		if val, err := m.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"})).ToString(); err != nil || val != "OK" {
			t.Errorf("unexpected response %v %v", err, val)
		}
		if !closed {
			t.Errorf("wire not closed")
		}
	})
}

//gocyclo:ignore
func TestMuxRegisterCloseHook(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("trigger hook with unexpected error", func(t *testing.T) {
		var hook atomic.Value
		m, checkClean := setupMux([]*mockWire{
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewResult(strmsg('+', "PONG1"), nil)
				},
				SetOnCloseHookFn: func(fn func(error)) {
					hook.Store(fn)
				},
			},
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewResult(strmsg('+', "PONG2"), nil)
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if resp, _ := m.Do(context.Background(), cmds.NewCompleted([]string{"PING"})).ToString(); resp != "PONG1" {
			t.Fatalf("unexpected response %v", resp)
		}
		hook.Load().(func(error))(errors.New("any")) // invoke the hook, this should cause the first wire be discarded
		if resp, _ := m.Do(context.Background(), cmds.NewCompleted([]string{"PING"})).ToString(); resp != "PONG2" {
			t.Fatalf("unexpected response %v", resp)
		}
	})
	t.Run("not trigger hook with ErrClosing", func(t *testing.T) {
		var hook atomic.Value
		m, checkClean := setupMux([]*mockWire{
			{
				DoFn: func(cmd Completed) RedisResult {
					return NewResult(strmsg('+', "PONG1"), nil)
				},
				SetOnCloseHookFn: func(fn func(error)) {
					hook.Store(fn)
				},
			},
		})
		defer checkClean(t)
		defer m.Close()
		if resp, _ := m.Do(context.Background(), cmds.NewCompleted([]string{"PING"})).ToString(); resp != "PONG1" {
			t.Fatalf("unexpected response %v", resp)
		}
		hook.Load().(func(error))(ErrClosing) // invoke the hook, this should cause the first wire be discarded
		if resp, _ := m.Do(context.Background(), cmds.NewCompleted([]string{"PING"})).ToString(); resp != "PONG1" {
			t.Fatalf("unexpected response %v", resp)
		}
	})
}

func BenchmarkClientSideCaching(b *testing.B) {
	setup := func(b *testing.B) *mux {
		c := makeMux("127.0.0.1:6379", &ClientOption{CacheSizeEachConn: DefaultCacheBytes}, func(_ context.Context, dst string, opt *ClientOption) (conn net.Conn, err error) {
			return net.Dial("tcp", dst)
		})
		if err := c.Dial(); err != nil {
			panic(err)
		}
		b.SetParallelism(100)
		b.ResetTimer()
		return c
	}
	b.Run("Do", func(b *testing.B) {
		m := setup(b)
		cmd := cmds.NewCompleted([]string{"GET", "a"})
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				m.Do(context.Background(), cmd)
			}
		})
	})
	b.Run("DoCache", func(b *testing.B) {
		m := setup(b)
		cmd := Cacheable(cmds.NewCompleted([]string{"GET", "a"}))
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				m.DoCache(context.Background(), cmd, time.Second*5)
			}
		})
	})
	b.Run("DoCacheStaticClientTTL", func(b *testing.B) {
		m := setup(b)
		cmd := Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				m.DoCache(context.Background(), cmd, time.Second*5)
			}
		})
	})
}

// BenchmarkClientSideCachingMiss forces every iteration to be a
// client-side cache miss by reading a unique key, so each call
// exercises the wire round-trip instead of the client-side cache
// hot-path. This is what isolates the wire-shape cost difference
// between the standard CSC [OPT_IN, MULTI, PTTL, cmd, EXEC] packet
// and the Cacheable.ToStaticTTL [OPT_IN, cmd] packet.
func BenchmarkClientSideCachingMiss(b *testing.B) {
	setup := func(b *testing.B) *mux {
		c := makeMux("127.0.0.1:6379", &ClientOption{CacheSizeEachConn: DefaultCacheBytes}, func(_ context.Context, dst string, opt *ClientOption) (conn net.Conn, err error) {
			return net.Dial("tcp", dst)
		})
		if err := c.Dial(); err != nil {
			panic(err)
		}
		b.SetParallelism(100)
		b.ResetTimer()
		return c
	}
	b.Run("DoCache", func(b *testing.B) {
		m := setup(b)
		var counter atomic.Uint64
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				key := strconv.FormatUint(counter.Add(1), 10)
				m.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", key})), time.Minute)
			}
		})
	})
	b.Run("DoCacheStaticClientTTL", func(b *testing.B) {
		m := setup(b)
		var counter atomic.Uint64
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				key := strconv.FormatUint(counter.Add(1), 10)
				m.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", key})).ToStaticTTL(), time.Minute)
			}
		})
	})
	// DoMultiCache batches: each iteration builds a fresh 5-key batch with
	// unique keys (counter) to force every key to miss the client-side cache.
	//
	//   Standard:     all 5 cmds untagged → wrapped stride-5 wire per key.
	//   StaticTTL:    all 5 cmds tagged   → stride-2 direct wire per key.
	//   Mixed:        every other cmd tagged → still wrapped stride-5 (the
	//                 all-or-nothing rule downgrades) with the tag stripped
	//                 on the wire-side Completed.
	const batchSize = 5
	b.Run("DoMultiCacheStandard", func(b *testing.B) {
		m := setup(b)
		var counter atomic.Uint64
		b.RunParallel(func(pb *testing.PB) {
			batch := make([]CacheableTTL, batchSize)
			for pb.Next() {
				for i := range batch {
					key := strconv.FormatUint(counter.Add(1), 10)
					batch[i] = CT(Cacheable(cmds.NewCompleted([]string{"GET", key})), time.Minute)
				}
				m.DoMultiCache(context.Background(), batch...)
			}
		})
	})
	b.Run("DoMultiCacheStaticClientTTL", func(b *testing.B) {
		m := setup(b)
		var counter atomic.Uint64
		b.RunParallel(func(pb *testing.PB) {
			batch := make([]CacheableTTL, batchSize)
			for pb.Next() {
				for i := range batch {
					key := strconv.FormatUint(counter.Add(1), 10)
					batch[i] = CT(Cacheable(cmds.NewCompleted([]string{"GET", key})).ToStaticTTL(), time.Minute)
				}
				m.DoMultiCache(context.Background(), batch...)
			}
		})
	})
	b.Run("DoMultiCacheMixed", func(b *testing.B) {
		m := setup(b)
		var counter atomic.Uint64
		b.RunParallel(func(pb *testing.PB) {
			batch := make([]CacheableTTL, batchSize)
			for pb.Next() {
				for i := range batch {
					key := strconv.FormatUint(counter.Add(1), 10)
					c := Cacheable(cmds.NewCompleted([]string{"GET", key}))
					if i%2 == 0 {
						c = c.ToStaticTTL()
					}
					batch[i] = CT(c, time.Minute)
				}
				m.DoMultiCache(context.Background(), batch...)
			}
		})
	})
}

type mockWire struct {
	DoFn            func(cmd Completed) RedisResult
	DoCacheFn       func(cmd Cacheable, ttl time.Duration) RedisResult
	DoMultiFn       func(multi ...Completed) *redisresults
	DoMultiCacheFn  func(multi ...CacheableTTL) *redisresults
	ReceiveFn       func(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error
	DoStreamFn      func(pool *pool, cmd Completed) RedisResultStream
	DoMultiStreamFn func(pool *pool, cmd ...Completed) MultiRedisResultStream
	InfoFn          func() map[string]RedisMessage
	AZFn            func() string
	VersionFn       func() int
	ErrorFn         func() error
	CloseFn         func()
	StopTimerFn     func() bool
	ResetTimerFn    func() bool

	CleanSubscriptionsFn func()
	SetPubSubHooksFn     func(hooks PubSubHooks) <-chan error
	GetPubSubHooksFn     func() PubSubHooks
	SetOnCloseHookFn     func(fn func(error))
}

func (m *mockWire) Do(ctx context.Context, cmd Completed) RedisResult {
	if m.DoFn != nil {
		return m.DoFn(cmd)
	}
	return RedisResult{}
}

func (m *mockWire) DoCache(ctx context.Context, cmd Cacheable, ttl time.Duration) RedisResult {
	if m.DoCacheFn != nil {
		return m.DoCacheFn(cmd, ttl)
	}
	return RedisResult{}
}

func (m *mockWire) DoMultiCache(ctx context.Context, multi ...CacheableTTL) *redisresults {
	if m.DoMultiCacheFn != nil {
		return m.DoMultiCacheFn(multi...)
	}
	return nil
}

func (m *mockWire) DoMulti(ctx context.Context, multi ...Completed) *redisresults {
	if m.DoMultiFn != nil {
		return m.DoMultiFn(multi...)
	}
	return nil
}

func (m *mockWire) Receive(ctx context.Context, subscribe Completed, fn func(message PubSubMessage)) error {
	if m.ReceiveFn != nil {
		return m.ReceiveFn(ctx, subscribe, fn)
	}
	return nil
}

func (m *mockWire) DoStream(ctx context.Context, pool *pool, cmd Completed) RedisResultStream {
	if m.DoStreamFn != nil {
		return m.DoStreamFn(pool, cmd)
	}
	return RedisResultStream{}
}

func (m *mockWire) DoMultiStream(ctx context.Context, pool *pool, cmd ...Completed) MultiRedisResultStream {
	if m.DoMultiStreamFn != nil {
		return m.DoMultiStreamFn(pool, cmd...)
	}
	return MultiRedisResultStream{}
}

func (m *mockWire) CleanSubscriptions() {
	if m.CleanSubscriptionsFn != nil {
		m.CleanSubscriptionsFn()
	}
}

func (m *mockWire) SetPubSubHooks(hooks PubSubHooks) <-chan error {
	if m.SetPubSubHooksFn != nil {
		return m.SetPubSubHooksFn(hooks)
	}
	return nil
}

func (m *mockWire) GetPubSubHooks() PubSubHooks {
	if m.GetPubSubHooksFn != nil {
		return m.GetPubSubHooksFn()
	}
	return PubSubHooks{}
}

func (m *mockWire) SetOnCloseHook(fn func(error)) {
	if m.SetOnCloseHookFn != nil {
		m.SetOnCloseHookFn(fn)
	}
}

func (m *mockWire) StopTimer() bool {
	if m.StopTimerFn != nil {
		return m.StopTimerFn()
	}
	return true
}

func (m *mockWire) ResetTimer() bool {
	if m.ResetTimerFn != nil {
		return m.ResetTimerFn()
	}
	return true
}

func (m *mockWire) Info() map[string]RedisMessage {
	if m.InfoFn != nil {
		return m.InfoFn()
	}
	return nil
}

func (m *mockWire) Version() int {
	if m.VersionFn != nil {
		return m.VersionFn()
	}
	return 0
}

func (m *mockWire) AZ() string {
	if m.AZFn != nil {
		return m.AZFn()
	}
	return ""
}

func (m *mockWire) Error() error {
	if m == nil {
		return ErrClosing
	}
	if m.ErrorFn != nil {
		return m.ErrorFn()
	}
	return nil
}

func (m *mockWire) Close() {
	if m == nil {
		return
	}
	if m.CloseFn != nil {
		m.CloseFn()
	}
}

type closeSpyConn struct {
	net.Conn
	closed atomic.Bool
}

func (c *closeSpyConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

// TestMuxCloseDuringDialClosesLateWire closes a mux while wireFn is dialing.
// Close walks the slots and closes the wires it finds there; a wire that the
// in-flight dial installs after that walk used to stay open and kept serving
// requests, so the client came back to life after Close.
func TestMuxCloseDuringDialClosesLateWire(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	n1, n2 := net.Pipe()
	mock := &redisMock{t: t, buf: bufio.NewReader(n2), conn: n2}
	conn := &closeSpyConn{Conn: n1}
	dialing := make(chan struct{})
	release := make(chan struct{})
	var late *pipe

	m := newMux("", &ClientOption{}, (*pipe)(nil), deadFn(), func(ctx context.Context) wire {
		close(dialing)
		<-release
		p, err := newPipe(ctx, func(context.Context) (net.Conn, error) { return conn, nil }, &ClientOption{})
		if err != nil {
			return epipeFn(err)
		}
		late = p
		return p
	}, func(context.Context) wire { return epipeFn(ErrClosing) })
	defer m.Close()
	defer func() {
		if late != nil {
			late.Close()
		}
	}()

	go func() {
		mock.Expect("HELLO", "3").Reply(slicemsg('%', []RedisMessage{
			strmsg('+', "proto"), {typ: ':', intlen: 3},
		}))
		mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").ReplyString("OK")
		mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).ReplyError("UNKNOWN COMMAND")
		mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).ReplyError("UNKNOWN COMMAND")
		// Serve the PINGs of the command below and of pipe.Close, then stop
		// once the test closes the connection.
		for {
			exp := mock.Expect("PING")
			if exp.err != nil {
				return
			}
			exp.ReplyString("OK")
		}
	}()

	respCh := make(chan RedisResult, 1)
	go func() {
		respCh <- m.Do(context.Background(), cmds.NewCompleted([]string{"PING"}))
	}()

	<-dialing
	m.Close()
	close(release)

	resp := <-respCh
	if err := resp.Error(); err != ErrClosing {
		t.Fatalf("a command that waited for the in-flight dial returned %v, want %v", err, ErrClosing)
	}
	if !conn.closed.Load() {
		t.Fatalf("the connection dialed while Close was running was not closed")
	}
}
