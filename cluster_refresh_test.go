package rueidis

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestClusterNoOnlineNodeFailsFast(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	operations := map[string]func(*clusterClient) error{
		"Do": func(c *clusterClient) error {
			return c.Do(context.Background(), c.B().Set().Key("a").Value("1").Build()).Error()
		},
		"DoMulti": func(c *clusterClient) error {
			return c.DoMulti(context.Background(), c.B().Set().Key("a").Value("1").Build())[0].Error()
		},
		"DoCache": func(c *clusterClient) error {
			return c.DoCache(context.Background(), c.B().Get().Key("a").Cache(), time.Minute).Error()
		},
		"DoMultiCache": func(c *clusterClient) error {
			return c.DoMultiCache(context.Background(), CT(c.B().Get().Key("a").Cache(), time.Minute))[0].Error()
		},
	}
	for _, health := range []string{"fail", "loading"} {
		t.Run(health, func(t *testing.T) {
			for name, do := range operations {
				t.Run(name, func(t *testing.T) {
					f := &noPrimaryCluster{}
					f.set(
						testShard([][2]int64{{0, 8191}}, testShardNode{endpoint: "127.0.0.10", role: "master", health: "online", port: 7010}),
						testShard([][2]int64{{8192, 16383}}, testShardNode{endpoint: "127.0.0.1", role: "master", health: health, port: 7001}),
					)
					c := f.client(t, ClientOption{ClusterOption: ClusterOption{PreferInitAddressRefresh: true}})
					defer c.Close()
					before := f.refresh.Load()
					done := make(chan error, 1)
					go func() { done <- do(c) }()
					select {
					case err := <-done:
						if err != ErrNoSlot {
							t.Fatalf("expected ErrNoSlot with no online node, got %v", err)
						}
					case <-time.After(time.Second):
						c.Close()
						<-done
						t.Fatal("request without a deadline kept waiting for a shard with no online node")
					}
					if n := f.refresh.Load() - before; n != 1 {
						t.Fatalf("expected one refresh before ErrNoSlot, got %d", n)
					}
					if f.sentTo("127.0.0.1:7001") != 0 || f.sentTo("127.0.0.10:7010") != 0 {
						t.Fatal("sent a command without a route to its shard")
					}
				})
			}
		})
	}
}

func TestClusterNoSlotRefreshShared(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}},
		testShardNode{endpoint: "127.0.0.2", role: "replica", health: "online", port: 7002}))
	c := f.client(t, ClientOption{ClusterOption: ClusterOption{PreferInitAddressRefresh: true}})
	defer c.Close()
	before := f.refresh.Load()
	ctx, cancel := context.WithTimeout(context.Background(), 650*time.Millisecond)
	defer cancel()

	// Mixed APIs must share the same budget, including their first routing miss.
	const requests = 1000
	errs := make(chan error, requests)
	for i := range requests {
		go func(i int) {
			switch i % 4 {
			case 0:
				errs <- c.Do(ctx, c.B().Set().Key("a").Value("1").Build()).Error()
			case 1:
				errs <- c.DoMulti(ctx, c.B().Set().Key("a").Value("1").Build())[0].Error()
			case 2:
				errs <- c.DoCache(ctx, c.B().Get().Key("a").Cache(), time.Minute).Error()
			case 3:
				errs <- c.DoMultiCache(ctx, CT(c.B().Get().Key("a").Cache(), time.Minute))[0].Error()
			}
		}(i)
	}
	for range requests {
		if err := <-errs; err != context.DeadlineExceeded {
			t.Errorf("expected deadline while primary is missing, got %v", err)
		}
	}
	if n := f.refresh.Load() - before; n < 1 || n > 3 {
		t.Fatalf("expected client-wide refresh pacing with 1000 waiters, got %d refreshes in 650ms", n)
	} else {
		t.Logf("1000 requests shared %d refreshes in 650ms", n)
	}
	if n := f.sentTo("127.0.0.2:7002"); n != 0 {
		t.Fatalf("sent %d commands before a primary existed", n)
	}
}

func TestClusterNoSlotRefreshExpeditesLazy(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}},
		testShardNode{endpoint: "127.0.0.2", role: "replica", health: "online", port: 7002}))
	c := f.client(t, ClientOption{ClusterOption: ClusterOption{PreferInitAddressRefresh: true}})
	defer c.Close()
	defer c.sc.Expedite(0)
	c.sc.DelayDo(time.Hour, c._refresh)
	timer := time.AfterFunc(50*time.Millisecond, func() {
		f.set(testShard([][2]int64{{0, 16383}},
			testShardNode{endpoint: "127.0.0.2", role: "master", health: "online", port: 7002}))
	})
	defer timer.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.Do(ctx, c.B().Set().Key("a").Value("1").Build()).Error(); err != nil {
		t.Fatalf("missing-slot recovery did not accelerate the scheduled refresh: %v", err)
	}
	if n := f.sentTo("127.0.0.2:7002"); n != 1 {
		t.Fatalf("expected one command after promotion, got %d", n)
	}
}

func TestClusterNoSlotRefreshReturnsError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}}))
	c := f.client(t, ClientOption{ClusterOption: ClusterOption{PreferInitAddressRefresh: true}})
	defer c.Close()
	want := errors.New("topology unavailable")
	failed := NewErrorResult(want)
	f.shards.Store(&failed)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := c.Do(ctx, c.B().Set().Key("a").Value("1").Build()).Error(); err != want {
		t.Fatalf("expected refresh error %v, got %v", want, err)
	}
}

