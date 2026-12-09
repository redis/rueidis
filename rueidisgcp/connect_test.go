package rueidisgcp

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/rueidis"
)

const (
	iamExhausted    = "-ERR (ERR_IAM_EXHAUSTED) Memorystore IAM authentication backend quota exceeded.\r\n"
	iamOther        = "-ERR (ERR_IAM_OTHER) Memorystore IAM authentication backend error.\r\n"
	clusterDisabled = "-ERR This instance has cluster support disabled\r\n"
)

// scriptedValkey is a RESP server on loopback. reply answers one command on connection conn
// (numbered from 1); drop closes the connection after that reply.
type scriptedValkey struct {
	ln    net.Listener
	conns atomic.Int64
	reply func(conn int64, args []string) (resp string, drop bool)
}

func newScriptedValkey(t *testing.T, reply func(conn int64, args []string) (string, bool)) *scriptedValkey {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &scriptedValkey{ln: ln, reply: reply}
	var wg sync.WaitGroup
	t.Cleanup(func() { _ = ln.Close(); wg.Wait() })
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			id := f.conns.Add(1)
			wg.Add(1)
			go func() {
				defer wg.Done()
				f.serve(c, id)
			}()
		}
	}()
	return f
}

func (f *scriptedValkey) addr() string { return f.ln.Addr().String() }

func (f *scriptedValkey) serve(c net.Conn, id int64) {
	defer func() { _ = c.Close() }()
	r := bufio.NewReader(c)
	for {
		args, err := readCommand(r)
		if err != nil || len(args) == 0 {
			return
		}
		resp, drop := f.reply(id, args)
		if _, err := io.WriteString(c, resp); err != nil || drop {
			return
		}
	}
}

// standaloneReply answers like a cluster-disabled Valkey node.
func standaloneReply(_ int64, args []string) (string, bool) {
	switch strings.ToUpper(args[0]) {
	case "HELLO":
		return helloReply, false
	case "CLUSTER":
		return clusterDisabled, false
	case "PING":
		return "+PONG\r\n", false
	case "GET":
		return "$2\r\nok\r\n", false
	}
	return "+OK\r\n", false
}

