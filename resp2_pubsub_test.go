package rueidis

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/rueidis/internal/cmds"
)

type resp2PubSubMock struct {
	t *testing.T

	mu     sync.Mutex
	dials  int
	peers  []*resp2MockPeer
	subs   map[string][]*resp2MockPeer
	closed bool

	subscribed chan string
}

type resp2MockPeer struct {
	mock *redisMock
	conn net.Conn
	wmu  sync.Mutex

	mu         sync.Mutex
	subscribed bool
	channels   map[string]struct{}
}

func newRESP2PubSubMock(t *testing.T) *resp2PubSubMock {
	t.Helper()
	return &resp2PubSubMock{
		t:          t,
		subs:       make(map[string][]*resp2MockPeer),
		subscribed: make(chan string, 16),
	}
}

func (s *resp2PubSubMock) connFn(context.Context) (net.Conn, error) {
	n1, n2 := net.Pipe()
	peer := &resp2MockPeer{
		mock:     &redisMock{t: s.t, buf: bufio.NewReader(n2), conn: n2},
		conn:     n2,
		channels: make(map[string]struct{}),
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		n1.Close()
		n2.Close()
		return nil, errors.New("mock closed")
	}
	s.dials++
	s.peers = append(s.peers, peer)
	s.mu.Unlock()
	go s.serve(peer)
	return n1, nil
}

func (s *resp2PubSubMock) dialsCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dials
}

func (s *resp2PubSubMock) close() {
	s.mu.Lock()
	s.closed = true
	peers := append([]*resp2MockPeer(nil), s.peers...)
	s.mu.Unlock()
	for _, peer := range peers {
		peer.conn.Close()
	}
}

func (s *resp2PubSubMock) killPubSub() {
	s.mu.Lock()
	peers := append([]*resp2MockPeer(nil), s.peers...)
	s.mu.Unlock()
	for _, peer := range peers {
		peer.mu.Lock()
		subscribed := peer.subscribed
		peer.mu.Unlock()
		if subscribed {
			peer.conn.Close()
		}
	}
}

func (s *resp2PubSubMock) serve(peer *resp2MockPeer) {
	defer s.drop(peer)
	for {
		msg, err := peer.mock.ReadMessage()
		if err != nil {
			return
		}
		vals := msg.values()
		if len(vals) == 0 {
			return
		}
		switch strings.ToUpper(vals[0].string()) {
		case "HELLO":
			peer.reply(slicemsg('*', []RedisMessage{
				strmsg('+', "proto"),
				{typ: ':', intlen: 2},
			}))
		case "PING":
			peer.reply(strmsg('+', "PONG"))
		case "SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE":
			kind := strings.ToLower(vals[0].string())
			peer.mu.Lock()
			peer.subscribed = true
			peer.mu.Unlock()
			for _, v := range vals[1:] {
				ch := v.string()
				peer.mu.Lock()
				peer.channels[ch] = struct{}{}
				peer.mu.Unlock()
				s.mu.Lock()
				s.subs[ch] = append(s.subs[ch], peer)
				count := int64(len(s.subs[ch]))
				s.mu.Unlock()
				peer.reply(slicemsg('*', []RedisMessage{
					strmsg('+', kind),
					strmsg('+', ch),
					{typ: ':', intlen: count},
				}))
				select {
				case s.subscribed <- ch:
				default:
				}
			}
		case "UNSUBSCRIBE", "PUNSUBSCRIBE", "SUNSUBSCRIBE":
			kind := strings.ToLower(vals[0].string())
			channels := vals[1:]
			if len(channels) == 0 {
				peer.mu.Lock()
				for ch := range peer.channels {
					channels = append(channels, strmsg('+', ch))
				}
				peer.mu.Unlock()
			}
			for _, v := range channels {
				ch := v.string()
				s.removeSub(peer, ch)
				peer.reply(slicemsg('*', []RedisMessage{
					strmsg('+', kind),
					strmsg('+', ch),
					{typ: ':', intlen: 0},
				}))
			}
		case "PUBLISH":
			if len(vals) < 3 {
				peer.reply(strmsg('-', "ERR wrong number of arguments"))
				continue
			}
			n := s.publish(vals[1].string(), vals[2].string())
			peer.reply(RedisMessage{typ: ':', intlen: n})
		case "GET":
			peer.reply(strmsg('$', "ok"))
		default:
			peer.reply(strmsg('+', "OK"))
		}
	}
}