func TestClusterNoSlotCancelKeepsSharedRefresh(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}}))
	c := f.client(t, ClientOption{ClusterOption: ClusterOption{PreferInitAddressRefresh: true}})
	defer c.Close()
	canceled, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- c.Do(canceled, c.B().Set().Key("a").Value("1").Build()).Error()
	}()
	cancelTimer := time.AfterFunc(50*time.Millisecond, cancel)
	defer cancelTimer.Stop()
	promoteTimer := time.AfterFunc(100*time.Millisecond, func() {
		f.set(testShard([][2]int64{{0, 16383}},
			testShardNode{endpoint: "127.0.0.2", role: "master", health: "online", port: 7002}))
	})
	defer promoteTimer.Stop()
	ctx, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	if err := c.Do(ctx, c.B().Set().Key("a").Value("2").Build()).Error(); err != nil {
		t.Fatalf("canceling another waiter canceled recovery: %v", err)
	}
	if err := <-errCh; err != context.Canceled {
		t.Fatalf("expected canceled request to stop waiting, got %v", err)
	}
	if n := f.sentTo("127.0.0.2:7002"); n != 1 {
		t.Fatalf("expected only the surviving command to be sent, got %d", n)
	}
}

func TestClusterNoSlotDeadlineDuringRefresh(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}}))
	c := f.client(t, ClientOption{ClusterOption: ClusterOption{PreferInitAddressRefresh: true, MinRefreshInterval: -1}})
	defer c.Close()
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	seed := c.conns[c.opt.InitAddress[0]].conn.(*mockConn)
	respond := seed.DoFn
	seed.DoFn = func(cmd Completed) RedisResult {
		close(started)
		<-release
		return respond(cmd)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- c.Do(ctx, c.B().Set().Key("a").Value("1").Build()).Error()
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background refresh did not start")
	}
	select {
	case err := <-errCh:
		if err != context.DeadlineExceeded {
			t.Fatalf("expected deadline while refresh is still blocked, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("request deadline could not interrupt waiting for the shared refresh")
	}
}

func TestClusterNoSlotRefreshCustomInterval(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}}))
	c := f.client(t, ClientOption{DisableRetry: true, ClusterOption: ClusterOption{
		PreferInitAddressRefresh: true, MinRefreshInterval: 400 * time.Millisecond,
	}})
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.sc.mu.Lock()
	previous := c.sc.ts
	c.sc.mu.Unlock()
	probe := make(chan time.Time, 1)
	seed := c.conns[c.opt.InitAddress[0]].conn.(*mockConn)
	respond := seed.DoFn
	seed.DoFn = func(cmd Completed) RedisResult {
		probe <- time.Now()
		return respond(cmd)
	}
	if err := c.Do(ctx, c.B().Set().Key("a").Value("1").Build()).Error(); err != ErrNoSlot {
		t.Fatalf("expected ErrNoSlot after one shared refresh, got %v", err)
	}
	if elapsed := (<-probe).Sub(previous); elapsed < 400*time.Millisecond {
		t.Fatalf("configured 400ms interval was not respected: %v", elapsed)
	}
}

func TestClusterCloseStopsQueuedRefresh(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}}))
	c := f.client(t, ClientOption{})
	c.sc.DelayDo(time.Hour, c._lazyRefresh)
	fl := c.sc.next()
	before := f.refresh.Load()
	c.Close()
	select {
	case <-fl.ch:
		if fl.err != ErrClosing {
			t.Fatalf("expected queued refresh to stop on close, got %v", fl.err)
		}
	case <-time.After(time.Second):
		t.Fatal("queued refresh outlived client shutdown")
	}
	if n := f.refresh.Load() - before; n != 0 {
		t.Fatalf("client ran %d topology probes after close", n)
	}
}

func TestClusterCloseDiscardsInFlightRefresh(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	f := &noPrimaryCluster{}
	f.set(testShard([][2]int64{{0, 16383}}))
	c := f.client(t, ClientOption{
		SendToReplicas: func(cmd Completed) bool { return cmd.IsReadOnly() }, EnableReplicaAZInfo: true,
		ReadNodeSelector: func(uint16, []NodeInfo) int { return 0 },
		ClusterOption:    ClusterOption{PreferInitAddressRefresh: true, MinRefreshInterval: -1},
	})
	defer c.Close()
	started, release, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var closeOnce sync.Once
	create := c.connFn
	c.connFn = func(addr string, opt *ClientOption) conn {
		cc := create(addr, opt).(*mockConn)
		if addr == "127.0.0.2:7002" {
			cc.AZFn = func() string { close(started); <-release; return "zone-a" }
			cc.CloseFn = func() { closeOnce.Do(func() { close(closed) }) }
		}
		return cc
	}
	f.set(testShard([][2]int64{{0, 16383}},
		testShardNode{endpoint: "127.0.0.2", role: "master", health: "online", port: 7002}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- c.Do(ctx, c.B().Set().Key("a").Value("1").Build()).Error() }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("refresh did not enter AZ discovery")
	}
	fl := c.sc.next()
	cancel()
	select {
	case err := <-errCh:
		if err != context.Canceled {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("request did not cancel during refresh")
	}
	c.Close()
	close(release)
	select {
	case <-fl.ch:
		if fl.err != ErrClosing {
			t.Errorf("expected refresh to stop on shutdown, got %v", fl.err)
		}
	case <-time.After(time.Second):
		t.Fatal("refresh did not finish")
	}
	c.mu.RLock()
	_, published := c.conns["127.0.0.2:7002"]
	c.mu.RUnlock()
	if published {
		t.Error("refresh published a new connection after Close")
	}
	select {
	case <-closed:
	default:
		t.Error("refresh left the new AZ-discovery connection open after Close")
	}
}