// When Memorystore rejects the handshake with an IAM backend error (ERR_IAM_EXHAUSTED or
// ERR_IAM_OTHER), NewClient retries with exponential backoff, since rueidis doesn't
// retry that reply. Here the third connection succeeds.
func TestNewClient_RetriesIAMBackendErrors(t *testing.T) {
	srv := newScriptedValkey(t, func(conn int64, args []string) (string, bool) {
		if strings.EqualFold(args[0], "HELLO") && conn <= 2 {
			return iamExhausted, false
		}
		return standaloneReply(conn, args)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := NewClient(ctx, initOption(srv.addr()), WithIAMOptions(staticIAM()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()
	if n := srv.conns.Load(); n < 3 {
		t.Fatalf("connections = %d, want at least 3 (two throttled handshakes, then success)", n)
	}
	if err := client.Do(ctx, client.B().Ping().Build()).Error(); err != nil {
		t.Fatal(err)
	}
}

// The retries of IAM backend errors stop when NewClient's ctx ends; the error keeps the IAM
// reply and wraps the ctx error.
func TestNewClient_IAMRetriesStopAtDeadline(t *testing.T) {
	srv := newScriptedValkey(t, func(conn int64, args []string) (string, bool) {
		if strings.EqualFold(args[0], "HELLO") {
			return iamExhausted, false
		}
		return standaloneReply(conn, args)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := NewClient(ctx, initOption(srv.addr()), WithIAMOptions(staticIAM()))
	if err == nil || !strings.Contains(err.Error(), "ERR_IAM_EXHAUSTED") || !strings.Contains(err.Error(), "gave up after") ||
		!errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the IAM error after giving up at the deadline", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("took %v, want about the 700ms deadline", elapsed)
	}
	if n := srv.conns.Load(); n < 2 {
		t.Fatalf("connections = %d, want at least 2 (retried)", n)
	}
}

// The retries of IAM backend errors also cover the reader endpoint fallback: the reader
// endpoint of an instance without replicas refuses every connection, and the primary
// endpoint rejects one handshake with ERR_IAM_EXHAUSTED, either the first one, made together
// with the reader endpoint's, or the one of the fallback client. NewClient retries, and
// returns the client that uses the primary endpoint until replicas are added.
func TestNewClient_IAMRetriesWithReaderEndpointFallback(t *testing.T) {
	for _, c := range []struct {
		name      string
		throttled int64 // the primary endpoint connection whose handshake gets ERR_IAM_EXHAUSTED
	}{
		{"first handshake", 1},
		{"fallback handshake", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			primary := newScriptedValkey(t, func(conn int64, args []string) (string, bool) {
				if strings.EqualFold(args[0], "HELLO") && conn == c.throttled {
					return iamExhausted, false
				}
				return standaloneReply(conn, args)
			})
			reader := newScriptedValkey(t, func(int64, []string) (string, bool) {
				return "-ERR no replicas found\r\n", false
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			option := rueidis.ClientOption{
				InitAddress: []string{primary.addr()},
				Standalone:  rueidis.StandaloneOption{ReplicaAddress: []string{reader.addr()}},
			}
			client, err := NewClient(ctx, option, WithIAMOptions(staticIAM()))
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			defer client.Close()
			if _, ok := client.(*primaryUntilReplicas); !ok {
				t.Fatalf("client is a %T, want a *primaryUntilReplicas", client)
			}
			if n := primary.conns.Load(); n <= c.throttled {
				t.Fatalf("primary endpoint connections = %d, want more than %d (retried)", n, c.throttled)
			}
			if err := client.Do(ctx, client.B().Get().Key("k").Build()).Error(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Handshake errors other than the IAM backend errors, such as WRONGPASS, are returned at
// once, without a retry.
func TestNewClient_OtherHandshakeErrorsNotRetried(t *testing.T) {
	srv := newScriptedValkey(t, func(conn int64, args []string) (string, bool) {
		if strings.EqualFold(args[0], "HELLO") {
			return "-WRONGPASS invalid username-password pair or user is disabled\r\n", false
		}
		return standaloneReply(conn, args)
	})
	_, err := NewClient(context.Background(), initOption(srv.addr()), WithIAMOptions(staticIAM()))
	if err == nil || !strings.Contains(err.Error(), "WRONGPASS") {
		t.Fatalf("got %v, want WRONGPASS", err)
	}
	if n := srv.conns.Load(); n != 1 {
		t.Fatalf("connections = %d, want 1", n)
	}
}

// Memorystore answers ERR_IAM_OTHER for a transient IAM backend error and for a username that
// isn't valid, and Google recommends retrying it once the username is valid. With the
// username "default", which Memorystore always accepts, NewClient retries it until ctx ends,
// like ERR_IAM_EXHAUSTED. With another username, such as an email, it gives up after
// maxIAMOtherAttempts handshakes, and the error says what to check.
func TestNewClient_IAMOtherRetries(t *testing.T) {
	srv := newScriptedValkey(t, func(conn int64, args []string) (string, bool) {
		if strings.EqualFold(args[0], "HELLO") {
			return iamOther, false
		}
		return standaloneReply(conn, args)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	_, err := NewClient(ctx, initOption(srv.addr()), WithIAMOptions(staticIAM()))
	if err == nil || !strings.Contains(err.Error(), "ERR_IAM_OTHER") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("default username: got %v, want ERR_IAM_OTHER retried until the deadline", err)
	}

	before := srv.conns.Load()
	email := staticIAM()
	email.Username = "someone@example.com"
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	_, err = NewClient(ctx, initOption(srv.addr()), WithIAMOptions(email))
	if err == nil || !strings.Contains(err.Error(), "ERR_IAM_OTHER") || !strings.Contains(err.Error(), "username isn't valid") ||
		errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("email username: got %v, want ERR_IAM_OTHER with the username hint before the deadline", err)
	}
	if n := srv.conns.Load() - before; n != maxIAMOtherAttempts {
		t.Fatalf("email username: %d connections, want %d", n, maxIAMOtherAttempts)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("email username: took %v, want well under the 10s deadline", elapsed)
	}
}

// Credentials set on the ClientOption, such as the ones ResolveClientOption returns, follow
// the same rule: NewClient looks at the username the handshakes send. "default", or none, is
// always accepted, so ERR_IAM_OTHER is retried until ctx ends; another username may be
// invalid, so NewClient stops after maxIAMOtherAttempts handshakes.
func TestNewClient_IAMOtherRetries_CallerCredentials(t *testing.T) {
	srv := newScriptedValkey(t, func(conn int64, args []string) (string, bool) {
		if strings.EqualFold(args[0], "HELLO") {
			return iamOther, false
		}
		return standaloneReply(conn, args)
	})
	resolved := func(username string) rueidis.ClientOption {
		iam := staticIAM()
		iam.Username = username
		opt, err := ResolveClientOption(context.Background(), initOption(srv.addr()), WithIAMOptions(iam))
		if err != nil {
			t.Fatal(err)
		}
		return opt
	}
	password := initOption(srv.addr())
	password.Username, password.Password = "someone@example.com", "token"
	for _, c := range []struct {
		name   string
		opt    rueidis.ClientOption
		capped bool
	}{
		{"ResolveClientOption, default username", resolved(""), false},
		{"ResolveClientOption, email", resolved("someone@example.com"), true},
		{"Password, email", password, true},
	} {
		timeout := 700 * time.Millisecond // retried until it ends
		if c.capped {
			// Longer than the backoff before the third handshake, at most 250ms + 500ms.
			timeout = 10 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		before := srv.conns.Load()
		_, err := NewClient(ctx, c.opt) // no IAM option: the credentials on the ClientOption are used as they are
		cancel()
		n := srv.conns.Load() - before
		switch {
		case c.capped && (err == nil || !strings.Contains(err.Error(), "username isn't valid") || n != maxIAMOtherAttempts):
			t.Errorf("%s: %d handshakes, %v; want %d, then the username hint", c.name, n, err, maxIAMOtherAttempts)
		case !c.capped && !errors.Is(err, context.DeadlineExceeded):
			t.Errorf("%s: %d handshakes, %v; want retries until the deadline", c.name, n, err)
		}
	}
}

// rueidis sends CLIENT TRACKING on every new connection unless ClientOption.DisableCache
// is set. When an ACL rule refuses it, the error says to allow it, keeps Memorystore's
// NOPERM reply, which names the rule's user, and still wraps rueidis.ErrNoCache. Another
// refused CLIENT command gets no such hint.
func TestNewClient_ClientTrackingHint(t *testing.T) {
	srv := newScriptedValkey(t, func(conn int64, args []string) (string, bool) {
		if len(args) > 1 && strings.EqualFold(args[0], "CLIENT") && (strings.EqualFold(args[1], "TRACKING") || strings.EqualFold(args[1], "NO-TOUCH")) {
			return "-NOPERM User app@p.iam.gserviceaccount.com has no permissions to run the 'client|" + strings.ToLower(args[1]) + "' command\r\n", false
		}
		return standaloneReply(conn, args)
	})
	const hint = "rueidisgcp: the ACL rule must allow CLIENT TRACKING (+client|tracking), or set ClientOption.DisableCache: NOPERM User app@p.iam.gserviceaccount.com"
	_, err := NewClient(context.Background(), initOption(srv.addr()), WithIAMOptions(staticIAM()))
	if err == nil || !strings.Contains(err.Error(), hint) || !errors.Is(err, rueidis.ErrNoCache) {
		t.Fatalf("got %v, want the hint, then Memorystore's reply, wrapping ErrNoCache", err)
	}
	noTouch := initOption(srv.addr())
	noTouch.DisableCache, noTouch.ClientNoTouch = true, true
	_, err = NewClient(context.Background(), noTouch, WithIAMOptions(staticIAM()))
	if err == nil || strings.Contains(err.Error(), "CLIENT TRACKING") {
		t.Fatalf("got %v, want the CLIENT NO-TOUCH error without the CLIENT TRACKING hint", err)
	}
}

func TestDialGate(t *testing.T) {
	g := &dialGate{backoff: func(n int) time.Duration { return time.Duration(n+1) * time.Second }}
	reject := func() { _, r := g.delay(); g.handshake(handshakeIAMError, r) } // one dial, then its rejection
	reject()
	if d, _ := g.delay(); d != 0 {
		t.Fatalf("delay before the first successful handshake = %v, want 0", d)
	}
	g.handshake(handshakeOK, 0)
	reject()
	reject()
	if d, _ := g.delay(); d != 2*time.Second {
		t.Fatalf("delay after 2 rounds of IAM errors = %v, want backoff(1) = 2s", d)
	}
	_, r := g.delay()
	g.handshake(handshakeOther, r) // WRONGPASS and the like don't change the count
	if d, _ := g.delay(); d != 2*time.Second {
		t.Fatalf("delay after another error = %v, want unchanged", d)
	}
	g.handshake(handshakeOK, r)
	if d, _ := g.delay(); d != 0 {
		t.Fatalf("delay after a successful handshake = %v, want 0", d)
	}
	// The real schedule stays within the IAM cap.
	g = &dialGate{}
	g.handshake(handshakeOK, 0)
	for range 30 {
		reject()
	}
	if d, _ := g.delay(); d <= 0 || d > iamBackoffCap {
		t.Fatalf("delay = %v, want (0, %v]", d, iamBackoffCap)
	}
}

// Connections dialed together are rejected together, as when a deploy opens many at once:
// their IAM errors count as one round, so a burst moves the backoff one step, not one step
// per connection. A dial that passes the gate after the round was counted starts the next
// round.
func TestDialGate_BurstCountsOnce(t *testing.T) {
	g := &dialGate{backoff: func(n int) time.Duration { return time.Duration(n+1) * time.Second }}
	g.handshake(handshakeOK, 0)
	rounds := make([]uint64, 10)
	for i := range rounds { // ten dials pass the gate before any of them is rejected
		_, rounds[i] = g.delay()
	}
	for _, r := range rounds {
		g.handshake(handshakeIAMError, r)
	}
	if d, _ := g.delay(); d != time.Second {
		t.Fatalf("delay after a burst of 10 rejections = %v, want backoff(0) = 1s (one round)", d)
	}
	_, r := g.delay() // a re-dial after the burst
	g.handshake(handshakeIAMError, r)
	if d, _ := g.delay(); d != 2*time.Second {
		t.Fatalf("delay after the next round = %v, want backoff(1) = 2s", d)
	}
}

// gatedDialer hands each connection the round its dial joined, so the rejections that
// connections dialed together read from Memorystore count once.
func TestGatedDialer_ConcurrentRejectionsCountOnce(t *testing.T) {
	g := &dialGate{}
	g.handshake(handshakeOK, 0)
	dial := gatedDialer(func(context.Context, string, *net.Dialer, *tls.Config) (net.Conn, error) {
		return &chunkConn{chunks: []string{iamExhausted}}, nil
	}, g, false)
	var conns []net.Conn
	for range 5 {
		c, err := dial(context.Background(), "10.0.0.1:6379", &net.Dialer{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	buf := make([]byte, 128)
	for _, c := range conns {
		if _, err := c.Read(buf); err != nil {
			t.Fatal(err)
		}
	}
	g.mu.Lock()
	failures := g.failures
	g.mu.Unlock()
	if failures != 1 {
		t.Fatalf("failures = %d after 5 connections dialed together were rejected, want 1", failures)
	}
}

func TestGatedConnPeek(t *testing.T) {
	cases := []struct {
		chunks []string
		want   int // failures after the reply; -1: success (armed, 0 failures)
	}{
		{[]string{helloReply}, -1},
		{[]string{"-ERR (ERR_IAM_", "EXHAUSTED) quota exceeded.\r\n"}, 1},
		{[]string{"-ERR (ERR_IAM_OTHER) backend error.\r\n+ignored\r\n"}, 1},
		{[]string{"-WRONGPASS invalid\r\n"}, 0},
		// A first line longer than maxReplyPeek is judged by its first maxReplyPeek bytes.
		{[]string{"-ERR (ERR_IAM_OTHER) " + strings.Repeat("x", 40), strings.Repeat("x", 60), strings.Repeat("x", 60), strings.Repeat("x", 60), strings.Repeat("x", 60)}, 1},
		// An empty first line tells nothing about the handshake.
		{[]string{"\n+OK\r\n"}, 0},
	}
	for i, c := range cases {
		g := &dialGate{}
		conn := &gatedConn{Conn: &chunkConn{chunks: c.chunks}, gate: g}
		buf := make([]byte, 64)
		for range c.chunks {
			if _, err := conn.Read(buf); err != nil {
				t.Fatal(err)
			}
		}
		g.mu.Lock()
		failures := g.failures
		g.mu.Unlock()
		if c.want == -1 {
			if !g.armed.Load() || failures != 0 {
				t.Errorf("case %d: armed=%v failures=%d, want a recorded success", i, g.armed.Load(), failures)
			}
		} else if failures != c.want || g.armed.Load() {
			t.Errorf("case %d: armed=%v failures=%d, want failures=%d", i, g.armed.Load(), failures, c.want)
		}
		if !conn.seen {
			t.Errorf("case %d: first reply not complete", i)
		}
	}
}

// After a re-dial's HELLO is rejected with an IAM backend error, the dial gate makes the
// next dial wait for the backoff instead of following the request rate; a successful
// handshake clears the delay.
func TestDialGate_SpacesOutRedials(t *testing.T) {
	var dropFirst atomic.Bool
	dropFirst.Store(true)
	srv := newScriptedValkey(t, func(conn int64, args []string) (string, bool) {
		switch {
		case strings.EqualFold(args[0], "HELLO") && conn == 2:
			return iamExhausted, false
		case strings.EqualFold(args[0], "GET") && conn == 1 && dropFirst.CompareAndSwap(true, false):
			return "$2\r\nok\r\n", true // the reply arrives, then the connection drops
		}
		return standaloneReply(conn, args)
	})
	const wait = 300 * time.Millisecond
	g := &dialGate{backoff: func(int) time.Duration { return wait }}
	opt := rueidis.ClientOption{
		InitAddress:       []string{srv.addr()},
		ForceSingleClient: true,
		PipelineMultiplex: -1, // one connection, so the test controls which one a command uses
		DisableCache:      true,
		AuthCredentialsFn: func(rueidis.AuthCredentialsContext) (rueidis.AuthCredentials, error) {
			return rueidis.AuthCredentials{Password: "tok"}, nil
		},
		DialCtxFn: gatedDialer(nil, g, false),
	}
	client, err := rueidis.NewClient(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx := context.Background()
	get := func() error { return client.Do(ctx, client.B().Get().Key("k").Build()).Error() }
	if err := get(); err != nil { // served by connection 1, which then drops
		t.Fatal(err)
	}
	if err := get(); err == nil || !strings.Contains(err.Error(), "ERR_IAM_EXHAUSTED") { // re-dial 2 is throttled
		t.Fatalf("got %v, want ERR_IAM_EXHAUSTED from the throttled re-dial", err)
	}
	start := time.Now()
	if err := get(); err != nil { // re-dial 3 waits for the gate, then works
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < wait {
		t.Fatalf("re-dial after the IAM error took %v, want at least the %v backoff", elapsed, wait)
	}
	if d, _ := g.delay(); d != 0 {
		t.Fatalf("delay after the successful handshake = %v, want 0", d)
	}
}

func TestGatedDialer_StopsWaitingWhenCtxEnds(t *testing.T) {
	g := &dialGate{backoff: func(int) time.Duration { return time.Hour }}
	g.handshake(handshakeOK, 0)
	g.handshake(handshakeIAMError, 0)
	dialed := false
	dial := gatedDialer(func(context.Context, string, *net.Dialer, *tls.Config) (net.Conn, error) {
		dialed = true
		return nil, errors.New("unreachable")
	}, g, false)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := dial(ctx, "10.0.0.1:6379", &net.Dialer{}, nil)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "IAM backend error") || dialed {
		t.Fatalf("got %v (dialed=%v), want the ctx error before dialing", err, dialed)
	}
}

// Without a dialer of the caller's, the gate dials the way rueidis does: over TLS when the
// ClientOption has a TLSConfig. With DisableTCPNoDelay, disableNoDelay reaches the TCP
// connection under TLS; Go can't read TCP_NODELAY back, so the test checks that the dial
// still works.
func TestGatedDialer_DefaultDialTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	dial := gatedDialer(nil, &dialGate{}, true)
	conn, err := dial(context.Background(), srv.Listener.Addr().String(), &net.Dialer{}, &tls.Config{RootCAs: pool})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	gc, ok := conn.(*gatedConn)
	if !ok {
		t.Fatalf("conn is %T, want *gatedConn", conn)
	}
	if tc, ok := gc.Conn.(*tls.Conn); !ok || !tc.ConnectionState().HandshakeComplete {
		t.Fatalf("dialed %T, want a TLS connection with its handshake done", gc.Conn)
	}
}

// installDialGate keeps a caller's deprecated DialFn underneath the gate. A caller's
// DialCtxFn is checked in TestResolve_DialGateForIAMOnly.
func TestInstallDialGate_KeepsCallerDialFn(t *testing.T) {
	calls := 0
	errDial := errors.New("dial")
	opt := rueidis.ClientOption{DialFn: func(string, *net.Dialer, *tls.Config) (net.Conn, error) {
		calls++
		return nil, errDial
	}}
	installDialGate(&opt)
	if _, err := opt.DialCtxFn(context.Background(), "a:1", &net.Dialer{}, nil); !errors.Is(err, errDial) || calls != 1 {
		t.Fatalf("got %v, calls %d", err, calls)
	}
}

// Only IAM puts the dial gate in front of new connections, since only IAM handshakes can
// fail with the IAM backend errors it reacts to. The gate keeps the caller's DialCtxFn
// underneath.
func TestResolve_DialGateForIAMOnly(t *testing.T) {
	cases := []struct {
		name  string
		opts  []Option
		gated bool
	}{
		{"IAM", []Option{WithIAMOptions(staticIAM())}, true},
		{"no auth option", nil, false},
	}
	for _, c := range cases {
		dials := 0
		local, remote := net.Pipe()
		option := initOption("10.0.0.2:6379")
		option.DialCtxFn = func(context.Context, string, *net.Dialer, *tls.Config) (net.Conn, error) {
			dials++
			return local, nil
		}
		opt, err := ResolveClientOption(context.Background(), option, c.opts...)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		conn, err := opt.DialCtxFn(context.Background(), "10.0.0.2:6379", &net.Dialer{}, nil)
		if err != nil || dials != 1 {
			t.Fatalf("%s: dial = %v, the caller's DialCtxFn ran %d times, want once", c.name, err, dials)
		}
		_, gated := conn.(*gatedConn)
		_ = conn.Close()
		_ = remote.Close()
		if gated != c.gated {
			t.Errorf("%s: gated = %v, want %v", c.name, gated, c.gated)
		}
	}
}

// With IAM and no dialer of the caller's, a client gets both the dial gate and the dial wait:
// the gate wraps the dial wait. This holds because ResolveClientOption sets the dial wait (in
// withDefaults) before it installs the gate, and withDefaults sets a DialCtxFn only when there
// is none. Installing the gate first would drop the dial wait for IAM clients.
func TestResolve_DialGateWrapsDialWait(t *testing.T) {
	opt, err := ResolveClientOption(context.Background(), initOption("10.0.0.15:6379"), WithIAMOptions(staticIAM()))
	if err != nil {
		t.Fatal(err)
	}

	// The gate: a connection to a node comes back gated.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	conn, err := opt.DialCtxFn(context.Background(), ln.Addr().String(), &net.Dialer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, gated := conn.(*gatedConn)
	_ = conn.Close()
	if !gated {
		t.Fatalf("the connection is a %T, want a *gatedConn", conn)
	}

	// The dial wait under it: after a refused dial to a node, new dials to it are skipped.
	// The wait after a failure is random and can be very short, so this tries 20 times, as
	// TestResolveClientOption_DialWait does.
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := closed.Addr().String()
	_ = closed.Close()
	skipped := 0
	for range 20 {
		_, err := opt.DialCtxFn(context.Background(), refused, &net.Dialer{}, nil)
		var waitErr *dialWaitError
		if errors.As(err, &waitErr) {
			skipped++
		}
	}
	if skipped == 0 {
		t.Fatal("no dial to a refused address was skipped in 20 tries: IAM clients don't get the dial wait")
	}
}

// chunkConn returns one chunk per Read.
type chunkConn struct {
	net.Conn
	chunks []string
}

func (c *chunkConn) Read(p []byte) (int, error) {
	if len(c.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.chunks[0])
	c.chunks = c.chunks[1:]
	return n, nil
}