func (s *resp2PubSubMock) publish(channel, message string) int64 {
	s.mu.Lock()
	peers := append([]*resp2MockPeer(nil), s.subs[channel]...)
	s.mu.Unlock()
	var n int64
	for _, peer := range peers {
		peer.mu.Lock()
		_, ok := peer.channels[channel]
		peer.mu.Unlock()
		if !ok {
			continue
		}
		peer.reply(slicemsg('*', []RedisMessage{
			strmsg('+', "message"),
			strmsg('+', channel),
			strmsg('+', message),
		}))
		n++
	}
	return n
}

func (s *resp2PubSubMock) removeSub(peer *resp2MockPeer, channel string) {
	peer.mu.Lock()
	delete(peer.channels, channel)
	peer.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.subs[channel]
	next := cur[:0]
	for _, p := range cur {
		if p != peer {
			next = append(next, p)
		}
	}
	if len(next) == 0 {
		delete(s.subs, channel)
	} else {
		s.subs[channel] = next
	}
}

func (s *resp2PubSubMock) drop(peer *resp2MockPeer) {
	peer.mu.Lock()
	channels := make([]string, 0, len(peer.channels))
	for ch := range peer.channels {
		channels = append(channels, ch)
	}
	peer.channels = make(map[string]struct{})
	peer.mu.Unlock()
	for _, ch := range channels {
		s.removeSub(peer, ch)
	}
}

func (p *resp2MockPeer) reply(msgs ...RedisMessage) {
	p.wmu.Lock()
	defer p.wmu.Unlock()
	for _, msg := range msgs {
		if err := write(p.conn, msg); err != nil {
			return
		}
	}
}

func waitRESP2Subscribed(t *testing.T, ch <-chan string, want string) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case got := <-ch:
			if got == want {
				return
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for SUBSCRIBE %s", want)
		}
	}
}

func newRESP2TestPipe(t *testing.T, srv *resp2PubSubMock) *pipe {
	t.Helper()
	p, err := newPipe(context.Background(), srv.connFn, &ClientOption{
		AlwaysRESP2:   true,
		DisableCache:  true,
		ClientSetInfo: []string{},
	})
	if err != nil {
		t.Fatalf("newPipe: %v", err)
	}
	return p
}

func newRESP2TestClient(t *testing.T, srv *resp2PubSubMock, disableRetry bool) Client {
	t.Helper()
	client, err := NewClient(ClientOption{
		InitAddress:       []string{"resp2-mock"},
		ForceSingleClient: true,
		AlwaysRESP2:       true,
		DisableCache:      true,
		DisableRetry:      disableRetry,
		PipelineMultiplex: -1,
		ClientSetInfo:     []string{},
		DialCtxFn: func(ctx context.Context, _ string, _ *net.Dialer, _ *tls.Config) (net.Conn, error) {
			return srv.connFn(ctx)
		},
		RetryDelay: func(int, Completed, error) time.Duration { return 0 },
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client
}

func TestRESP2PubSubPipeReconnectsAfterPubSubConnLoss(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	srv := newRESP2PubSubMock(t)
	defer srv.close()
	p := newRESP2TestPipe(t, srv)
	defer p.Close()

	builder := cmds.NewBuilder(cmds.NoSlot)
	subscribe := builder.Subscribe().Channel("news").Build()

	got := make(chan PubSubMessage, 1)
	recvErr := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		recvErr <- p.Receive(ctx, subscribe, func(msg PubSubMessage) {
			got <- msg
		})
	}()
	waitRESP2Subscribed(t, srv.subscribed, "news")

	if n := srv.publish("news", "before"); n != 1 {
		t.Fatalf("publish before kill delivered to %d subscribers", n)
	}
	select {
	case msg := <-got:
		if msg.Channel != "news" || msg.Message != "before" {
			t.Fatalf("unexpected message %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the first message")
	}

	if err := p.Do(context.Background(), builder.Get().Key("k").Build()).Error(); err != nil {
		t.Fatalf("main connection GET failed: %v", err)
	}

	srv.killPubSub()
	select {
	case err := <-recvErr:
		if err == nil {
			t.Fatal("Receive returned nil after the pub/sub connection was closed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Receive did not return after the pub/sub connection was closed")
	}

	if p.Error() != nil {
		t.Fatalf("main pipe should stay healthy, got %v", p.Error())
	}
	if err := p.Do(context.Background(), builder.Get().Key("k").Build()).Error(); err != nil {
		t.Fatalf("main connection GET after pub/sub kill failed: %v", err)
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go func() {
		recvErr <- p.Receive(ctx2, subscribe, func(msg PubSubMessage) {
			got <- msg
		})
	}()
	waitRESP2Subscribed(t, srv.subscribed, "news")
	if srv.dialsCount() < 3 {
		t.Fatalf("expected a fresh pub/sub connection, dials=%d", srv.dialsCount())
	}

	if n := srv.publish("news", "after"); n != 1 {
		t.Fatalf("publish after reconnect delivered to %d subscribers", n)
	}
	select {
	case msg := <-got:
		if msg.Channel != "news" || msg.Message != "after" {
			t.Fatalf("unexpected message %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a message after reconnect")
	}
	cancel2()
	select {
	case err := <-recvErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected Receive error %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Receive did not return after cancel")
	}
}

func TestRESP2PubSubClientRetriesAndResubscribes(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	srv := newRESP2PubSubMock(t)
	defer srv.close()
	client := newRESP2TestClient(t, srv, false)
	defer client.Close()

	got := make(chan PubSubMessage, 2)
	confirms := make(chan PubSubSubscription, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx = WithOnSubscriptionHook(ctx, func(s PubSubSubscription) {
		confirms <- s
	})

	recvErr := make(chan error, 1)
	go func() {
		recvErr <- client.Receive(ctx, client.B().Subscribe().Channel("news").Build(), func(msg PubSubMessage) {
			got <- msg
		})
	}()
	waitRESP2Subscribed(t, srv.subscribed, "news")
	select {
	case s := <-confirms:
		if s.Kind != "subscribe" || s.Channel != "news" {
			t.Fatalf("unexpected subscription %+v", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the first OnSubscription hook")
	}

	if n, err := client.Do(ctx, client.B().Publish().Channel("news").Message("before").Build()).AsInt64(); err != nil || n != 1 {
		t.Fatalf("publish before kill: n=%d err=%v", n, err)
	}
	select {
	case msg := <-got:
		if msg.Message != "before" {
			t.Fatalf("unexpected message %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the first message")
	}

	srv.killPubSub()
	waitRESP2Subscribed(t, srv.subscribed, "news")
	select {
	case s := <-confirms:
		if s.Kind != "subscribe" || s.Channel != "news" {
			t.Fatalf("unexpected resubscribe %+v", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnSubscription after resubscribe")
	}
	select {
	case err := <-recvErr:
		t.Fatalf("Receive returned during automatic retry: %v", err)
	default:
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		n, err := client.Do(context.Background(), client.B().Publish().Channel("news").Message("after").Build()).AsInt64()
		if err != nil {
			t.Fatalf("publish after reconnect: %v", err)
		}
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("subscriber did not resubscribe, last PUBLISH reached %d", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case msg := <-got:
		if msg.Message != "after" {
			t.Fatalf("unexpected message %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a message after automatic resubscribe")
	}

	cancel()
	select {
	case err := <-recvErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected Receive error %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Receive did not return after cancel")
	}
}

func TestRESP2PubSubClientDisableRetryRecoversOnNextReceive(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	srv := newRESP2PubSubMock(t)
	defer srv.close()
	client := newRESP2TestClient(t, srv, true)
	defer client.Close()

	got := make(chan PubSubMessage, 1)
	recvErr := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		recvErr <- client.Receive(ctx, client.B().Subscribe().Channel("news").Build(), func(msg PubSubMessage) {
			got <- msg
		})
	}()
	waitRESP2Subscribed(t, srv.subscribed, "news")

	srv.killPubSub()
	select {
	case err := <-recvErr:
		if err == nil {
			t.Fatal("Receive with DisableRetry returned nil after pub/sub connection loss")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Receive with DisableRetry did not return after pub/sub connection loss")
	}

	if err := client.Do(context.Background(), client.B().Get().Key("k").Build()).Error(); err != nil {
		t.Fatalf("main connection GET after pub/sub kill failed: %v", err)
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go func() {
		recvErr <- client.Receive(ctx2, client.B().Subscribe().Channel("news").Build(), func(msg PubSubMessage) {
			got <- msg
		})
	}()
	waitRESP2Subscribed(t, srv.subscribed, "news")

	if n, err := client.Do(context.Background(), client.B().Publish().Channel("news").Message("after").Build()).AsInt64(); err != nil || n != 1 {
		t.Fatalf("publish after recovery: n=%d err=%v", n, err)
	}
	select {
	case msg := <-got:
		if msg.Message != "after" {
			t.Fatalf("unexpected message %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a message after DisableRetry recovery")
	}
	cancel2()
	select {
	case err := <-recvErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected Receive error %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Receive did not return after cancel")
	}
}

func TestRESP2PubSubConcurrentReceiveAfterPubSubConnLoss(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	srv := newRESP2PubSubMock(t)
	defer srv.close()
	p := newRESP2TestPipe(t, srv)
	defer p.Close()

	builder := cmds.NewBuilder(cmds.NoSlot)
	subscribe := builder.Subscribe().Channel("news").Build()

	ctx, cancel := context.WithCancel(context.Background())
	recvErr := make(chan error, 1)
	go func() {
		recvErr <- p.Receive(ctx, subscribe, func(PubSubMessage) {})
	}()
	waitRESP2Subscribed(t, srv.subscribed, "news")
	srv.killPubSub()
	select {
	case <-recvErr:
	case <-time.After(2 * time.Second):
		t.Fatal("Receive did not return after the pub/sub connection was closed")
	}
	cancel()

	var wg sync.WaitGroup
	var started atomic.Int32
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = p.Receive(ctx2, subscribe, func(PubSubMessage) {
				started.Add(1)
			})
		}()
	}
	waitRESP2Subscribed(t, srv.subscribed, "news")
	deadline := time.Now().Add(2 * time.Second)
	for started.Load() == 0 {
		srv.publish("news", "concurrent")
		if time.Now().After(deadline) {
			t.Fatal("concurrent Receive callers did not resubscribe")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel2()
	wg.Wait()
}

func TestRESP2PubSubCloseDoesNotOpenNewPubSubConn(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	srv := newRESP2PubSubMock(t)
	defer srv.close()
	p := newRESP2TestPipe(t, srv)

	builder := cmds.NewBuilder(cmds.NoSlot)
	ctx, cancel := context.WithCancel(context.Background())
	recvErr := make(chan error, 1)
	go func() {
		recvErr <- p.Receive(ctx, builder.Subscribe().Channel("news").Build(), func(PubSubMessage) {})
	}()
	waitRESP2Subscribed(t, srv.subscribed, "news")
	dials := srv.dialsCount()
	p.Close()
	cancel()
	select {
	case <-recvErr:
	case <-time.After(2 * time.Second):
		t.Fatal("Receive did not return after Close")
	}

	ctxClosed, cancelClosed := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelClosed()
	if err := p.Receive(ctxClosed, builder.Subscribe().Channel("news").Build(), func(PubSubMessage) {}); err == nil {
		t.Fatal("Receive after Close returned nil")
	}
	if got := srv.dialsCount(); got != dials {
		t.Fatalf("Close opened a new connection: dials before=%d after=%d", dials, got)
	}

	p2 := newRESP2TestPipe(t, srv)
	dials = srv.dialsCount()
	p2.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	if err := p2.Receive(ctx2, builder.Subscribe().Channel("news").Build(), func(PubSubMessage) {}); err == nil {
		t.Fatal("Receive after Close without a pub/sub pipe returned nil")
	}
	if got := srv.dialsCount(); got != dials {
		t.Fatalf("Receive after Close dialed a pub/sub connection: dials before=%d after=%d", dials, got)
	}
}

func TestRESP2R2PPipeReusesHealthyAndFailedCreate(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	srv := newRESP2PubSubMock(t)
	defer srv.close()
	p := newRESP2TestPipe(t, srv)
	defer p.Close()

	first := p.r2p.pipe(context.Background())
	second := p.r2p.pipe(context.Background())
	if first != second {
		t.Fatal("healthy RESP2 pub/sub pipe was not reused")
	}
	if first.Error() != nil {
		t.Fatalf("unexpected pub/sub pipe error %v", first.Error())
	}

	e := errors.New("dial failed")
	r := &r2p{f: func(context.Context) (*pipe, error) { return nil, e }}
	if err := r.pipe(context.Background()).Error(); err != e {
		t.Fatalf("unexpected create error %v", err)
	}
	if r.p != nil {
		t.Fatal("failed RESP2 pub/sub pipe creation was stored")
	}
}

func TestRESP2PubSubDoSubscribeReconnects(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	srv := newRESP2PubSubMock(t)
	defer srv.close()
	p := newRESP2TestPipe(t, srv)
	defer p.Close()

	builder := cmds.NewBuilder(cmds.NoSlot)
	if err := p.Do(context.Background(), builder.Subscribe().Channel("news").Build()).Error(); err != nil {
		t.Fatalf("SUBSCRIBE failed: %v", err)
	}
	waitRESP2Subscribed(t, srv.subscribed, "news")
	dead := p.r2p.p
	srv.killPubSub()
	deadline := time.Now().Add(2 * time.Second)
	for dead.Error() == nil {
		if time.Now().After(deadline) {
			t.Fatal("pub/sub pipe did not observe the closed connection")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := p.Do(context.Background(), builder.Subscribe().Channel("news").Build()).Error(); err != nil {
		t.Fatalf("SUBSCRIBE after pub/sub kill failed: %v", err)
	}
	waitRESP2Subscribed(t, srv.subscribed, "news")
	if p.r2p.p == dead {
		t.Fatal("SUBSCRIBE reused the dead RESP2 pub/sub pipe")
	}
}
