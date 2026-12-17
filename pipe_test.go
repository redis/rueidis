package rueidis

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/rueidis/internal/cmds"
)

type redisExpect struct {
	*redisMock
	err error
}

type redisMock struct {
	t    testing.TB
	buf  *bufio.Reader
	conn net.Conn
}

func (r *redisMock) ReadMessage() (RedisMessage, error) {
	m, err := readNextMessage(r.buf)
	if err != nil {
		return RedisMessage{}, err
	}
	return m, nil
}

func (r *redisMock) Expect(expected ...string) *redisExpect {
	if len(expected) == 0 {
		return &redisExpect{redisMock: r}
	}
	m, err := r.ReadMessage()
	if err != nil {
		return &redisExpect{redisMock: r, err: err}
	}
	if len(expected) != len(m.values()) {
		r.t.Fatalf("redismock receive unexpected command length: expected %v, got : %v", len(expected), m.values())
	}
	for i, expected := range expected {
		if m.values()[i].string() != expected {
			r.t.Fatalf("redismock receive unexpected command: expected %v, got : %v", expected, m.values()[i])
		}
	}
	return &redisExpect{redisMock: r}
}

func (r *redisExpect) ReplyString(replies ...string) *redisExpect {
	for _, reply := range replies {
		if r.err == nil {
			r.Reply(strmsg('+', reply))
		}
	}
	return r
}

func (r *redisExpect) ReplyBlobString(replies ...string) *redisExpect {
	for _, reply := range replies {
		if r.err == nil {
			r.Reply(strmsg('$', reply))
		}
	}
	return r
}

func (r *redisExpect) ReplyVerbatimString(replies ...string) *redisExpect {
	for _, reply := range replies {
		if r.err == nil {
			r.Reply(strmsg('=', reply))
		}
	}
	return r
}

func (r *redisExpect) ReplyError(replies ...string) *redisExpect {
	for _, reply := range replies {
		if r.err == nil {
			r.Reply(strmsg('-', reply))
		}
	}
	return r
}

func (r *redisExpect) ReplyInteger(replies ...int64) *redisExpect {
	for _, reply := range replies {
		if r.err == nil {
			r.Reply(RedisMessage{typ: ':', intlen: reply})
		}
	}
	return r
}

func (r *redisExpect) Reply(replies ...RedisMessage) *redisExpect {
	for _, reply := range replies {
		if r.err == nil {
			r.err = write(r.conn, reply)
		}
	}
	return r
}

func (r *redisMock) Close() {
	r.conn.Close()
}

func write(o io.Writer, m RedisMessage) (err error) {
	_, err = o.Write([]byte{m.typ})
	switch m.typ {
	case '$', '=':
		_, _ = o.Write(append([]byte(strconv.Itoa(len(m.string()))), '\r', '\n'))
		_, err = o.Write(append([]byte(m.string()), '\r', '\n'))
	case '+', '-', '_':
		_, err = o.Write(append([]byte(m.string()), '\r', '\n'))
	case ':':
		_, err = o.Write(append([]byte(strconv.FormatInt(m.intlen, 10)), '\r', '\n'))
	case '%', '>', '*':
		size := int64(len(m.values()))
		if m.typ == '%' {
			if size%2 != 0 {
				panic("map message with wrong value length")
			}
			size /= 2
		}
		_, err = o.Write(append([]byte(strconv.FormatInt(size, 10)), '\r', '\n'))
		for _, v := range m.values() {
			err = write(o, v)
		}
	default:
		panic("unimplemented write type")
	}
	return err
}

func setup(t *testing.T, option ClientOption) (*pipe, *redisMock, func(), func()) {
	if option.CacheSizeEachConn <= 0 {
		option.CacheSizeEachConn = DefaultCacheBytes
	}
	n1, n2 := net.Pipe()
	mock := &redisMock{
		t:    t,
		buf:  bufio.NewReader(n2),
		conn: n2,
	}
	go func() {
		mock.Expect("HELLO", "3").
			Reply(slicemsg(
				'%',
				[]RedisMessage{
					strmsg('+', "version"),
					strmsg('+', "6.0.0"),
					strmsg('+', "proto"),
					{typ: ':', intlen: 3},
				},
			))
		if option.ClientTrackingOptions != nil {
			mock.Expect(append([]string{"CLIENT", "TRACKING", "ON"}, option.ClientTrackingOptions...)...).
				ReplyString("OK")
		} else if !option.DisableCache {
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
				ReplyString("OK")
		}
		mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
			ReplyError("UNKNOWN COMMAND")
		mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
			ReplyError("UNKNOWN COMMAND")
	}()
	p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &option)
	if err != nil {
		t.Fatalf("pipe setup failed: %v", err)
	}
	if infoVersion := p.Info()["version"]; infoVersion.string() != "6.0.0" {
		t.Fatalf("pipe setup failed, unexpected hello response: %v", p.Info())
	}
	if version := p.Version(); version != 6 {
		t.Fatalf("pipe setup failed, unexpected version: %v", p.Version())
	}
	return p, mock, func() {
			go func() { mock.Expect("PING").ReplyString("OK") }()
			p.Close()
			mock.Close()
			for atomic.LoadInt32(&p.state) != 4 {
				t.Log("wait the pipe to be closed")
				time.Sleep(time.Millisecond * 100)
			}
		}, func() {
			n1.Close()
			n2.Close()
		}
}

func ExpectOK(t *testing.T, result RedisResult) {
	val, err := result.ToMessage()
	if err != nil {
		t.Errorf("unexpected error result: %v", err)
	}
	if str, _ := val.ToString(); str != "OK" {
		t.Errorf("unexpected result: %v", str)
	}
}

func TestNewPipe(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("Auth without Username", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "default", "pa", "SETNAME", "cn").
				Reply(slicemsg(
					'%',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 3},
						strmsg('+', "availability_zone"),
						strmsg('+', "us-west-1a"),
					},
				))
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("CLIENT", "NO-TOUCH", "ON").
				ReplyString("OK")
			mock.Expect("CLIENT", "NO-EVICT", "ON").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", "libname").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", "1").
				ReplyString("OK")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:      1,
			Password:      "pa",
			ClientName:    "cn",
			ClientNoEvict: true,
			ClientSetInfo: []string{"libname", "1"},
			ClientNoTouch: true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		if p.AZ() != "us-west-1a" {
			t.Fatalf("unexpected az: %v", p.AZ())
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth without Username AZ from INFO", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "default", "pa", "SETNAME", "cn").
				Reply(slicemsg(
					'%',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 3},
					},
				))
			mock.Expect("INFO", "SERVER").
				ReplyVerbatimString(`txt:# Server
redis_version:7.2.4
server_name:valkey
valkey_version:7.3.0
redis_git_sha1:0
redis_git_dirty:0
redis_build_id:0
redis_mode:cluster
os:Amazon MemoryDB
arch_bits:64
monotonic_clock:ARM CNTVCT @ 121 ticks/us
multiplexing_api:epoll
atomicvar_api:c11-builtin
gcc_version:0.0.0
process_id:1
run_id:63c3785f34bcf381b8652586ad4e57779ff59ede
tcp_port:6379
server_time_usec:1768651545574803
uptime_in_seconds:1451582
uptime_in_days:16
hz:10
configured_hz:10
lru_clock:7043865
executable:-
config_file:-
availability_zone:us-west-1a
`)
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("CLIENT", "NO-TOUCH", "ON").
				ReplyString("OK")
			mock.Expect("CLIENT", "NO-EVICT", "ON").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", "libname").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", "1").
				ReplyString("OK")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:            1,
			Password:            "pa",
			ClientName:          "cn",
			ClientNoEvict:       true,
			ClientSetInfo:       []string{"libname", "1"},
			ClientNoTouch:       true,
			EnableReplicaAZInfo: true,
			AZFromInfo:          true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		if p.AZ() != "us-west-1a" {
			t.Fatalf("unexpected az: %v", p.AZ())
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("AlwaysRESP2", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("AUTH", "pa").
				ReplyString("OK")
			mock.Expect("HELLO", "2").
				Reply(slicemsg(
					'*',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 2},
						strmsg('+', "availability_zone"),
						strmsg('+', "us-west-1a"),
					},
				))
			mock.Expect("CLIENT", "SETNAME", "cn").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("CLIENT", "NO-TOUCH", "ON").
				ReplyString("OK")
			mock.Expect("CLIENT", "NO-EVICT", "ON").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", "libname").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", "1").
				ReplyString("OK")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:      1,
			Password:      "pa",
			ClientName:    "cn",
			ClientNoEvict: true,
			ClientSetInfo: []string{"libname", "1"},
			ClientNoTouch: true,
			AlwaysRESP2:   true,
			DisableCache:  true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		if p.AZ() != "us-west-1a" {
			t.Fatalf("unexpected az: %v", p.AZ())
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("AlwaysRESP2 AZ from INFO", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("AUTH", "pa").
				ReplyString("OK")
			mock.Expect("HELLO", "2").
				Reply(slicemsg(
					'*',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 2},
					},
				))
			mock.Expect("INFO", "SERVER").
				ReplyBlobString(`# Server
redis_version:7.2.4
server_name:valkey
valkey_version:7.3.0
redis_git_sha1:0
redis_git_dirty:0
redis_build_id:0
redis_mode:cluster
os:Amazon MemoryDB
arch_bits:64
monotonic_clock:ARM CNTVCT @ 121 ticks/us
multiplexing_api:epoll
atomicvar_api:c11-builtin
gcc_version:0.0.0
process_id:1
run_id:63c3785f34bcf381b8652586ad4e57779ff59ede
tcp_port:6379
server_time_usec:1768651545574803
uptime_in_seconds:1451582
uptime_in_days:16
hz:10
configured_hz:10
lru_clock:7043865
executable:-
config_file:-
availability_zone:us-west-1a
`)
			mock.Expect("CLIENT", "SETNAME", "cn").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("CLIENT", "NO-TOUCH", "ON").
				ReplyString("OK")
			mock.Expect("CLIENT", "NO-EVICT", "ON").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", "libname").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", "1").
				ReplyString("OK")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:            1,
			Password:            "pa",
			ClientName:          "cn",
			ClientNoEvict:       true,
			ClientSetInfo:       []string{"libname", "1"},
			ClientNoTouch:       true,
			AlwaysRESP2:         true,
			DisableCache:        true,
			EnableReplicaAZInfo: true,
			AZFromInfo:          true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		if p.AZ() != "us-west-1a" {
			t.Fatalf("unexpected az: %v", p.AZ())
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth with Username", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa", "SETNAME", "cn").
				Reply(slicemsg(
					'%',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 3},
					},
				))
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:   1,
			Username:   "ua",
			Password:   "pa",
			ClientName: "cn",
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		if p.AZ() != "" {
			t.Fatalf("unexpected az: %v", p.AZ())
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth with Credentials Function", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa", "SETNAME", "cn").
				Reply(slicemsg(
					'%',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 3},
					},
				))
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB: 1,
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				return AuthCredentials{
					Username: "ua",
					Password: "pa",
				}, nil
			},
			ClientName: "cn",
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("With ClientSideTrackingOptions", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3").
				Reply(slicemsg(
					'%',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 3},
					},
				))
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN", "NOLOOP").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			ClientTrackingOptions: []string{"OPTIN", "NOLOOP"},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Init with ReplicaOnly", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa", "SETNAME", "cn").
				Reply(slicemsg(
					'%',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 3},
					},
				))
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("READONLY").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:    1,
			Username:    "ua",
			Password:    "pa",
			ClientName:  "cn",
			ReplicaOnly: true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Init with ReplicaOnly ignores READONLY Error", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa", "SETNAME", "cn").
				Reply(slicemsg(
					'%',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 3},
					},
				))
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("READONLY").
				ReplyError("This instance has cluster support disabled")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:    1,
			Username:    "ua",
			Password:    "pa",
			ClientName:  "cn",
			ReplicaOnly: true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Network Error", func(t *testing.T) {
		n1, n2 := net.Pipe()
		n1.Close()
		n2.Close()
		if _, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{}); err != io.ErrClosedPipe {
			t.Fatalf("pipe setup should failed with io.ErrClosedPipe, but got %v", err)
		}
	})
	t.Run("Auth Credentials Function Error", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		_, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB: 1,
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				return AuthCredentials{}, fmt.Errorf("auth credential failure")
			},
			ClientName: "cn",
		})
		if err.Error() != "auth credential failure" {
			t.Fatalf("pipe setup failed: %v", err)
		}
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh RESP3", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		refreshDone := make(chan struct{})
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa").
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
			mock.Expect("AUTH", "ua", "pa2").
				ReplyString("OK")
			close(refreshDone)
		}()
		var calls atomic.Int64
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				if calls.Add(1) == 1 {
					return AuthCredentials{Username: "ua", Password: "pa", RefreshAfter: time.Now().Add(10 * time.Millisecond)}, nil
				}
				return AuthCredentials{Username: "ua", Password: "pa2"}, nil
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		select {
		case <-refreshDone:
		case <-time.After(time.Second):
			t.Fatal("auth refresh did not run")
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh RESP3 Default User", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		refreshDone := make(chan struct{})
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "default", "pa").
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
			mock.Expect("AUTH", "default", "pa2").
				ReplyString("OK")
			close(refreshDone)
		}()
		var calls atomic.Int64
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				if calls.Add(1) == 1 {
					return AuthCredentials{Password: "pa", RefreshAfter: time.Now().Add(10 * time.Millisecond)}, nil
				}
				return AuthCredentials{Password: "pa2"}, nil
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		select {
		case <-refreshDone:
		case <-time.After(time.Second):
			t.Fatal("auth refresh did not run")
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh RESP2", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		refreshDone := make(chan struct{})
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("AUTH", "ua", "pa").
				ReplyString("OK")
			mock.Expect("HELLO", "2").
				Reply(slicemsg(
					'%',
					[]RedisMessage{
						strmsg('+', "proto"),
						{typ: ':', intlen: 2},
					},
				))
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("AUTH", "ua", "pa2").
				ReplyString("OK")
			close(refreshDone)
		}()
		var calls atomic.Int64
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			DisableCache: true,
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				if calls.Add(1) == 1 {
					return AuthCredentials{Username: "ua", Password: "pa", RefreshAfter: time.Now().Add(10 * time.Millisecond)}, nil
				}
				return AuthCredentials{Username: "ua", Password: "pa2"}, nil
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		select {
		case <-refreshDone:
		case <-time.After(time.Second):
			t.Fatal("auth refresh did not run")
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh NoBg Pool Lifecycle", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		refreshDone := make(chan struct{})
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa").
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
			mock.Expect("AUTH", "ua", "pa2").
				ReplyString("OK")
			close(refreshDone)
		}()
		var calls atomic.Int64
		pool := newPool(1, deadFn(), 0, 0, func(ctx context.Context) wire {
			p, err := newPipeNoBg(ctx, func(context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
				AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
					if calls.Add(1) == 1 {
						return AuthCredentials{Username: "ua", Password: "pa", RefreshAfter: time.Now().Add(10 * time.Millisecond)}, nil
					}
					return AuthCredentials{Username: "ua", Password: "pa2"}, nil
				},
			})
			if err != nil {
				t.Fatalf("pipe setup failed: %v", err)
			}
			return p
		})
		p := pool.Acquire(context.Background()).(*pipe)
		time.Sleep(50 * time.Millisecond)
		if calls.Load() != 1 {
			t.Fatalf("auth refresh ran while the pool had checked out the pipe, got %d calls", calls.Load())
		}
		pool.Store(p)
		select {
		case <-refreshDone:
		case <-time.After(time.Second):
			t.Fatal("auth refresh did not run after the pipe returned to the pool")
		}
		pool.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh Stops After Exit", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa").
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
		}()
		var calls atomic.Int64
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				if calls.Add(1) == 1 {
					return AuthCredentials{Username: "ua", Password: "pa", RefreshAfter: time.Now().Add(20 * time.Millisecond)}, nil
				}
				return AuthCredentials{Username: "ua", Password: "pa2"}, nil
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		p._exit(ErrClosing)
		time.Sleep(100 * time.Millisecond)
		if calls.Load() != 1 {
			t.Fatalf("auth refresh should stop after pipe exit, got %d calls", calls.Load())
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh Stops After NoBg Close", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa").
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
		}()
		var calls atomic.Int64
		p, err := newPipeNoBg(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				calls.Add(1)
				return AuthCredentials{Username: "ua", Password: "pa", RefreshAfter: time.Now().Add(20 * time.Millisecond)}, nil
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		p.Close()
		time.Sleep(100 * time.Millisecond)
		if calls.Load() != 1 {
			t.Fatalf("auth refresh should stop after no-background pipe close, got %d calls", calls.Load())
		}
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh Runs While Checked Out", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		refreshDone := make(chan struct{})
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa").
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
			mock.Expect("AUTH", "ua", "pa2").
				ReplyString("OK")
			close(refreshDone)
		}()
		var calls atomic.Int64
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				if calls.Add(1) == 1 {
					return AuthCredentials{Username: "ua", Password: "pa", RefreshAfter: time.Now().Add(10 * time.Millisecond)}, nil
				}
				return AuthCredentials{Username: "ua", Password: "pa2"}, nil
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		// A pipe checked out from a pool, as by Dedicate, keeps refreshing.
		if !p.StopTimer() {
			t.Fatal("StopTimer returned false")
		}
		select {
		case <-refreshDone:
		case <-time.After(time.Second):
			t.Fatal("auth refresh did not run while the pipe was checked out")
		}
		p.ResetTimer()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh Behind Blocking Command", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		blocked := make(chan struct{})
		unblock := make(chan struct{})
		refreshDone := make(chan struct{})
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa").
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
			blpop := mock.Expect("BLPOP", "k", "0")
			close(blocked)
			<-unblock
			blpop.Reply(slicemsg('*', []RedisMessage{strmsg('+', "k"), strmsg('+', "v")}))
			// The AUTH that timed out behind BLPOP is still applied.
			mock.Expect("AUTH", "ua", "pa2").
				ReplyString("OK")
			mock.Expect("PING").
				ReplyString("PONG")
			close(refreshDone)
		}()
		far := time.Now().Add(time.Hour)
		var calls atomic.Int64
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			ConnWriteTimeout: 20 * time.Millisecond,
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				if calls.Add(1) == 1 {
					return AuthCredentials{Username: "ua", Password: "pa", RefreshAfter: time.Now().Add(time.Hour)}, nil
				}
				return AuthCredentials{Username: "ua", Password: "pa2", RefreshAfter: far}, nil
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		blpopDone := make(chan error, 1)
		go func() {
			blpopDone <- p.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLPOP", "k", "0"})).Error()
		}()
		<-blocked
		now := time.Now()
		p.authRefreshAt.Store(&now)
		p.authTimer.Reset(0)
		// The AUTH hits ConnWriteTimeout behind BLPOP. The refresh must still
		// schedule the next one and keep the pipe open.
		deadline := time.After(time.Second)
		for at := p.authRefreshAt.Load(); !at.Equal(far); at = p.authRefreshAt.Load() {
			select {
			case <-deadline:
				t.Fatal("auth refresh did not finish behind the blocking command")
			case <-time.After(5 * time.Millisecond):
			}
		}
		if err := p.Error(); err != nil {
			t.Fatalf("auth refresh closed the pipe behind a blocking command: %v", err)
		}
		close(unblock)
		if err := <-blpopDone; err != nil {
			t.Fatalf("unexpected blpop err %v", err)
		}
		if err := p.Do(context.Background(), cmds.PingCmd).Error(); err != nil {
			t.Fatalf("unexpected ping err %v", err)
		}
		select {
		case <-refreshDone:
		case <-time.After(time.Second):
			t.Fatal("queued AUTH was not applied after the blocking command")
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh Timeout Keeps Pipe", func(t *testing.T) {
		// On a pipelining pipe, as every pub/sub pipe is, an AUTH that hits
		// ConnWriteTimeout does not close the pipe, and its late reply is
		// consumed.
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		refreshRead := make(chan struct{})
		authReply := make(chan struct{})
		refreshDone := make(chan struct{})
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa").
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
			auth := mock.Expect("AUTH", "ua", "pa2")
			close(refreshRead)
			<-authReply
			auth.ReplyString("OK")
			mock.Expect("PING").
				ReplyString("PONG")
			close(refreshDone)
		}()
		far := time.Now().Add(time.Hour)
		var calls atomic.Int64
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			ConnWriteTimeout: 20 * time.Millisecond,
			AlwaysPipelining: true,
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				if calls.Add(1) == 1 {
					return AuthCredentials{Username: "ua", Password: "pa", RefreshAfter: time.Now().Add(10 * time.Millisecond)}, nil
				}
				return AuthCredentials{Username: "ua", Password: "pa2", RefreshAfter: far}, nil
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		select {
		case <-refreshRead:
		case <-time.After(time.Second):
			t.Fatal("auth refresh command was not sent")
		}
		// The mock holds the reply past ConnWriteTimeout.
		deadline := time.After(time.Second)
		for at := p.authRefreshAt.Load(); !at.Equal(far); at = p.authRefreshAt.Load() {
			if err := p.Error(); err != nil {
				t.Fatalf("auth refresh timeout closed the pipe: %v", err)
			}
			select {
			case <-deadline:
				t.Fatal("auth refresh did not finish")
			case <-time.After(5 * time.Millisecond):
			}
		}
		close(authReply)
		if err := p.Do(context.Background(), cmds.PingCmd).Error(); err != nil {
			t.Fatalf("unexpected ping err %v", err)
		}
		select {
		case <-refreshDone:
		case <-time.After(time.Second):
			t.Fatal("late AUTH reply was not consumed")
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth Credentials Refresh Rejected Keeps Pipe", func(t *testing.T) {
		// A rejected AUTH, as a subscribed RESP2 connection or Valkey 8.1 to
		// 9.x with module auth reply, leaves the pipe open with its current
		// credentials and schedules the next refresh.
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		refreshDone := make(chan struct{})
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa").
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
			mock.Expect("AUTH", "ua", "pa2").
				ReplyError("ERR Can't execute 'auth': only (P|S)SUBSCRIBE / (P|S)UNSUBSCRIBE / PING / QUIT / RESET are allowed in this context")
			mock.Expect("PING").
				ReplyString("PONG")
			close(refreshDone)
		}()
		far := time.Now().Add(time.Hour)
		var calls atomic.Int64
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			AuthCredentialsFn: func(context AuthCredentialsContext) (AuthCredentials, error) {
				if calls.Add(1) == 1 {
					return AuthCredentials{Username: "ua", Password: "pa", RefreshAfter: time.Now().Add(10 * time.Millisecond)}, nil
				}
				return AuthCredentials{Username: "ua", Password: "pa2", RefreshAfter: far}, nil
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		deadline := time.After(time.Second)
		for at := p.authRefreshAt.Load(); !at.Equal(far); at = p.authRefreshAt.Load() {
			if err := p.Error(); err != nil {
				t.Fatalf("rejected auth refresh closed the pipe: %v", err)
			}
			select {
			case <-deadline:
				t.Fatal("auth refresh did not finish")
			case <-time.After(5 * time.Millisecond):
			}
		}
		if err := p.Do(context.Background(), cmds.PingCmd).Error(); err != nil {
			t.Fatalf("unexpected ping err %v", err)
		}
		select {
		case <-refreshDone:
		case <-time.After(time.Second):
			t.Fatal("pipe unusable after the rejected auth refresh")
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("With DisableClientSetInfo", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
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
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			ClientSetInfo: DisableClientSetInfo,
		})
		go func() {
			mock.Expect("PING").
				ReplyString("OK")
		}()
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("With EnableRedirect", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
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
			mock.Expect("CLIENT", "CAPA", "redirect").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyString("OK")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			Standalone: StandaloneOption{
				EnableRedirect: true,
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
}

func TestNewPipeSkipsContextWithTimeoutWhenParentDeadlineIsTighter(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	n1, n2 := net.Pipe()
	mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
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
			ReplyString("OK")
		mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
			ReplyString("OK")
	}()
	parent, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	p, err := newPipe(parent, func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{})
	if err != nil {
		t.Fatalf("pipe setup failed: %v", err)
	}
	go func() { mock.Expect("PING").ReplyString("OK") }()
	p.Close()
	mock.Close()
	n1.Close()
	n2.Close()
}

func TestNewRESP2Pipe(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("Without DisableCache", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
				ReplyError("ERR unknown subcommand or wrong number of arguments for 'TRACKING'. Try CLIENT HELP")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("PING").ReplyString("OK")
		}()
		if _, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{}); !errors.Is(err, ErrNoCache) {
			t.Fatalf("unexpected err: %v", err)
		}
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Without DisableCache 2", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("CLIENT", "TRACKING", "ON", "OPTIN").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("PING").ReplyString("OK")
		}()
		if _, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{}); !errors.Is(err, ErrNoCache) {
			t.Fatalf("unexpected err: %v", err)
		}
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("With Hello Proto 2", func(t *testing.T) { // kvrocks version 2.2.0
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3").
				Reply(slicemsg('*', []RedisMessage{
					strmsg('+', "server"),
					strmsg('+', "redis"),
					strmsg('+', "proto"),
					{typ: ':', intlen: 2},
					strmsg('+', "availability_zone"),
					strmsg('+', "us-west-1a"),
				}))
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("HELLO", "2").
				Reply(slicemsg('*', []RedisMessage{
					strmsg('+', "server"),
					strmsg('+', "redis"),
					strmsg('+', "proto"),
					{typ: ':', intlen: 2},
					strmsg('+', "availability_zone"),
					strmsg('+', "us-west-1a"),
				}))
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			DisableCache: true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		if p.version >= 6 {
			t.Fatalf("unexpected p.version: %v", p.version)
		}
		if p.AZ() != "us-west-1a" {
			t.Fatalf("unexpected az: %v", p.AZ())
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth without Username", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "default", "pa", "SETNAME", "cn").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("SELECT", "1").
				ReplyError("ERR ACL")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("AUTH", "pa").
				ReplyString("OK")
			mock.Expect("HELLO", "2").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("CLIENT", "SETNAME", "cn").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:     1,
			Password:     "pa",
			ClientName:   "cn",
			DisableCache: true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		if p.version >= 6 {
			t.Fatalf("unexpected p.version: %v", p.version)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Auth with Username", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa", "SETNAME", "cn").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("SELECT", "1").
				ReplyError("ERR ACL")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("AUTH", "ua", "pa").
				ReplyString("OK")
			mock.Expect("HELLO", "2").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("CLIENT", "SETNAME", "cn").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:     1,
			Username:     "ua",
			Password:     "pa",
			ClientName:   "cn",
			DisableCache: true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		if p.version >= 6 {
			t.Fatalf("unexpected p.version: %v", p.version)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Init with ReplicaOnly", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "default", "pa", "SETNAME", "cn").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("SELECT", "1").
				ReplyError("ERR ACL")
			mock.Expect("READONLY").
				ReplyError("ERR ACL")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("AUTH", "pa").
				ReplyString("OK")
			mock.Expect("HELLO", "2").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("CLIENT", "SETNAME", "cn").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("READONLY").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:     1,
			Password:     "pa",
			ClientName:   "cn",
			DisableCache: true,
			ReplicaOnly:  true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		if p.version >= 6 {
			t.Fatalf("unexpected p.version: %v", p.version)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Init with ReplicaOnly ignores READONLY error", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "default", "pa", "SETNAME", "cn").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("SELECT", "1").
				ReplyError("ERR ACL")
			mock.Expect("READONLY").
				ReplyError("ERR ACL")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("AUTH", "pa").
				ReplyString("OK")
			mock.Expect("HELLO", "2").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("CLIENT", "SETNAME", "cn").
				ReplyString("OK")
			mock.Expect("SELECT", "1").
				ReplyString("OK")
			mock.Expect("READONLY").
				ReplyError("This instance has cluster support disabled")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:     1,
			Password:     "pa",
			ClientName:   "cn",
			DisableCache: true,
			ReplicaOnly:  true,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		if p.version >= 6 {
			t.Fatalf("unexpected p.version: %v", p.version)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("Network Error", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3", "AUTH", "ua", "pa", "SETNAME", "cn").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("SELECT", "1").
				ReplyError("ERR ACL")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyError("UNKNOWN COMMAND")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyError("UNKNOWN COMMAND")
			n1.Close()
			n2.Close()
		}()
		_, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			SelectDB:     1,
			Username:     "ua",
			Password:     "pa",
			ClientName:   "cn",
			DisableCache: true,
		})
		if err != io.ErrClosedPipe {
			t.Fatalf("pipe setup should failed with io.ErrClosedPipe, but got %v", err)
		}
	})
	t.Run("With EnableRedirect RESP2", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			// First batch: RESP3 attempt
			mock.Expect("HELLO", "3").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("CLIENT", "NO-EVICT", "ON").
				ReplyString("OK") // ignored because r2=true
			mock.Expect("CLIENT", "CAPA", "redirect").
				ReplyString("OK") // ignored because r2=true
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyString("OK") // last 2 are skipped from error checking
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyString("OK")
			// Second batch: RESP2 fallback
			mock.Expect("HELLO", "2").
				Reply(slicemsg('*', []RedisMessage{
					strmsg('+', "proto"),
					{typ: ':', intlen: 2},
				}))
			mock.Expect("CLIENT", "NO-EVICT", "ON").
				ReplyString("OK")
			mock.Expect("CLIENT", "CAPA", "redirect").
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-NAME", LibName).
				ReplyString("OK")
			mock.Expect("CLIENT", "SETINFO", "LIB-VER", LibVer).
				ReplyString("OK")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			DisableCache:  true,
			ClientNoEvict: true,
			Standalone: StandaloneOption{
				EnableRedirect: true,
			},
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
	t.Run("With DisableClientSetInfo", func(t *testing.T) {
		n1, n2 := net.Pipe()
		mock := &redisMock{buf: bufio.NewReader(n2), conn: n2, t: t}
		go func() {
			mock.Expect("HELLO", "3").
				ReplyError("ERR unknown command `HELLO`")
			mock.Expect("HELLO", "2").
				ReplyError("ERR unknown command `HELLO`")
		}()
		p, err := newPipe(context.Background(), func(ctx context.Context) (net.Conn, error) { return n1, nil }, &ClientOption{
			DisableCache:  true,
			ClientSetInfo: DisableClientSetInfo,
		})
		if err != nil {
			t.Fatalf("pipe setup failed: %v", err)
		}
		if p.version >= 6 {
			t.Fatalf("unexpected p.version: %v", p.version)
		}
		go func() { mock.Expect("PING").ReplyString("OK") }()
		p.Close()
		mock.Close()
		n1.Close()
		n2.Close()
	})
}

func TestWriteSingleFlush(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	go func() { mock.Expect("PING").ReplyString("OK") }()
	ExpectOK(t, p.Do(context.Background(), cmds.NewCompleted([]string{"PING"})))
}

func TestIgnoreOutOfBandDataDuringSyncMode(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	go func() {
		mock.Expect("PING").Reply(strmsg('>', "This should be ignore")).ReplyString("OK")
	}()
	ExpectOK(t, p.Do(context.Background(), cmds.NewCompleted([]string{"PING"})))
}

func TestWriteSinglePipelineFlush(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)

	for range times {
		go func() {
			ExpectOK(t, p.Do(context.Background(), cmds.NewCompleted([]string{"PING"})))
		}()
	}
	for range times {
		mock.Expect("PING").ReplyString("OK")
	}
}

func TestWriteWithMaxFlushDelay(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{
		AlwaysPipelining: true,
		MaxFlushDelay:    20 * time.Microsecond,
	})
	defer cancel()
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)

	for range times {
		go func() {
			ExpectOK(t, p.Do(context.Background(), cmds.NewCompleted([]string{"PING"})))
		}()
	}
	for range times {
		mock.Expect("PING").ReplyString("OK")
	}
}

func TestBlockWriteWithNoMaxFlushDelay(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{
		AlwaysPipelining: true,
		MaxFlushDelay:    20 * time.Microsecond,
	})
	defer cancel()
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)

	for range times {
		go func() {
			for _, resp := range p.DoMulti(context.Background(),
				cmds.NewBlockingCompleted([]string{"PING"}),
				cmds.NewBlockingCompleted([]string{"PING"})).s {
				ExpectOK(t, resp)
			}
		}()
	}
	for range times {
		mock.Expect("PING").ReplyString("OK").Expect("PING").ReplyString("OK")
	}
}

func TestWriteWithYieldBeforeFlush(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{
		AlwaysPipelining: true,
		YieldBeforeFlush: true,
	})
	defer cancel()
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)

	for range times {
		go func() {
			defer wg.Done()
			ExpectOK(t, p.Do(context.Background(), cmds.NewCompleted([]string{"PING"})))
		}()
	}
	for range times {
		mock.Expect("PING").ReplyString("OK")
	}
	wg.Wait()
}

func TestBlockWriteWithYieldBeforeFlush(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{
		AlwaysPipelining: true,
		YieldBeforeFlush: true,
	})
	defer cancel()
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)

	for range times {
		go func() {
			defer wg.Done()
			for _, resp := range p.DoMulti(context.Background(),
				cmds.NewBlockingCompleted([]string{"PING"}),
				cmds.NewBlockingCompleted([]string{"PING"})).s {
				ExpectOK(t, resp)
			}
		}()
	}
	for range times {
		mock.Expect("PING").ReplyString("OK").Expect("PING").ReplyString("OK")
	}
	wg.Wait()
}

func TestWriteMultiFlush(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	go func() {
		mock.Expect("PING").Expect("PING").ReplyString("OK").ReplyString("OK")
	}()
	for _, resp := range p.DoMulti(context.Background(), cmds.NewCompleted([]string{"PING"}), cmds.NewCompleted([]string{"PING"})).s {
		ExpectOK(t, resp)
	}
}

func TestWriteMultiPipelineFlush(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)

	for range times {
		go func() {
			for _, resp := range p.DoMulti(context.Background(), cmds.NewCompleted([]string{"PING"}), cmds.NewCompleted([]string{"PING"})).s {
				ExpectOK(t, resp)
			}
		}()
	}

	for range times {
		mock.Expect("PING").Expect("PING").ReplyString("OK").ReplyString("OK")
	}
}

func TestDoStreamAutoPipelinePanic(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, shutdown := setup(t, ClientOption{})
	p.background()
	defer func() {
		if msg := recover(); !strings.Contains(msg.(string), "bug") {
			t.Fatal("should panic")
		}
		shutdown()
	}()
	p.DoStream(context.Background(), nil, cmds.NewCompleted([]string{"PING"}))
}

func TestDoMultiStreamAutoPipelinePanic(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, shutdown := setup(t, ClientOption{})
	p.background()
	defer func() {
		if msg := recover(); !strings.Contains(msg.(string), "bug") {
			t.Fatal("should panic")
		}
		shutdown()
	}()
	p.DoMultiStream(context.Background(), nil, cmds.NewCompleted([]string{"PING"}))
}

func TestDoStreamConcurrentPanic(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, shutdown := setup(t, ClientOption{})
	defer func() {
		if msg := recover(); !strings.Contains(msg.(string), "bug") {
			t.Fatal("should panic")
		}
		shutdown()
	}()
	go func() {
		mock.Expect("PING")
	}()
	p.DoStream(context.Background(), nil, cmds.NewCompleted([]string{"PING"}))
	p.DoStream(context.Background(), nil, cmds.NewCompleted([]string{"PING"}))
}

func TestDoMultiStreamConcurrentPanic(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, shutdown := setup(t, ClientOption{})
	defer func() {
		if msg := recover(); !strings.Contains(msg.(string), "bug") {
			t.Fatal("should panic")
		}
		shutdown()
	}()
	go func() {
		mock.Expect("PING")
	}()
	p.DoMultiStream(context.Background(), nil, cmds.NewCompleted([]string{"PING"}))
	p.DoMultiStream(context.Background(), nil, cmds.NewCompleted([]string{"PING"}))
}

func TestDoStreamRecycle(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	go func() {
		mock.Expect("PING").ReplyString("OK")
	}()
	conns := newPool(1, nil, 0, 0, nil)
	s := p.DoStream(context.Background(), conns, cmds.NewCompleted([]string{"PING"}))
	buf := bytes.NewBuffer(nil)
	if err := s.Error(); err != nil {
		t.Errorf("unexpected err %v\n", err)
	}
	for s.HasNext() {
		n, err := s.WriteTo(buf)
		if err != nil {
			t.Errorf("unexpected err %v\n", err)
		}
		if n != 2 {
			t.Errorf("unexpected n %v\n", n)
		}
	}
	if buf.String() != "OK" {
		t.Errorf("unexpected result %v\n", buf.String())
	}
	if err := s.Error(); err != io.EOF {
		t.Errorf("unexpected err %v\n", err)
	}
	if w := conns.Acquire(context.Background()); w != p {
		t.Errorf("pipe is not recycled\n")
	}
}

type limitedbuffer struct {
	buf []byte
}

func (b *limitedbuffer) String() string {
	return string(b.buf)
}

func (b *limitedbuffer) Write(buf []byte) (n int, err error) {
	return n, err
}

func (b *limitedbuffer) ReadFrom(r io.Reader) (n int64, err error) {
	if n, err := r.Read(b.buf); err == nil {
		return int64(n), io.EOF
	} else {
		return int64(n), err
	}
}

func TestDoStreamRecycleDestinationFull(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	go func() {
		mock.Expect("PING").ReplyBlobString("OK")
	}()
	conns := newPool(1, nil, 0, 0, nil)
	s := p.DoStream(context.Background(), conns, cmds.NewCompleted([]string{"PING"}))
	buf := &limitedbuffer{buf: make([]byte, 1)}
	if err := s.Error(); err != nil {
		t.Errorf("unexpected err %v\n", err)
	}
	for s.HasNext() {
		n, err := s.WriteTo(buf)
		if err != io.EOF {
			t.Errorf("unexpected err %v\n", err)
		}
		if n != 1 {
			t.Errorf("unexpected n %v\n", n)
		}
	}
	if buf.String() != "O" {
		t.Errorf("unexpected result %v\n", buf.String())
	}
	if err := s.Error(); err != io.EOF {
		t.Errorf("unexpected err %v\n", err)
	}
	if w := conns.Acquire(context.Background()); w != p {
		t.Errorf("pipe is not recycled\n")
	}
}

func TestDoStreamChunkedDestinationFull(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	go func() {
		mock.Expect("GET", "a")
		_, _ = io.WriteString(mock.conn, "$?\r\n;4\r\nHell\r\n;5\r\no wor\r\n;1\r\nd\r\n;0\r\n")
	}()
	conns := newPool(1, nil, 0, 0, nil)
	s := p.DoStream(context.Background(), conns, cmds.NewCompleted([]string{"GET", "a"}))
	buf := &limitedbuffer{buf: make([]byte, 1)}
	n, err := s.WriteTo(buf)
	if n != 1 || err != io.EOF || buf.String() != "H" {
		t.Fatalf("unexpected stream result: n=%d, err=%v, data=%q", n, err, buf.String())
	}
	if s.HasNext() {
		t.Fatal("stream should stop after an incomplete response")
	}
	if p.Error() == nil {
		t.Fatal("pipe with unread response chunks must be closed")
	}
}

func TestDoMultiStreamRecycle(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	go func() {
		mock.Expect("PING").Expect("PING").ReplyString("OK").ReplyString("OK")
	}()
	conns := newPool(1, nil, 0, 0, nil)
	s := p.DoMultiStream(context.Background(), conns, cmds.NewCompleted([]string{"PING"}), cmds.NewCompleted([]string{"PING"}))
	buf := bytes.NewBuffer(nil)
	if err := s.Error(); err != nil {
		t.Errorf("unexpected err %v\n", err)
	}
	for s.HasNext() {
		n, err := s.WriteTo(buf)
		if err != nil {
			t.Errorf("unexpected err %v\n", err)
		}
		if n != 2 {
			t.Errorf("unexpected n %v\n", n)
		}
	}
	if buf.String() != "OKOK" {
		t.Errorf("unexpected result %v\n", buf.String())
	}
	if err := s.Error(); err != io.EOF {
		t.Errorf("unexpected err %v\n", err)
	}
	if w := conns.Acquire(context.Background()); w != p {
		t.Errorf("pipe is not recycled\n")
	}
}

func TestDoMultiStreamRecycleDestinationFull(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()
	go func() {
		mock.Expect("PING").Expect("PING").ReplyBlobString("OK").ReplyBlobString("OK")
	}()
	conns := newPool(1, nil, 0, 0, nil)
	s := p.DoMultiStream(context.Background(), conns, cmds.NewCompleted([]string{"PING"}), cmds.NewCompleted([]string{"PING"}))
	buf := &limitedbuffer{buf: make([]byte, 1)}
	if err := s.Error(); err != nil {
		t.Errorf("unexpected err %v\n", err)
	}
	for s.HasNext() {
		n, err := s.WriteTo(buf)
		if err != io.EOF {
			t.Errorf("unexpected err %v\n", err)
		}
		if n != 1 {
			t.Errorf("unexpected n %v\n", n)
		}
	}
	if buf.String() != "O" {
		t.Errorf("unexpected result %v\n", buf.String())
	}
	if err := s.Error(); err != io.EOF {
		t.Errorf("unexpected err %v\n", err)
	}
	if w := conns.Acquire(context.Background()); w != p {
		t.Errorf("pipe is not recycled\n")
	}
}

func TestNoReplyExceedRingSize(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	times := (2 << (DefaultRingScale - 1)) * 3
	wait := make(chan struct{})
	go func() {
		for range times {
			if err := p.Do(context.Background(), cmds.UnsubscribeCmd).Error(); err != nil {
				t.Errorf("unexpected err %v", err)
			}
		}
		close(wait)
	}()

	for range times {
		mock.Expect("UNSUBSCRIBE").Reply(slicemsg('>', []RedisMessage{
			strmsg('+', "unsubscribe"),
			strmsg('+', "1"),
			{typ: ':', intlen: 0},
		})).Expect(cmds.PingCmd.Commands()...).Reply(strmsg('+', "PONG"))
	}
	<-wait
}

func TestPanicOnProtocolBug(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{})

	go func() {
		mock.Expect().ReplyString("cause panic")
	}()

	defer func() {
		const want = "protocol bug, message handled out of order: got simple string of 11 bytes with no command waiting"
		if err, ok := recover().(error); !ok || !errors.Is(err, ErrProtocolBug) || err.Error() != want {
			t.Fatalf("should panic on protocolbug, got %v", err)
		}
	}()

	p._backgroundRead()
}

func isProtocolBug(v any) bool {
	err, ok := v.(error)
	return ok && errors.Is(err, ErrProtocolBug)
}

func setNoProtocolBugPanic(t *testing.T) {
	old := noProtocolBugPanicFromEnv
	noProtocolBugPanicFromEnv = true
	t.Cleanup(func() { noProtocolBugPanicFromEnv = old })
}

func TestNoPanicOnProtocolBug(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	setNoProtocolBugPanic(t)

	p, mock, _, _ := setup(t, ClientOption{})
	p.background()

	go func() {
		mock.Expect("GET", "a").ReplyString("1").ReplyString("unexpected")
	}()
	if v, err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).ToString(); err != nil || v != "1" {
		t.Fatalf("unexpected result %v %v", v, err)
	}
	waitPipeClosed(t, p)
	if err := p.Error(); !errors.Is(err, ErrProtocolBug) {
		t.Fatalf("unexpected pipe error %v", err)
	}
	if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).Error(); !errors.Is(err, ErrProtocolBug) {
		t.Fatalf("unexpected result error %v", err)
	}
}

func TestNoPanicOnProtocolBugFailsWaitingCommand(t *testing.T) {
	setNoProtocolBugPanic(t)

	for _, c := range []struct {
		name    string
		cmds    []cmds.Completed
		replies []RedisMessage
		want    string
	}{
		{
			name: "push while waiting for a reply",
			cmds: []cmds.Completed{cmds.NewCompleted([]string{"GET", "a"})},
			replies: []RedisMessage{slicemsg('>', []RedisMessage{
				strmsg('+', "subscribe"),
				strmsg('+', "ch1"),
				{typ: ':', intlen: 1},
			})},
			want: `got push "subscribe" of 3 elements while waiting for GET`,
		},
		{
			name:    "missing unsubscribe reply",
			cmds:    []cmds.Completed{cmds.NewBuilder(cmds.NoSlot).Sunsubscribe().Channel("ch1").Build(), cmds.PingCmd},
			replies: []RedisMessage{strmsg('-', "MOVED 1 127.0.0.1:6379"), strmsg('-', "MOVED 1 127.0.0.1:6379")},
			want:    `got simple error MOVED while waiting for PING`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer ShouldNotLeak(SetupLeakDetection())
			p, mock, _, _ := setup(t, ClientOption{})
			atomic.StoreInt32(&p.state, 1)

			var chs []chan RedisResult
			for _, cmd := range c.cmds {
				ch, _ := p.queue.PutOne(context.Background(), cmd)
				p.queue.NextWriteCmd()
				chs = append(chs, ch)
			}
			go func() {
				mock.Expect().Reply(c.replies...)
			}()
			result := make(chan error, 1)
			go func() {
				for _, ch := range chs[:len(chs)-1] {
					<-ch
				}
				result <- (<-chs[len(chs)-1]).Error()
			}()

			want := "protocol bug, message handled out of order: " + c.want
			if err := p._backgroundRead(); !errors.Is(err, ErrProtocolBug) || err.Error() != want {
				t.Fatalf("unexpected error %v", err)
			}
			if err := <-result; !errors.Is(err, ErrProtocolBug) {
				t.Fatalf("unexpected result error %v", err)
			}
		})
	}
}

func TestDescribeReply(t *testing.T) {
	for _, c := range []struct {
		msg  RedisMessage
		want string
	}{
		{strmsg('-', "READONLY You can't write against a read only replica."), "simple error READONLY"},
		{strmsg('-', "user:alice@example.com not found"), "simple error of 32 bytes"},
		{strmsg('$', "secret"), "blob string of 6 bytes"},
		{slicemsg('*', []RedisMessage{strmsg('+', "secret"), strmsg('+', "secret")}), "array of 2 elements"},
		{RedisMessage{typ: '?'}, `type '?'`},
	} {
		if got := describeReply(&c.msg); got != c.want {
			t.Errorf("describeReply(%v) = %q, want %q", c.msg, got, c.want)
		}
	}
}

// waitPipeClosed fails the test instead of hanging when the background worker never finishes.
func waitPipeClosed(t *testing.T, p *pipe) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for atomic.LoadInt32(&p.state) != 4 {
		if time.Now().After(deadline) {
			t.Fatalf("the pipe is not closed in time, state: %d", atomic.LoadInt32(&p.state))
		}
		time.Sleep(time.Millisecond * 10)
	}
}

func TestBackgroundSkipReadWrite(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})
	defer closeConn() // also releases the mock when an assertion below fails
	p.conn = &halfClosedConn{Conn: p.conn}

	// a command queued while the sync path still owned the connection
	p.incrWaits()
	ch, _ := p.queue.PutOne(context.Background(), cmds.PingCmd)

	// the sync path has given up on its command, marked the pipe as failed and closed the connection
	p.error.CompareAndSwap(nil, &errs{error: os.ErrDeadlineExceeded})
	p.conn.Close()
	p.backgroundSkipReadWrite()

	replied := make(chan struct{})
	go func() {
		mock.Expect().ReplyString("late reply")
		close(replied)
	}()

	// the queued command is still answered with the pipe error
	select {
	case resp := <-ch:
		if err := resp.Error(); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("unexpected err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the queued command is not answered in time")
	}
	p.decrWaits()
	waitPipeClosed(t, p)
	select {
	case <-p.close:
	default:
		t.Fatalf("p.close should be closed without _backgroundWrite")
	}
	// but nothing is read from the connection
	select {
	case <-replied:
		t.Fatalf("the late reply should not be read from a failed pipe")
	case <-time.After(time.Millisecond * 100):
	}

	closeConn()
	<-replied
}

// halfClosedConn keeps the connection readable after Close. A tls.Conn behaves like this for
// the sync path when another goroutine, such as the ping timer, is already inside Close writing
// the close_notify alert: the second Close returns immediately while the socket is still open.
type halfClosedConn struct {
	net.Conn
}

func (c *halfClosedConn) Close() error {
	return nil
}

// testNoProtocolBugOnLateReplyAfterSyncTimeout lets do, which must send n PING commands through
// a sync path, time out, and then delivers a late reply on the connection that is still readable.
func testNoProtocolBugOnLateReplyAfterSyncTimeout(t *testing.T, p *pipe, mock *redisMock, closeConn func(), n int, do func() error) {
	defer closeConn() // also releases the mock when an assertion below fails
	p.timeout = 50 * time.Millisecond
	p.conn = &halfClosedConn{Conn: p.conn}

	replied := make(chan struct{})
	go func() {
		for i := 0; i < n; i++ {
			mock.Expect("PING")
		}
		time.Sleep(p.timeout * 3) // reply after the sync path has timed out
		mock.Expect().ReplyString("PONG")
		close(replied)
	}()

	if err := do(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}

	// without the fix, the background worker started by the sync path reads the late PONG and panics
	select {
	case <-replied:
		t.Fatalf("the late reply should not be read from a failed pipe")
	case <-time.After(p.timeout * 6):
	}

	closeConn()
	<-replied
	waitPipeClosed(t, p)
}

func TestNoProtocolBugOnLateReplyAfterSyncTimeout(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})
	testNoProtocolBugOnLateReplyAfterSyncTimeout(t, p, mock, closeConn, 1, func() error {
		return p.Do(context.Background(), cmds.PingCmd).Error()
	})
}

func TestNoProtocolBugOnLateReplyAfterSyncTimeoutMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})
	testNoProtocolBugOnLateReplyAfterSyncTimeout(t, p, mock, closeConn, 2, func() error {
		resps := p.DoMulti(context.Background(), cmds.PingCmd, cmds.PingCmd).s
		for _, resp := range resps[1:] {
			if err := resp.Error(); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("unexpected err %v", err)
			}
		}
		return resps[0].Error()
	})
}

func TestNoProtocolBugOnLateReplyAfterSyncTimeoutRacingClose(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})
	// Close() or ConnLifetime expiry has already stored its error, so the sync path loses the
	// CompareAndSwap on p.error. The decision to skip reading must not depend on the error value.
	p.error.Store(errClosing)
	testNoProtocolBugOnLateReplyAfterSyncTimeout(t, p, mock, closeConn, 1, func() error {
		return p.Do(context.Background(), cmds.PingCmd).Error()
	})
}

func TestResponseSequenceWithPushMessageInjected(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)
	for i := range times {
		go func(i int) {
			defer wg.Done()
			v := strconv.Itoa(i)
			if val, _ := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", v})).ToMessage(); val.string() != v {
				t.Errorf("out of order response, expected %v, got %v", v, val.string())
			}
		}(i)
	}
	for range times {
		m, _ := mock.ReadMessage()
		mock.Expect().ReplyString(m.values()[1].string()).
			Reply(slicemsg('>', []RedisMessage{strmsg('+', "should be ignore")}))
	}
	wg.Wait()
}

func TestClientSideCaching(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	expectCSC := func(ttl int64, resp string) {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a").
			Expect("GET", "a").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: ttl},
				strmsg('+', resp),
			}))
	}
	invalidateCSC := func(keys RedisMessage) {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				keys,
			},
		))
	}

	go func() {
		expectCSC(-1, "1")
	}()
	// single flight
	miss := uint64(0)
	hits := uint64(0)
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)
	for range times {
		go func() {
			defer wg.Done()
			v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).ToMessage()
			if v.string() != "1" {
				t.Errorf("unexpected cached result, expected %v, got %v", "1", v.string())
			}
			if v.IsCacheHit() {
				atomic.AddUint64(&hits, 1)
			} else {
				atomic.AddUint64(&miss, 1)
			}
		}()
	}
	wg.Wait()

	if v := atomic.LoadUint64(&miss); v != 1 {
		t.Fatalf("unexpected cache miss count %v", v)
	}

	if v := atomic.LoadUint64(&hits); v != uint64(times-1) {
		t.Fatalf("unexpected cache hits count %v", v)
	}

	// cache invalidation
	invalidateCSC(slicemsg('*', []RedisMessage{strmsg('+', "a")}))
	go func() {
		expectCSC(-1, "2")
	}()

	for {
		if v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), time.Second).ToMessage(); v.string() == "2" {
			break
		}
		t.Logf("waiting for invalidating")
	}

	// cache flush invalidation
	invalidateCSC(RedisMessage{typ: '_'})
	go func() {
		expectCSC(-1, "3")
	}()

	for {
		if v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), time.Second).ToMessage(); v.string() == "3" {
			break
		}
		t.Logf("waiting for invalidating")
	}
}

func TestClientSideCachingBCAST(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{
		ClientTrackingOptions: []string{"PREFIX", "a", "BCAST"},
	})
	defer cancel()

	expectCSC := func(ttl int64, resp string) {
		mock.Expect("ECHO", "").
			Expect("MULTI").
			Expect("PTTL", "a").
			Expect("GET", "a").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: ttl},
				strmsg('+', resp),
			}))
	}
	invalidateCSC := func(keys RedisMessage) {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				keys,
			},
		))
	}

	go func() {
		expectCSC(-1, "1")
	}()
	// single flight
	miss := uint64(0)
	hits := uint64(0)
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)
	for range times {
		go func() {
			defer wg.Done()
			v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).ToMessage()
			if v.string() != "1" {
				t.Errorf("unexpected cached result, expected %v, got %v", "1", v.string())
			}
			if v.IsCacheHit() {
				atomic.AddUint64(&hits, 1)
			} else {
				atomic.AddUint64(&miss, 1)
			}
		}()
	}
	wg.Wait()

	if v := atomic.LoadUint64(&miss); v != 1 {
		t.Fatalf("unexpected cache miss count %v", v)
	}

	if v := atomic.LoadUint64(&hits); v != uint64(times-1) {
		t.Fatalf("unexpected cache hits count %v", v)
	}

	// cache invalidation
	invalidateCSC(slicemsg('*', []RedisMessage{strmsg('+', "a")}))
	go func() {
		expectCSC(-1, "2")
	}()

	for {
		if v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), time.Second).ToMessage(); v.string() == "2" {
			break
		}
		t.Logf("waiting for invalidating")
	}

	// cache flush invalidation
	invalidateCSC(RedisMessage{typ: '_'})
	go func() {
		expectCSC(-1, "3")
	}()

	for {
		if v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), time.Second).ToMessage(); v.string() == "3" {
			break
		}
		t.Logf("waiting for invalidating")
	}
}

func TestClientSideCachingOPTOUT(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{
		ClientTrackingOptions: []string{"OPTOUT"},
	})
	defer cancel()

	expectCSC := func(ttl int64, resp string) {
		mock.Expect("ECHO", "").
			Expect("MULTI").
			Expect("PTTL", "a").
			Expect("GET", "a").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: ttl},
				strmsg('+', resp),
			}))
	}
	invalidateCSC := func(keys RedisMessage) {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				keys,
			},
		))
	}

	go func() {
		expectCSC(-1, "1")
	}()
	// single flight
	miss := uint64(0)
	hits := uint64(0)
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)
	for range times {
		go func() {
			defer wg.Done()
			v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).ToMessage()
			if v.string() != "1" {
				t.Errorf("unexpected cached result, expected %v, got %v", "1", v.string())
			}
			if v.IsCacheHit() {
				atomic.AddUint64(&hits, 1)
			} else {
				atomic.AddUint64(&miss, 1)
			}
		}()
	}
	wg.Wait()

	if v := atomic.LoadUint64(&miss); v != 1 {
		t.Fatalf("unexpected cache miss count %v", v)
	}

	if v := atomic.LoadUint64(&hits); v != uint64(times-1) {
		t.Fatalf("unexpected cache hits count %v", v)
	}

	// cache invalidation
	invalidateCSC(slicemsg('*', []RedisMessage{strmsg('+', "a")}))
	go func() {
		expectCSC(-1, "2")
	}()

	for {
		if v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), time.Second).ToMessage(); v.string() == "2" {
			break
		}
		t.Logf("waiting for invalidating")
	}

	// cache flush invalidation
	invalidateCSC(RedisMessage{typ: '_'})
	go func() {
		expectCSC(-1, "3")
	}()

	for {
		if v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), time.Second).ToMessage(); v.string() == "3" {
			break
		}
		t.Logf("waiting for invalidating")
	}
}

func TestClientSideCachingExecAbort(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a1").
			Expect("GET", "a1").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(RedisMessage{typ: '_'})
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a2").
			Expect("GET", "a2").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyError("MOVED 0 127.0.0.1").
			ReplyError("MOVED 0 127.0.0.1").
			Reply(RedisMessage{typ: '_'})
	}()

	for i, key := range []string{"a1", "a2"} {
		v, err := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", key})), 10*time.Second).ToMessage()
		if i == 0 {
			if err != ErrDoCacheAborted {
				t.Errorf("unexpected err, got %v", err)
			}
		} else {
			if re, ok := err.(*RedisError); !ok {
				t.Errorf("unexpected err, got %v", err)
			} else if _, moved := re.IsMoved(); !moved {
				t.Errorf("unexpected err, got %v", err)
			}
		}
		if v.IsCacheHit() {
			t.Errorf("unexpected cache hit")
		}
		if v, entry := p.cache.Flight(key, "GET", time.Second, time.Now()); v.typ != 0 || entry != nil {
			t.Errorf("unexpected cache value and entry %v %v", v, entry)
		}
	}
}

func TestClientSideCachingWithNonRedisError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{})
	closeConn()

	v, err := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).ToMessage()
	if err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
		t.Errorf("unexpected err, got %v", err)
	}
	if v.IsCacheHit() {
		t.Errorf("unexpected cache hit")
	}
	if v, entry := p.cache.Flight("a", "GET", time.Second, time.Now()); v.typ != 0 || entry != nil {
		t.Errorf("unexpected cache value and entry %v %v", v, entry)
	}
}

func TestClientSideCachingMGet(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	invalidateCSC := func(keys RedisMessage) {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				keys,
			},
		))
	}

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a1").
			Expect("PTTL", "a2").
			Expect("PTTL", "a3").
			Expect("MGET", "a1", "a2", "a3").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 1000},
				{typ: ':', intlen: 2000},
				{typ: ':', intlen: 3000},
				slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 1},
					{typ: ':', intlen: 2},
					{typ: ':', intlen: 3},
				}),
			}))
	}()
	// single flight
	miss := uint64(0)
	hits := uint64(0)
	for range 2 {
		v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewMGetCompleted([]string{"MGET", "a1", "a2", "a3"})), 10*time.Second).ToMessage()
		arr, _ := v.ToArray()
		if len(arr) != 3 {
			t.Errorf("unexpected cached mget length, expected 3, got %v", len(arr))
		}
		for i, v := range arr {
			if v.intlen != int64(i+1) {
				t.Errorf("unexpected cached mget response, expected %v, got %v", i+1, v.intlen)
			}
		}
		if ttl := p.cache.(*lru).GetTTL("a1", "GET"); !roughly(ttl, time.Second) {
			t.Errorf("unexpected ttl %v", ttl)
		}
		if ttl := p.cache.(*lru).GetTTL("a2", "GET"); !roughly(ttl, time.Second*2) {
			t.Errorf("unexpected ttl %v", ttl)
		}
		if ttl := p.cache.(*lru).GetTTL("a3", "GET"); !roughly(ttl, time.Second*3) {
			t.Errorf("unexpected ttl %v", ttl)
		}
		if v.IsCacheHit() {
			atomic.AddUint64(&hits, 1)
		} else {
			atomic.AddUint64(&miss, 1)
		}
	}

	if v := atomic.LoadUint64(&miss); v != 1 {
		t.Fatalf("unexpected cache miss count %v", v)
	}

	if v := atomic.LoadUint64(&hits); v != uint64(1) {
		t.Fatalf("unexpected cache hits count %v", v)
	}

	// partial cache invalidation
	invalidateCSC(slicemsg('*', []RedisMessage{strmsg('+', "a1"), strmsg('+', "a3")}))
	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a1").
			Expect("PTTL", "a3").
			Expect("MGET", "a1", "a3").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 10000},
				{typ: ':', intlen: 30000},
				slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 10},
					{typ: ':', intlen: 30},
				}),
			}))
	}()

	for {
		if p.cache.(*lru).GetTTL("a1", "GET") == -2 && p.cache.(*lru).GetTTL("a3", "GET") == -2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewMGetCompleted([]string{"MGET", "a1", "a2", "a3"})), 10*time.Second).ToMessage()
	arr, _ := v.ToArray()
	if len(arr) != 3 {
		t.Errorf("unexpected cached mget length, expected 3, got %v", len(arr))
	}
	if arr[1].intlen != 2 {
		t.Errorf("unexpected cached mget response, expected %v, got %v", 2, arr[1].intlen)
	}
	if arr[0].intlen != 10 {
		t.Errorf("unexpected cached mget response, expected %v, got %v", 10, arr[0].intlen)
	}
	if arr[2].intlen != 30 {
		t.Errorf("unexpected cached mget response, expected %v, got %v", 30, arr[2].intlen)
	}
	if ttl := p.cache.(*lru).GetTTL("a1", "GET"); !roughly(ttl, time.Second*10) {
		t.Errorf("unexpected ttl %v", ttl)
	}
	if ttl := p.cache.(*lru).GetTTL("a2", "GET"); !roughly(ttl, time.Second*2) {
		t.Errorf("unexpected ttl %v", ttl)
	}
	if ttl := p.cache.(*lru).GetTTL("a3", "GET"); !roughly(ttl, time.Second*30) {
		t.Errorf("unexpected ttl %v", ttl)
	}
}

func TestClientSideCachingJSONMGet(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	// JSON.MGET single-key entries share the cache command of the equivalent
	// JSON.GET, which is length-prefixed since cache keys became unambiguous.
	jsonGetCmd := cmds.MGetCacheCmd(Cacheable(cmds.NewMGetCompleted([]string{"JSON.MGET", "a1", "$"})))
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	invalidateCSC := func(keys RedisMessage) {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				keys,
			},
		))
	}

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a1").
			Expect("PTTL", "a2").
			Expect("PTTL", "a3").
			Expect("JSON.MGET", "a1", "a2", "a3", "$").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 1000},
				{typ: ':', intlen: 2000},
				{typ: ':', intlen: 3000},
				slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 1},
					{typ: ':', intlen: 2},
					{typ: ':', intlen: 3},
				}),
			}))
	}()
	// single flight
	miss := uint64(0)
	hits := uint64(0)
	for range 2 {
		v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewMGetCompleted([]string{"JSON.MGET", "a1", "a2", "a3", "$"})), 10*time.Second).ToMessage()
		arr, _ := v.ToArray()
		if len(arr) != 3 {
			t.Errorf("unexpected cached mget length, expected 3, got %v", len(arr))
		}
		for i, v := range arr {
			if v.intlen != int64(i+1) {
				t.Errorf("unexpected cached mget response, expected %v, got %v", i+1, v.intlen)
			}
		}
		if ttl := p.cache.(*lru).GetTTL("a1", jsonGetCmd); !roughly(ttl, time.Second) {
			t.Errorf("unexpected ttl %v", ttl)
		}
		if ttl := p.cache.(*lru).GetTTL("a2", jsonGetCmd); !roughly(ttl, time.Second*2) {
			t.Errorf("unexpected ttl %v", ttl)
		}
		if ttl := p.cache.(*lru).GetTTL("a3", jsonGetCmd); !roughly(ttl, time.Second*3) {
			t.Errorf("unexpected ttl %v", ttl)
		}
		if v.IsCacheHit() {
			atomic.AddUint64(&hits, 1)
		} else {
			atomic.AddUint64(&miss, 1)
		}
	}

	if v := atomic.LoadUint64(&miss); v != 1 {
		t.Fatalf("unexpected cache miss count %v", v)
	}

	if v := atomic.LoadUint64(&hits); v != uint64(1) {
		t.Fatalf("unexpected cache hits count %v", v)
	}

	// partial cache invalidation
	invalidateCSC(slicemsg('*', []RedisMessage{strmsg('+', "a1"), strmsg('+', "a3")}))
	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a1").
			Expect("PTTL", "a3").
			Expect("JSON.MGET", "a1", "a3", "$").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 10000},
				{typ: ':', intlen: 30000},
				slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 10},
					{typ: ':', intlen: 30},
				}),
			}))
	}()

	for {
		if p.cache.(*lru).GetTTL("a1", jsonGetCmd) == -2 && p.cache.(*lru).GetTTL("a3", jsonGetCmd) == -2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewMGetCompleted([]string{"JSON.MGET", "a1", "a2", "a3", "$"})), 10*time.Second).ToMessage()
	arr, _ := v.ToArray()
	if len(arr) != 3 {
		t.Errorf("unexpected cached mget length, expected 3, got %v", len(arr))
	}
	if arr[1].intlen != 2 {
		t.Errorf("unexpected cached mget response, expected %v, got %v", 2, arr[1].intlen)
	}
	if arr[0].intlen != 10 {
		t.Errorf("unexpected cached mget response, expected %v, got %v", 10, arr[0].intlen)
	}
	if arr[2].intlen != 30 {
		t.Errorf("unexpected cached mget response, expected %v, got %v", 30, arr[2].intlen)
	}
	if ttl := p.cache.(*lru).GetTTL("a1", jsonGetCmd); !roughly(ttl, time.Second*10) {
		t.Errorf("unexpected ttl %v", ttl)
	}
	if ttl := p.cache.(*lru).GetTTL("a2", jsonGetCmd); !roughly(ttl, time.Second*2) {
		t.Errorf("unexpected ttl %v", ttl)
	}
	if ttl := p.cache.(*lru).GetTTL("a3", jsonGetCmd); !roughly(ttl, time.Second*30) {
		t.Errorf("unexpected ttl %v", ttl)
	}
}

func TestClientSideCachingExecAbortMGet(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a1").
			Expect("PTTL", "a2").
			Expect("MGET", "a1", "a2").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(RedisMessage{typ: '_'})
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "b1").
			Expect("PTTL", "b2").
			Expect("MGET", "b1", "b2").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyError("MOVED 0 127.0.0.1").
			Reply(RedisMessage{typ: '_'})
	}()

	for i, pair := range [][2]string{{"a1", "a2"}, {"b1", "b2"}} {
		v, err := p.DoCache(context.Background(), Cacheable(cmds.NewMGetCompleted([]string{"MGET", pair[0], pair[1]})), 10*time.Second).ToMessage()
		if i == 0 {
			if err != ErrDoCacheAborted {
				t.Errorf("unexpected err, got %v", err)
			}
		} else {
			if re, ok := err.(*RedisError); !ok {
				t.Errorf("unexpected err, got %v", err)
			} else if _, moved := re.IsMoved(); !moved {
				t.Errorf("unexpected err, got %v", err)
			}
		}
		if v.IsCacheHit() {
			t.Errorf("unexpected cache hit")
		}
		if v, entry := p.cache.Flight(pair[0], "GET", time.Second, time.Now()); v.typ != 0 || entry != nil {
			t.Errorf("unexpected cache value and entry %v %v", v, entry)
		}
		if v, entry := p.cache.Flight(pair[1], "GET", time.Second, time.Now()); v.typ != 0 || entry != nil {
			t.Errorf("unexpected cache value and entry %v %v", v, entry)
		}
	}
}

func TestClientSideCachingWithNonRedisErrorMGet(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{})
	closeConn()

	v, err := p.DoCache(context.Background(), Cacheable(cmds.NewMGetCompleted([]string{"MGET", "a1", "a2"})), 10*time.Second).ToMessage()
	if err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
		t.Errorf("unexpected err, got %v", err)
	}
	if v.IsCacheHit() {
		t.Errorf("unexpected cache hit")
	}
	if v, entry := p.cache.Flight("a1", "GET", time.Second, time.Now()); v.typ != 0 || entry != nil {
		t.Errorf("unexpected cache value and entry %v %v", v, entry)
	}
	if v, entry := p.cache.Flight("a2", "GET", time.Second, time.Now()); v.typ != 0 || entry != nil {
		t.Errorf("unexpected cache value and entry %v %v", v, entry)
	}
}

func TestClientSideCachingWithSideChannelMGet(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{})
	closeConn()

	p.cache.Flight("a1", "GET", 10*time.Second, time.Now())
	go func() {
		time.Sleep(100 * time.Millisecond)
		m := strmsg('+', "OK")
		m.setExpireAt(time.Now().Add(10 * time.Millisecond).UnixMilli())
		p.cache.Update("a1", "GET", m)
	}()

	v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewMGetCompleted([]string{"MGET", "a1"})), 10*time.Second).AsStrSlice()
	if v[0] != "OK" {
		t.Errorf("unexpected value, got %v", v)
	}
}

func TestClientSideCachingWithSideChannelErrorMGet(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{})
	closeConn()

	p.cache.Flight("a1", "GET", 10*time.Second, time.Now())
	go func() {
		time.Sleep(100 * time.Millisecond)
		p.cache.Cancel("a1", "GET", io.EOF)
	}()

	_, err := p.DoCache(context.Background(), Cacheable(cmds.NewMGetCompleted([]string{"MGET", "a1"})), 10*time.Second).ToMessage()
	if err != io.EOF {
		t.Errorf("unexpected err, got %v", err)
	}
}

func TestClientSideCachingDoMultiCacheMGet(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	defer func() {
		if !strings.Contains(recover().(string), panicmgetcsc) {
			t.Fatal("should panic")
		}
	}()
	p.DoMultiCache(context.Background(), []CacheableTTL{
		CT(Cacheable(cmds.NewMGetCompleted([]string{"MGET", "a1"})), time.Second*10),
	}...)
}

func TestClientSideCachingDoMultiCache(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	testfn := func(t *testing.T, option ClientOption) {
		p, mock, cancel, _ := setup(t, option)
		defer cancel()

		invalidateCSC := func(keys RedisMessage) {
			mock.Expect().Reply(slicemsg(
				'>',
				[]RedisMessage{
					strmsg('+', "invalidate"),
					keys,
				},
			))
		}

		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("MULTI").
				Expect("PTTL", "a1").
				Expect("GET", "a1").
				Expect("EXEC").
				Expect("CLIENT", "CACHING", "YES").
				Expect("MULTI").
				Expect("PTTL", "a2").
				Expect("GET", "a2").
				Expect("EXEC").
				Expect("CLIENT", "CACHING", "YES").
				Expect("MULTI").
				Expect("PTTL", "a3").
				Expect("GET", "a3").
				Expect("EXEC").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				Reply(slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 1000},
					{typ: ':', intlen: 1},
				})).
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				Reply(slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 2000},
					{typ: ':', intlen: 2},
				})).
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				Reply(slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 3000},
					{typ: ':', intlen: 3},
				}))
		}()
		// single flight
		miss := uint64(0)
		hits := uint64(0)
		for range 2 {
			arr := p.DoMultiCache(context.Background(), []CacheableTTL{
				CT(Cacheable(cmds.NewCompleted([]string{"GET", "a1"})), time.Second*10),
				CT(Cacheable(cmds.NewCompleted([]string{"GET", "a2"})), time.Second*10),
				CT(Cacheable(cmds.NewCompleted([]string{"GET", "a3"})), time.Second*10),
			}...).s
			if len(arr) != 3 {
				t.Errorf("unexpected cached mget length, expected 3, got %v", len(arr))
			}
			for i, v := range arr {
				if v.val.intlen != int64(i+1) {
					t.Errorf("unexpected cached mget response, expected %v, got %v", i+1, v.val.intlen)
				}
				if v.val.IsCacheHit() {
					atomic.AddUint64(&hits, 1)
				} else {
					atomic.AddUint64(&miss, 1)
				}
			}
			if ttl := time.Duration(arr[0].CachePTTL()) * time.Millisecond; !roughly(ttl, time.Second) {
				t.Errorf("unexpected ttl %v", ttl)
			}
			if ttl := time.Duration(arr[1].CachePTTL()) * time.Millisecond; !roughly(ttl, time.Second*2) {
				t.Errorf("unexpected ttl %v", ttl)
			}
			if ttl := time.Duration(arr[2].CachePTTL()) * time.Millisecond; !roughly(ttl, time.Second*3) {
				t.Errorf("unexpected ttl %v", ttl)
			}
		}

		if v := atomic.LoadUint64(&miss); v != 3 {
			t.Fatalf("unexpected cache miss count %v", v)
		}

		if v := atomic.LoadUint64(&hits); v != 3 {
			t.Fatalf("unexpected cache hits count %v", v)
		}

		// partial cache invalidation
		invalidateCSC(slicemsg('*', []RedisMessage{strmsg('+', "a1"), strmsg('+', "a3")}))
		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("MULTI").
				Expect("PTTL", "a1").
				Expect("GET", "a1").
				Expect("EXEC").
				Expect("CLIENT", "CACHING", "YES").
				Expect("MULTI").
				Expect("PTTL", "a3").
				Expect("GET", "a3").
				Expect("EXEC").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				Reply(slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 10000},
					{typ: ':', intlen: 10},
				})).
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				Reply(slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 30000},
					{typ: ':', intlen: 30},
				}))
		}()

		if cache, ok := p.cache.(*lru); ok {
			for {
				if cache.GetTTL("a1", "GET") == -2 && p.cache.(*lru).GetTTL("a3", "GET") == -2 {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		} else {
			time.Sleep(time.Second)
		}

		arr := p.DoMultiCache(context.Background(), []CacheableTTL{
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a1"})), time.Second*10),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a2"})), time.Second*10),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a3"})), time.Second*10),
		}...).s
		if len(arr) != 3 {
			t.Errorf("unexpected cached mget length, expected 3, got %v", len(arr))
		}
		if arr[1].val.intlen != 2 {
			t.Errorf("unexpected cached mget response, expected %v, got %v", 2, arr[1].val.intlen)
		}
		if arr[0].val.intlen != 10 {
			t.Errorf("unexpected cached mget response, expected %v, got %v", 10, arr[0].val.intlen)
		}
		if arr[2].val.intlen != 30 {
			t.Errorf("unexpected cached mget response, expected %v, got %v", 30, arr[2].val.intlen)
		}
		if ttl := time.Duration(arr[0].CachePTTL()) * time.Millisecond; !roughly(ttl, time.Second*10) {
			t.Errorf("unexpected ttl %v", ttl)
		}
		if ttl := time.Duration(arr[1].CachePTTL()) * time.Millisecond; !roughly(ttl, time.Second*2) {
			t.Errorf("unexpected ttl %v", ttl)
		}
		if ttl := time.Duration(arr[2].CachePTTL()) * time.Millisecond; !roughly(ttl, time.Second*30) {
			t.Errorf("unexpected ttl %v", ttl)
		}
	}
	t.Run("LRU", func(t *testing.T) {
		testfn(t, ClientOption{})
	})
	t.Run("Simple", func(t *testing.T) {
		testfn(t, ClientOption{
			NewCacheStoreFn: func(option CacheStoreOption) CacheStore {
				return NewSimpleCacheAdapter(&simple{store: map[string]RedisMessage{}})
			},
		})
	})
}

func TestClientSideCachingExecAbortDoMultiCache(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	testfn := func(t *testing.T, option ClientOption) {
		p, mock, cancel, _ := setup(t, option)
		defer cancel()

		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("MULTI").
				Expect("PTTL", "a1").
				Expect("GET", "a1").
				Expect("EXEC").
				Expect("CLIENT", "CACHING", "YES").
				Expect("MULTI").
				Expect("PTTL", "a2").
				Expect("GET", "a2").
				Expect("EXEC").
				Expect("CLIENT", "CACHING", "YES").
				Expect("MULTI").
				Expect("PTTL", "a3").
				Expect("GET", "a3").
				Expect("EXEC").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				Reply(slicemsg('*', []RedisMessage{
					{typ: ':', intlen: 1000},
					{typ: ':', intlen: 1},
				})).
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				Reply(RedisMessage{typ: '_'}).
				ReplyString("OK").
				ReplyString("OK").
				ReplyString("OK").
				ReplyError("MOVED 0 127.0.0.1").
				Reply(RedisMessage{typ: '_'})
		}()

		arr := p.DoMultiCache(context.Background(), []CacheableTTL{
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a1"})), time.Second*10),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a2"})), time.Second*10),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a3"})), time.Second*10),
		}...).s
		for i, resp := range arr {
			v, err := resp.ToMessage()
			if i == 0 {
				if v.intlen != 1 {
					t.Errorf("unexpected cached response, expected %v, got %v", 1, v.intlen)
				}
			} else if i == 1 {
				if err != ErrDoCacheAborted {
					t.Errorf("unexpected err, got %v", err)
				}
				if v.IsCacheHit() {
					t.Errorf("unexpected cache hit")
				}
			} else if i == 2 {
				if re, ok := err.(*RedisError); !ok {
					t.Errorf("unexpected err, got %v", err)
				} else if _, moved := re.IsMoved(); !moved {
					t.Errorf("unexpected err, got %v", err)
				}
				if v.IsCacheHit() {
					t.Errorf("unexpected cache hit")
				}
			}
		}
		if v, entry := p.cache.Flight("a1", "GET", time.Second, time.Now()); v.intlen != 1 {
			t.Errorf("unexpected cache value and entry %v %v", v.intlen, entry)
		}
		if ttl := time.Duration(arr[0].CachePTTL()) * time.Millisecond; !roughly(ttl, time.Second) {
			t.Errorf("unexpected ttl %v", ttl)
		}
		if v, entry := p.cache.Flight("a2", "GET", time.Second, time.Now()); v.typ != 0 || entry != nil {
			t.Errorf("unexpected cache value and entry %v %v", v, entry)
		}
	}
	t.Run("LRU", func(t *testing.T) {
		testfn(t, ClientOption{})
	})
	t.Run("Simple", func(t *testing.T) {
		testfn(t, ClientOption{
			NewCacheStoreFn: func(option CacheStoreOption) CacheStore {
				return NewSimpleCacheAdapter(&simple{store: map[string]RedisMessage{}})
			},
		})
	})
}

func TestClientSideCachingWithNonRedisErrorDoMultiCache(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	testfn := func(t *testing.T, option ClientOption) {
		p, _, _, closeConn := setup(t, option)
		closeConn()

		arr := p.DoMultiCache(context.Background(), []CacheableTTL{
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a1"})), time.Second*10),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a2"})), time.Second*10),
		}...).s
		for _, resp := range arr {
			v, err := resp.ToMessage()
			if err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
				t.Errorf("unexpected err, got %v", err)
			}
			if v.IsCacheHit() {
				t.Errorf("unexpected cache hit")
			}
		}
		if v, entry := p.cache.Flight("a1", "GET", time.Second, time.Now()); v.typ != 0 || entry != nil {
			t.Errorf("unexpected cache value and entry %v %v", v, entry)
		}
		if v, entry := p.cache.Flight("a2", "GET", time.Second, time.Now()); v.typ != 0 || entry != nil {
			t.Errorf("unexpected cache value and entry %v %v", v, entry)
		}
	}
	t.Run("LRU", func(t *testing.T) {
		testfn(t, ClientOption{})
	})
	t.Run("Simple", func(t *testing.T) {
		testfn(t, ClientOption{
			NewCacheStoreFn: func(option CacheStoreOption) CacheStore {
				return NewSimpleCacheAdapter(&simple{store: map[string]RedisMessage{}})
			},
		})
	})
}

func TestClientSideCachingWithSideChannelDoMultiCache(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	testfn := func(t *testing.T, option ClientOption) {
		p, _, _, closeConn := setup(t, option)
		closeConn()

		p.cache.Flight("a1", "GET", 10*time.Second, time.Now())
		go func() {
			time.Sleep(100 * time.Millisecond)
			m := strmsg('+', "OK")
			m.setExpireAt(time.Now().Add(10 * time.Millisecond).UnixMilli())
			p.cache.Update("a1", "GET", m)
		}()

		arr := p.DoMultiCache(context.Background(), []CacheableTTL{
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a1"})), time.Second*10),
		}...).s
		if arr[0].val.string() != "OK" {
			t.Errorf("unexpected value, got %v", arr[0].val.string())
		}
	}
	t.Run("LRU", func(t *testing.T) {
		testfn(t, ClientOption{})
	})
	t.Run("Simple", func(t *testing.T) {
		testfn(t, ClientOption{
			NewCacheStoreFn: func(option CacheStoreOption) CacheStore {
				return NewSimpleCacheAdapter(&simple{store: map[string]RedisMessage{}})
			},
		})
	})
}

func TestClientSideCachingWithSideChannelErrorDoMultiCache(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	testfn := func(t *testing.T, option ClientOption) {
		p, _, _, closeConn := setup(t, option)
		closeConn()
		p.cache.Flight("a1", "GET", 10*time.Second, time.Now())
		go func() {
			time.Sleep(100 * time.Millisecond)
			p.cache.Cancel("a1", "GET", io.EOF)
		}()

		arr := p.DoMultiCache(context.Background(), []CacheableTTL{
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a1"})), time.Second*10),
		}...).s
		if arr[0].err != io.EOF {
			t.Errorf("unexpected err, got %v", arr[0].err)
		}
	}
	t.Run("LRU", func(t *testing.T) {
		testfn(t, ClientOption{})
	})
	t.Run("Simple", func(t *testing.T) {
		testfn(t, ClientOption{
			NewCacheStoreFn: func(option CacheStoreOption) CacheStore {
				return NewSimpleCacheAdapter(&simple{store: map[string]RedisMessage{}})
			},
		})
	})
}

func TestClientSideCachingMissCacheTTL(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	testfn := func(t *testing.T, option ClientOption) {
		t.Run("DoCache GET", func(t *testing.T) {
			p, mock, cancel, _ := setup(t, option)
			defer cancel()
			expectCSC := func(pttl int64, key string) {
				mock.Expect("CLIENT", "CACHING", "YES").
					Expect("MULTI").
					Expect("PTTL", key).
					Expect("GET", key).
					Expect("EXEC").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					Reply(slicemsg('*', []RedisMessage{
						{typ: ':', intlen: pttl},
						strmsg('+', key),
					}))
			}
			go func() {
				expectCSC(-1, "a")
				expectCSC(1000, "b")
				expectCSC(20000, "c")
			}()
			v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).ToMessage()
			if ttl := v.CacheTTL(); ttl != 10 {
				t.Errorf("unexpected cached ttl, expected %v, got %v", 10, ttl)
			}
			v, _ = p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "b"})), 10*time.Second).ToMessage()
			if ttl := v.CacheTTL(); ttl != 1 {
				t.Errorf("unexpected cached ttl, expected %v, got %v", 1, ttl)
			}
			v, _ = p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "c"})), 10*time.Second).ToMessage()
			if ttl := v.CacheTTL(); ttl != 10 {
				t.Errorf("unexpected cached ttl, expected %v, got %v", 10, ttl)
			}
		})
		t.Run("DoCache MGET", func(t *testing.T) {
			p, mock, cancel, _ := setup(t, option)
			defer cancel()
			go func() {
				mock.Expect("CLIENT", "CACHING", "YES").
					Expect("MULTI").
					Expect("PTTL", "a").
					Expect("PTTL", "b").
					Expect("PTTL", "c").
					Expect("MGET", "a", "b", "c").
					Expect("EXEC").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					Reply(slicemsg('*', []RedisMessage{
						{typ: ':', intlen: -1},
						{typ: ':', intlen: 1000},
						{typ: ':', intlen: 20000},
						slicemsg('*', []RedisMessage{
							strmsg('+', "a"),
							strmsg('+', "b"),
							strmsg('+', "c"),
						}),
					}))
			}()
			v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewMGetCompleted([]string{"MGET", "a", "b", "c"})), 10*time.Second).ToArray()
			if ttl := v[0].CacheTTL(); ttl != 10 {
				t.Errorf("unexpected cached ttl, expected %v, got %v", 10, ttl)
			}
			if ttl := v[1].CacheTTL(); ttl != 1 {
				t.Errorf("unexpected cached ttl, expected %v, got %v", 1, ttl)
			}
			if ttl := v[2].CacheTTL(); ttl != 10 {
				t.Errorf("unexpected cached ttl, expected %v, got %v", 10, ttl)
			}
		})
		t.Run("DoMultiCache", func(t *testing.T) {
			p, mock, cancel, _ := setup(t, option)
			defer cancel()
			go func() {
				mock.Expect("CLIENT", "CACHING", "YES").
					Expect("MULTI").
					Expect("PTTL", "a1").
					Expect("GET", "a1").
					Expect("EXEC").
					Expect("CLIENT", "CACHING", "YES").
					Expect("MULTI").
					Expect("PTTL", "a2").
					Expect("GET", "a2").
					Expect("EXEC").
					Expect("CLIENT", "CACHING", "YES").
					Expect("MULTI").
					Expect("PTTL", "a3").
					Expect("GET", "a3").
					Expect("EXEC").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					Reply(slicemsg('*', []RedisMessage{
						{typ: ':', intlen: -1},
						{typ: ':', intlen: 1},
					})).
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					Reply(slicemsg('*', []RedisMessage{
						{typ: ':', intlen: 1000},
						{typ: ':', intlen: 2},
					})).
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					ReplyString("OK").
					Reply(slicemsg('*', []RedisMessage{
						{typ: ':', intlen: 20000},
						{typ: ':', intlen: 3},
					}))
			}()
			arr := p.DoMultiCache(context.Background(), []CacheableTTL{
				CT(Cacheable(cmds.NewCompleted([]string{"GET", "a1"})), time.Second*10),
				CT(Cacheable(cmds.NewCompleted([]string{"GET", "a2"})), time.Second*10),
				CT(Cacheable(cmds.NewCompleted([]string{"GET", "a3"})), time.Second*10),
			}...).s
			if ttl := arr[0].CacheTTL(); ttl != 10 {
				t.Errorf("unexpected cached ttl, expected %v, got %v", 10, ttl)
			}
			if ttl := arr[1].CacheTTL(); ttl != 1 {
				t.Errorf("unexpected cached ttl, expected %v, got %v", 1, ttl)
			}
			if ttl := arr[2].CacheTTL(); ttl != 10 {
				t.Errorf("unexpected cached ttl, expected %v, got %v", 10, ttl)
			}
		})
	}
	t.Run("LRU", func(t *testing.T) {
		testfn(t, ClientOption{})
	})
	t.Run("Simple", func(t *testing.T) {
		testfn(t, ClientOption{
			NewCacheStoreFn: func(option CacheStoreOption) CacheStore {
				return NewSimpleCacheAdapter(&simple{store: map[string]RedisMessage{}})
			},
		})
	})
}

// https://github.com/redis/redis/issues/8935
func TestClientSideCachingRedis6InvalidationBug1(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	expectCSC := func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a").
			Expect("GET", "a").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				slicemsg(
					'>',
					[]RedisMessage{
						strmsg('+', "invalidate"),
						slicemsg('*', []RedisMessage{strmsg('+', "a")}),
					},
				),
				{typ: ':', intlen: -2},
			})).Reply(RedisMessage{typ: '_'})
	}

	go func() {
		expectCSC()
	}()
	// single flight
	miss := uint64(0)
	hits := uint64(0)
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)
	for range times {
		go func() {
			defer wg.Done()
			v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).ToMessage()
			if v.typ != '_' {
				t.Errorf("unexpected cached result, expected null, got %v", v.string())
			}
			if v.IsCacheHit() {
				atomic.AddUint64(&hits, 1)
			} else {
				atomic.AddUint64(&miss, 1)
			}
		}()
	}
	wg.Wait()

	if v := atomic.LoadUint64(&miss); v != 1 {
		t.Fatalf("unexpected cache miss count %v", v)
	}

	if v := atomic.LoadUint64(&hits); v != uint64(times-1) {
		t.Fatalf("unexpected cache hits count %v", v)
	}
}

// https://github.com/redis/redis/issues/8935
func TestClientSideCachingRedis6InvalidationBug2(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	expectCSC := func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a").
			Expect("GET", "a").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: -2},
				slicemsg(
					'>',
					[]RedisMessage{
						strmsg('+', "invalidate"),
						slicemsg('*', []RedisMessage{strmsg('+', "a")}),
					},
				),
			})).Reply(RedisMessage{typ: '_'})
	}

	go func() {
		expectCSC()
	}()
	// single flight
	miss := uint64(0)
	hits := uint64(0)
	times := 2000
	wg := sync.WaitGroup{}
	wg.Add(times)
	for range times {
		go func() {
			defer wg.Done()
			v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).ToMessage()
			if v.typ != '_' {
				t.Errorf("unexpected cached result, expected null, got %v", v.string())
			}
			if v.IsCacheHit() {
				atomic.AddUint64(&hits, 1)
			} else {
				atomic.AddUint64(&miss, 1)
			}
		}()
	}
	wg.Wait()

	if v := atomic.LoadUint64(&miss); v != 1 {
		t.Fatalf("unexpected cache miss count %v", v)
	}

	if v := atomic.LoadUint64(&hits); v != uint64(times-1) {
		t.Fatalf("unexpected cache hits count %v", v)
	}
}

// https://github.com/redis/redis/issues/8935
func TestClientSideCachingRedis6InvalidationBugErr(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})

	expectCSC := func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a").
			Expect("GET", "a").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: -2},
				slicemsg(
					'>',
					[]RedisMessage{
						strmsg('+', "invalidate"),
						slicemsg('*', []RedisMessage{strmsg('+', "a")}),
					},
				),
			}))
	}

	go func() {
		expectCSC()
		closeConn()
	}()

	err := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).Error()
	if err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
		t.Errorf("unexpected err %v", err)
	}
}

func TestDisableClientSideCaching(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{DisableCache: true})
	defer cancel()
	p.background()

	go func() {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				slicemsg('*', []RedisMessage{strmsg('+', "a")}),
			},
		))
		mock.Expect("GET", "a").ReplyString("1").
			Expect("GET", "b").
			Expect("GET", "c").
			ReplyString("2").
			ReplyString("3")
	}()

	v, _ := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).ToMessage()
	if v.string() != "1" {
		t.Errorf("unexpected cached result, expected %v, got %v", "1", v.string())
	}

	vs := p.DoMultiCache(context.Background(),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "b"})), 10*time.Second),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "c"})), 10*time.Second)).s
	if vs[0].val.string() != "2" {
		t.Errorf("unexpected cached result, expected %v, got %v", "1", v.string())
	}
	if vs[1].val.string() != "3" {
		t.Errorf("unexpected cached result, expected %v, got %v", "1", v.string())
	}
}

func TestOnInvalidations(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	ch := make(chan []RedisMessage)
	_, mock, cancel, _ := setup(t, ClientOption{
		OnInvalidations: func(messages []RedisMessage) {
			ch <- messages
		},
	})

	go func() {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				slicemsg('*', []RedisMessage{strmsg('+', "a")}),
			},
		))
	}()

	if messages := <-ch; messages[0].string() != "a" {
		t.Fatalf("unexpected invalidation %v", messages)
	}

	go func() {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				{typ: '_'},
			},
		))
	}()

	if messages := <-ch; messages != nil {
		t.Fatalf("unexpected invalidation %v", messages)
	}

	go cancel()

	if messages := <-ch; messages != nil {
		t.Fatalf("unexpected invalidation %v", messages)
	}
}

func TestOnInvalidationsViaHooks(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	ch := make(chan []RedisMessage)
	p, mock, cancel, _ := setup(t, ClientOption{})

	p.SetPubSubHooks(PubSubHooks{
		onInvalidations: func(messages []RedisMessage) {
			ch <- messages
		},
	})

	go func() {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				slicemsg('*', []RedisMessage{strmsg('+', "a")}),
			},
		))
	}()

	if messages := <-ch; messages[0].string() != "a" {
		t.Fatalf("unexpected invalidation %v", messages)
	}

	go func() {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				{typ: '_'},
			},
		))
	}()

	if messages := <-ch; messages != nil {
		t.Fatalf("unexpected invalidation %v", messages)
	}

	go cancel()

	if messages := <-ch; messages != nil {
		t.Fatalf("unexpected invalidation %v", messages)
	}
}

func TestSetOnInvalidationsPreservesExistingHooks(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	msgCh := make(chan PubSubMessage, 1)
	invCh := make(chan []RedisMessage, 1)
	p, mock, cancel, _ := setup(t, ClientOption{})

	p.SetPubSubHooks(PubSubHooks{
		OnMessage: func(m PubSubMessage) {
			msgCh <- m
		},
	})

	// SetOnInvalidations should preserve existing OnMessage
	p.SetPubSubHooks(func() PubSubHooks {
		hooks := p.GetPubSubHooks()
		hooks.onInvalidations = func(messages []RedisMessage) {
			invCh <- messages
		}
		return hooks
	}())

	// verify OnMessage still works
	go func() {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "message"),
				strmsg('+', "ch1"),
				strmsg('+', "hello"),
			},
		))
	}()

	if msg := <-msgCh; msg.Message != "hello" {
		t.Fatalf("unexpected message %v", msg)
	}

	// verify onInvalidations works
	go func() {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				slicemsg('*', []RedisMessage{strmsg('+', "b")}),
			},
		))
	}()

	if messages := <-invCh; messages[0].string() != "b" {
		t.Fatalf("unexpected invalidation %v", messages)
	}

	go cancel()
}

func TestSetOnInvalidationsNilPreservesOtherHooks(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	msgCh := make(chan PubSubMessage, 1)
	p, mock, cancel, _ := setup(t, ClientOption{})

	// set both OnMessage and onInvalidations
	p.SetPubSubHooks(PubSubHooks{
		OnMessage: func(m PubSubMessage) {
			msgCh <- m
		},
		onInvalidations: func(messages []RedisMessage) {},
	})

	// clear only onInvalidations
	p.SetPubSubHooks(func() PubSubHooks {
		hooks := p.GetPubSubHooks()
		hooks.onInvalidations = nil
		return hooks
	}())

	// verify OnMessage still works
	go func() {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "message"),
				strmsg('+', "ch1"),
				strmsg('+', "world"),
			},
		))
	}()

	if msg := <-msgCh; msg.Message != "world" {
		t.Fatalf("unexpected message %v", msg)
	}

	go cancel()
}

func TestSetOnInvalidationsNilResetsWhenNoOtherHooks(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	// set only onInvalidations
	p.SetPubSubHooks(PubSubHooks{
		onInvalidations: func(messages []RedisMessage) {},
	})

	// clear onInvalidations via GetPubSubHooks + nil
	hooks := p.GetPubSubHooks()
	hooks.onInvalidations = nil
	ch := p.SetPubSubHooks(hooks)

	// should return nil (reset), not an error channel
	if ch != nil {
		t.Fatalf("expected nil channel for zero hooks, got %v", ch)
	}
}

func TestConnLifetime(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())

	t.Run("Enabled ConnLifetime", func(t *testing.T) {
		p, _, _, closeConn := setup(t, ClientOption{
			ConnLifetime: 50 * time.Millisecond,
		})
		defer closeConn()

		if p.Error() != nil {
			t.Fatalf("unexpected error %v", p.Error())
		}
		time.Sleep(60 * time.Millisecond)
		if p.Error() != errConnExpired {
			t.Fatalf("unexpected error, expected: %v, got: %v", errConnExpired, p.Error())
		}
	})

	t.Run("Disabled ConnLifetime", func(t *testing.T) {
		p, _, _, closeConn := setup(t, ClientOption{})
		defer closeConn()

		time.Sleep(60 * time.Millisecond)
		if p.Error() != nil {
			t.Fatalf("unexpected error %v", p.Error())
		}
	})

	t.Run("StopTimer", func(t *testing.T) {
		p, _, _, closeConn := setup(t, ClientOption{
			ConnLifetime: 50 * time.Millisecond,
		})
		defer closeConn()

		p.StopTimer()
		time.Sleep(60 * time.Millisecond)
		if p.Error() != nil {
			t.Fatalf("unexpected error %v", p.Error())
		}
	})

	t.Run("ResetTimer", func(t *testing.T) {
		p, _, _, closeConn := setup(t, ClientOption{
			ConnLifetime: 50 * time.Millisecond,
		})
		defer closeConn()

		time.Sleep(20 * time.Millisecond)
		p.ResetTimer()
		time.Sleep(40 * time.Millisecond)
		if p.Error() != nil {
			t.Fatalf("unexpected error %v", p.Error())
		}
		time.Sleep(20 * time.Millisecond)
		if p.Error() != errConnExpired {
			t.Fatalf("unexpected error, expected: %v, got: %v", errConnExpired, p.Error())
		}
	})
}

func TestMultiHalfErr(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})

	expectCSC := func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a").
			Expect("GET", "a").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK")
	}

	go func() {
		expectCSC()
		closeConn()
	}()

	err := p.DoCache(context.Background(), Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second).Error()
	if err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
		t.Errorf("unexpected err %v", err)
	}
}

//gocyclo:ignore
func TestPubSub(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	builder := cmds.NewBuilder(cmds.NoSlot)
	t.Run("NoReply Commands In Do", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{})
		defer cancel()

		commands := []Completed{
			builder.Subscribe().Channel("a").Build(),
			builder.Psubscribe().Pattern("b").Build(),
			builder.Unsubscribe().Channel("c").Build(),
			builder.Punsubscribe().Pattern("d").Build(),
			builder.Ssubscribe().Channel("c").Build(),
			builder.Sunsubscribe().Channel("d").Build(),
		}

		go func() {
			for _, c := range commands {
				if c.IsUnsub() {
					mock.Expect(c.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(slicemsg('>', []RedisMessage{
						strmsg('+', strings.ToLower(c.Commands()[0])),
						strmsg('+', strings.ToLower(c.Commands()[1])),
					})).Reply(strmsg('+', "PONG"))
				} else {
					mock.Expect(c.Commands()...).Reply(slicemsg('>', []RedisMessage{
						strmsg('+', strings.ToLower(c.Commands()[0])),
						strmsg('+', strings.ToLower(c.Commands()[1])),
					}))
				}
				mock.Expect("GET", "k").ReplyString("v")
			}
		}()

		for _, c := range commands {
			p.Do(context.Background(), c)
			if v, _ := p.Do(context.Background(), builder.Get().Key("k").Build()).ToMessage(); v.string() != "v" {
				t.Fatalf("no-reply commands should not affect normal commands")
			}
		}
	})

	t.Run("NoReply Commands In DoMulti", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{})
		defer cancel()

		commands := []Completed{
			builder.Subscribe().Channel("a").Build(),
			builder.Psubscribe().Pattern("b").Build(),
			builder.Unsubscribe().Channel("c").Build(),
			builder.Punsubscribe().Pattern("d").Build(),
		}

		go func() {
			for _, c := range commands {
				if c.IsUnsub() {
					mock.Expect(c.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(slicemsg('>', []RedisMessage{
						strmsg('+', strings.ToLower(c.Commands()[0])),
						strmsg('+', strings.ToLower(c.Commands()[1])),
					})).Reply(strmsg('+', "PONG"))
				} else {
					mock.Expect(c.Commands()...).Reply(slicemsg('>', []RedisMessage{
						strmsg('+', strings.ToLower(c.Commands()[0])),
						strmsg('+', strings.ToLower(c.Commands()[1])),
					}))
				}
			}
			mock.Expect("GET", "k").ReplyString("v")
		}()

		p.DoMulti(context.Background(), commands...)
		if v, _ := p.Do(context.Background(), builder.Get().Key("k").Build()).ToMessage(); v.string() != "v" {
			t.Fatalf("no-reply commands should not affect normal commands")
		}
	})

	t.Run("PubSub Subscribe RedisMessage", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		activate := builder.Subscribe().Channel("1").Build()
		deactivate := builder.Unsubscribe().Channel("1").Build()
		go func() {
			mock.Expect(activate.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "subscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 1},
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "message"),
					strmsg('+', "1"),
					strmsg('+', "2"),
				}),
			)
			mock.Expect(deactivate.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "unsubscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 0},
				}),
			).Reply(strmsg('+', "PONG"))
		}()

		confirms := make(chan PubSubSubscription, 2)
		ctx = WithOnSubscriptionHook(ctx, func(s PubSubSubscription) { confirms <- s })
		if err := p.Receive(ctx, activate, func(msg PubSubMessage) {
			if msg.Channel == "1" && msg.Message == "2" {
				if err := p.Do(ctx, deactivate).Error(); err != nil {
					t.Fatalf("unexpected err %v", err)
				}
			}
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if s := <-confirms; s.Kind != "subscribe" || s.Channel != "1" {
			t.Fatalf("unexpected subscription %v", s)
		}
		if s := <-confirms; s.Kind != "unsubscribe" || s.Channel != "1" {
			t.Fatalf("unexpected subscription %v", s)
		}
		cancel()
	})

	t.Run("PubSub SSubscribe RedisMessage", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		activate := builder.Ssubscribe().Channel("1").Build()
		deactivate := builder.Sunsubscribe().Channel("1").Build()
		go func() {
			mock.Expect(activate.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "ssubscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 1},
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "smessage"),
					strmsg('+', "1"),
					strmsg('+', "2"),
				}),
			)
			mock.Expect(deactivate.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "sunsubscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 0},
				}),
			).Reply(strmsg('+', "PONG"))
		}()

		confirms := make(chan PubSubSubscription, 2)
		ctx = WithOnSubscriptionHook(ctx, func(s PubSubSubscription) { confirms <- s })
		if err := p.Receive(ctx, activate, func(msg PubSubMessage) {
			if msg.Channel == "1" && msg.Message == "2" {
				if err := p.Do(ctx, deactivate).Error(); err != nil {
					t.Fatalf("unexpected err %v", err)
				}
			}
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if s := <-confirms; s.Kind != "ssubscribe" || s.Channel != "1" {
			t.Fatalf("unexpected subscription %v", s)
		}
		if s := <-confirms; s.Kind != "sunsubscribe" || s.Channel != "1" {
			t.Fatalf("unexpected subscription %v", s)
		}
		cancel()
	})

	t.Run("PubSub PSubscribe RedisMessage", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		activate := builder.Psubscribe().Pattern("1").Build()
		deactivate := builder.Punsubscribe().Pattern("1").Build()
		go func() {
			mock.Expect(activate.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "psubscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 1},
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "pmessage"),
					strmsg('+', "1"),
					strmsg('+', "2"),
					strmsg('+', "3"),
				}),
			)
			mock.Expect(deactivate.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "punsubscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 0},
				}),
			).Reply(strmsg('+', "PONG"))
		}()

		confirms := make(chan PubSubSubscription, 2)
		ctx = WithOnSubscriptionHook(ctx, func(s PubSubSubscription) { confirms <- s })
		if err := p.Receive(ctx, activate, func(msg PubSubMessage) {
			if msg.Pattern == "1" && msg.Channel == "2" && msg.Message == "3" {
				if err := p.Do(ctx, deactivate).Error(); err != nil {
					t.Fatalf("unexpected err %v", err)
				}
			}
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if s := <-confirms; s.Kind != "psubscribe" || s.Channel != "1" {
			t.Fatalf("unexpected subscription %v", s)
		}
		if s := <-confirms; s.Kind != "punsubscribe" || s.Channel != "1" {
			t.Fatalf("unexpected subscription %v", s)
		}
		cancel()
	})

	t.Run("PubSub Wrong Command RedisMessage", func(t *testing.T) {
		p, _, cancel, _ := setup(t, ClientOption{})
		defer cancel()

		defer func() {
			if !strings.Contains(recover().(string), wrongreceive) {
				t.Fatal("Receive not panic as expected")
			}
		}()

		_ = p.Receive(context.Background(), builder.Get().Key("wrong").Build(), func(msg PubSubMessage) {})
	})

	t.Run("PubSub Subscribe fail", func(t *testing.T) {
		ctx := context.Background()
		p, _, _, closePipe := setup(t, ClientOption{})
		closePipe()

		if err := p.Receive(ctx, builder.Psubscribe().Pattern("1").Build(), func(msg PubSubMessage) {}); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("PubSub Subscribe context cancel", func(t *testing.T) {
		ctx, ctxCancel := context.WithCancel(context.Background())
		p, mock, cancel, _ := setup(t, ClientOption{})

		activate := builder.Subscribe().Channel("1").Build()
		go func() {
			mock.Expect(activate.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "subscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 1},
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "message"),
					strmsg('+', "1"),
					strmsg('+', "2"),
				}),
			)
		}()

		if err := p.Receive(ctx, activate, func(msg PubSubMessage) {
			if msg.Channel == "1" && msg.Message == "2" {
				ctxCancel()
			}
		}); !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected err %v", err)
		}

		cancel()
	})

	t.Run("PubSub Subscribe return hook", func(t *testing.T) {
		ctx, ctxCancel := context.WithCancel(context.Background())
		p, mock, cancel, _ := setup(t, ClientOption{})

		activate := builder.Subscribe().Channel("1").Build()
		deactivate := builder.Unsubscribe().Channel("1").Build()
		go func() {
			mock.Expect(activate.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "subscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 1},
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "message"),
					strmsg('+', "1"),
					strmsg('+', "2"),
				}),
			)
			mock.Expect(deactivate.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "unsubscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 0},
				}),
			).Reply(strmsg('+', "PONG"))
		}()

		hookCalled := false
		ctx = WithOnReceiveReturnHook(ctx, func(err error, client CommandClient) error {
			if errors.Is(err, context.Canceled) {
				hookCalled = true
				return client.Do(context.Background(), deactivate).Error()
			}
			return err
		})

		if err := p.Receive(ctx, activate, func(msg PubSubMessage) {
			if msg.Channel == "1" && msg.Message == "2" {
				ctxCancel()
			}
		}); err != nil {
			t.Fatalf("unexpected err %v", err)
		}

		if !hookCalled {
			t.Fatal("expected return hook to be called")
		}

		cancel()
	})

	t.Run("PubSub Subscribe Redis Error", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		commands := []Completed{
			builder.Subscribe().Channel("1").Build(),
			builder.Psubscribe().Pattern("1").Build(),
			builder.Ssubscribe().Channel("1").Build(),
			builder.Unsubscribe().Channel("1").Build(),
			builder.Punsubscribe().Pattern("1").Build(),
			builder.Sunsubscribe().Channel("1").Build(),
		}
		go func() {
			for _, cmd := range commands {
				if cmd.IsUnsub() {
					mock.Expect(cmd.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(strmsg('-', cmd.Commands()[0])).Reply(strmsg('+', "PONG"))
				} else {
					mock.Expect(cmd.Commands()...).Reply(strmsg('-', cmd.Commands()[0]))
				}
			}
		}()
		for _, cmd := range commands {
			if err := p.Do(ctx, cmd).Error(); err == nil || !strings.Contains(err.Error(), cmd.Commands()[0]) {
				t.Fatalf("unexpected err %v", err)
			}
		}

		cancel()
	})

	t.Run("PubSub Subscribe Response", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		commands := []Completed{
			builder.Subscribe().Channel("a", "b", "c").Build(),
			builder.Psubscribe().Pattern("a", "b", "c").Build(),
			builder.Ssubscribe().Channel("a", "b", "c").Build(),
			builder.Unsubscribe().Channel("a", "b", "c").Build(),
			builder.Punsubscribe().Pattern("a", "b", "c").Build(),
			builder.Sunsubscribe().Channel("a", "b", "c").Build(),
		}

		for i, cmd1 := range commands {
			cmd2 := builder.Get().Key(strconv.Itoa(i)).Build()
			go func() {
				if cmd1.IsUnsub() {
					mock.Expect(cmd1.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(
						slicemsg('>', []RedisMessage{
							strmsg('+', "unsubscribe"),
							strmsg('+', "a"),
							{typ: ':', intlen: 1},
						}),
						slicemsg('>', []RedisMessage{ // skip
							strmsg('+', "unsubscribe"),
							strmsg('+', "b"),
							{typ: ':', intlen: 1},
						}),
						slicemsg('>', []RedisMessage{ // skip
							strmsg('+', "unsubscribe"),
							strmsg('+', "c"),
							{typ: ':', intlen: 1},
						}),
					).Reply(strmsg('+', "PONG")).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				} else {
					mock.Expect(cmd1.Commands()...).Reply(
						slicemsg('>', []RedisMessage{
							strmsg('+', "subscribe"),
							strmsg('+', "a"),
							{typ: ':', intlen: 1},
						}),
						slicemsg('>', []RedisMessage{ // skip
							strmsg('+', "subscribe"),
							strmsg('+', "b"),
							{typ: ':', intlen: 1},
						}),
						slicemsg('>', []RedisMessage{ // skip
							strmsg('+', "subscribe"),
							strmsg('+', "c"),
							{typ: ':', intlen: 1},
						}),
					).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				}

			}()

			if err := p.Do(ctx, cmd1).Error(); err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			if v, err := p.Do(ctx, cmd2).ToString(); err != nil || v != strconv.Itoa(i) {
				t.Fatalf("unexpected val %v %v", v, err)
			}
		}
		cancel()
	})

	t.Run("PubSub Wildcard Unsubscribe Response", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		commands := []Completed{
			builder.Unsubscribe().Build(),
			builder.Punsubscribe().Build(),
			builder.Sunsubscribe().Build(),
		}

		replies := [][]RedisMessage{{
			slicemsg(
				'>',
				[]RedisMessage{
					strmsg('+', "unsubscribe"),
					{typ: '_'},
					{typ: ':', intlen: 0},
				},
			),
		}, {
			slicemsg(
				'>',
				[]RedisMessage{
					strmsg('+', "punsubscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 0},
				},
			),
		}, {
			slicemsg(
				'>',
				[]RedisMessage{
					strmsg('+', "sunsubscribe"),
					strmsg('+', "2"),
					{typ: ':', intlen: 0},
				},
			),
			slicemsg(
				'>',
				[]RedisMessage{
					strmsg('+', "sunsubscribe"),
					strmsg('+', "3"),
					{typ: ':', intlen: 0},
				},
			),
		}}

		for i, cmd1 := range commands {
			cmd2 := builder.Get().Key(strconv.Itoa(i)).Build()
			go func() {
				mock.Expect(cmd1.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(replies[i]...).Reply(strmsg('+', "PONG")).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
			}()

			if err := p.Do(ctx, cmd1).Error(); err != nil {
				t.Fatalf("unexpected err %v", err)
			}
			if v, err := p.Do(ctx, cmd2).ToString(); err != nil || v != strconv.Itoa(i) {
				t.Fatalf("unexpected val %v %v", v, err)
			}
		}
		cancel()
	})

	t.Run("PubSub Proactive UNSUBSCRIBE/PUNSUBSCRIBE/SUNSUBSCRIBE", func(t *testing.T) {
		for _, command := range []string{
			"unsubscribe",
			"punsubscribe",
			"sunsubscribe",
		} {
			t.Run(command, func(t *testing.T) {
				ctx := context.Background()
				p, mock, cancel, _ := setup(t, ClientOption{})

				commands := []Completed{
					builder.Sunsubscribe().Build(),
					builder.Ssubscribe().Channel("3").Build(),
				}

				replies := [][]RedisMessage{
					{
						slicemsg( // proactive unsubscribe before user unsubscribe
							'>',
							[]RedisMessage{
								strmsg('+', command),
								strmsg('+', "1"),
								{typ: ':', intlen: 0},
							},
						),
						slicemsg( // proactive unsubscribe before user unsubscribe
							'>',
							[]RedisMessage{
								strmsg('+', command),
								strmsg('+', "2"),
								{typ: ':', intlen: 0},
							},
						),
						slicemsg( // user unsubscribe
							'>',
							[]RedisMessage{
								strmsg('+', command),
								{typ: '_'},
								{typ: ':', intlen: 0},
							},
						),
						slicemsg( // proactive unsubscribe after user unsubscribe
							'>',
							[]RedisMessage{
								strmsg('+', command),
								{typ: '_'},
								{typ: ':', intlen: 0},
							},
						),
					},
					{
						slicemsg( // user ssubscribe
							'>',
							[]RedisMessage{
								strmsg('+', "ssubscribe"),
								strmsg('+', "3"),
								{typ: ':', intlen: 0},
							},
						),
						slicemsg( // proactive unsubscribe after user ssubscribe
							'>',
							[]RedisMessage{
								strmsg('+', command),
								strmsg('+', "3"),
								{typ: ':', intlen: 0},
							},
						),
					},
				}

				p.background()

				// proactive unsubscribe before other commands
				mock.Expect().Reply(slicemsg( // proactive unsubscribe before user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', command),
						strmsg('+', "0"),
						{typ: ':', intlen: 0},
					},
				))

				time.Sleep(time.Millisecond * 100)

				for i, cmd1 := range commands {
					cmd2 := builder.Get().Key(strconv.Itoa(i)).Build()
					go func() {
						if cmd1.IsUnsub() {
							mock.Expect(cmd1.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(replies[i]...).Reply(strmsg('+', "PONG")).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
						} else {
							mock.Expect(cmd1.Commands()...).Reply(replies[i]...).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
						}
					}()
					if err := p.Do(ctx, cmd1).Error(); err != nil {
						t.Fatalf("unexpected err %v", err)
					}
					if v, err := p.Do(ctx, cmd2).ToString(); err != nil || v != strconv.Itoa(i) {
						t.Fatalf("unexpected val %v %v", v, err)
					}
				}
				cancel()
			})
		}
	})

	t.Run("PubSub Proactive SUNSUBSCRIBE with Slot Migration", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		commands := []Completed{
			builder.Sunsubscribe().Channel("1").Build(),
			builder.Sunsubscribe().Channel("2").Build(),
			builder.Sunsubscribe().Channel("3").Build(),
			builder.Get().Key("mk").Build(),
		}

		replies := [][]RedisMessage{
			{
				slicemsg( // proactive unsubscribe before user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						strmsg('+', "a"),
						{typ: ':', intlen: 0},
					},
				),
				slicemsg( // proactive unsubscribe before user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						strmsg('+', "b"),
						{typ: ':', intlen: 0},
					},
				),
				strmsg( // user unsubscribe, but error
					'-',
					"MOVED 1111",
				),
			}, {
				strmsg( // user unsubscribe, but error
					'-',
					"MOVED 222",
				),
			}, {
				slicemsg( // user unsubscribe success
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						strmsg('+', "c"),
						{typ: ':', intlen: 0},
					},
				),
			}, {
				slicemsg( // proactive unsubscribe after user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						{typ: '_'},
						{typ: ':', intlen: 0},
					},
				),
				strmsg('+', "mk"),
			},
		}

		p.background()

		// proactive unsubscribe before other commands
		mock.Expect().Reply(slicemsg( // proactive unsubscribe before user unsubscribe
			'>',
			[]RedisMessage{
				strmsg('+', "sunsubscribe"),
				strmsg('+', "0"),
				{typ: ':', intlen: 0},
			},
		))

		time.Sleep(time.Millisecond * 100)

		for i, cmd1 := range commands {
			cmd2 := builder.Get().Key(strconv.Itoa(i)).Build()
			go func() {
				if cmd1.IsUnsub() {
					mock.Expect(cmd1.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(replies[i]...).Reply(strmsg('+', "PONG")).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				} else {
					mock.Expect(cmd1.Commands()...).Reply(replies[i]...).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				}
			}()
			if err := p.Do(ctx, cmd1).Error(); err != nil {
				if i < 2 && strings.HasPrefix(err.Error(), "MOVED") {
					// OK
				} else {
					t.Fatalf("unexpected err %v", err)
				}
			}
			if v, err := p.Do(ctx, cmd2).ToString(); err != nil || v != strconv.Itoa(i) {
				t.Fatalf("unexpected val %v %v", v, err)
			}
		}
		cancel()
	})

	t.Run("PubSub missing unsubReply", func(t *testing.T) {
		shouldPanic := func(push cmds.Completed) (pass bool) {
			defer func() { pass = isProtocolBug(recover()) }()

			p, mock, _, _ := setup(t, ClientOption{})
			atomic.StoreInt32(&p.state, 1)
			p.queue.PutOne(context.Background(), push)
			_, _, ch := p.queue.NextWriteCmd()
			go func() {
				mock.Expect().Reply(strmsg(
					'-', "MOVED",
				)).Reply(strmsg(
					'-', "MOVED",
				))
			}()
			go func() {
				<-ch
			}()
			p._backgroundRead()
			return
		}
		for _, push := range []cmds.Completed{
			builder.Sunsubscribe().Channel("ch1").Build(),
		} {
			if !shouldPanic(push) {
				t.Fatalf("should panic on protocolbug")
			}
		}
	})

	t.Run("PubSub missing unsubReply more", func(t *testing.T) {
		shouldPanic := func(push cmds.Completed) (pass bool) {
			defer func() { pass = isProtocolBug(recover()) }()

			p, mock, _, _ := setup(t, ClientOption{})
			atomic.StoreInt32(&p.state, 1)
			p.queue.PutOne(context.Background(), push)
			p.queue.PutOne(context.Background(), cmds.PingCmd)
			_, _, ch := p.queue.NextWriteCmd()
			_, _, _ = p.queue.NextWriteCmd()
			go func() {
				mock.Expect().Reply(strmsg(
					'-', "MOVED",
				)).Reply(strmsg(
					'-', "MOVED",
				))
			}()
			go func() {
				<-ch
			}()
			p._backgroundRead()
			return
		}
		for _, push := range []cmds.Completed{
			builder.Sunsubscribe().Channel("ch1").Build(),
		} {
			if !shouldPanic(push) {
				t.Fatalf("should panic on protocolbug")
			}
		}
	})

	t.Run("PubSub unsubReply failed because of NOPERM error from server", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		commands := []Completed{
			builder.Sunsubscribe().Channel("1").Build(),
			builder.Sunsubscribe().Channel("2").Build(),
			builder.Get().Key("mk").Build(),
		}

		replies := [][]RedisMessage{
			{
				slicemsg( // proactive unsubscribe before user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						strmsg('+', "a"),
						{typ: ':', intlen: 0},
					},
				),
				slicemsg( // proactive unsubscribe before user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						strmsg('+', "b"),
						{typ: ':', intlen: 0},
					},
				),
			}, {
				// empty
			}, {
				slicemsg( // proactive unsubscribe after user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						{typ: '_'},
						{typ: ':', intlen: 0},
					},
				),
				strmsg('+', "mk"),
			},
		}

		p.background()

		// proactive unsubscribe before other commands
		mock.Expect().Reply(slicemsg( // proactive unsubscribe before user unsubscribe
			'>',
			[]RedisMessage{
				strmsg('+', "sunsubscribe"),
				strmsg('+', "0"),
				{typ: ':', intlen: 0},
			},
		))

		time.Sleep(time.Millisecond * 100)

		for i, cmd1 := range commands {
			cmd2 := builder.Get().Key(strconv.Itoa(i)).Build()
			go func() {
				if cmd1.IsUnsub() {
					mock.Expect(cmd1.Commands()...).Expect(cmds.PingCmd.Commands()...).
						Reply(replies[i]...).
						Reply(strmsg( // failed unsubReply
							'-',
							"NOPERM User u has no permissions to run the 'ping' command",
						)).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				} else {
					mock.Expect(cmd1.Commands()...).Reply(replies[i]...).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				}
			}()
			if i == 2 {
				if v, err := p.Do(ctx, cmd1).ToString(); err != nil || v != "mk" {
					t.Fatalf("unexpected err %v", err)
				}
			} else {
				if err := p.Do(ctx, cmd1).Error(); err != nil {
					t.Fatalf("unexpected err %v", err)
				}
			}
			if v, err := p.Do(ctx, cmd2).ToString(); err != nil || v != strconv.Itoa(i) {
				t.Fatalf("unexpected val %v %v", v, err)
			}
		}
		cancel()
	})

	t.Run("PubSub unsubReply failed because of error LOADING from server", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		commands := []Completed{
			builder.Sunsubscribe().Channel("1").Build(),
			builder.Sunsubscribe().Channel("2").Build(),
			builder.Get().Key("mk").Build(),
		}

		replies := [][]RedisMessage{
			{
				slicemsg( // proactive unsubscribe before user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						strmsg('+', "a"),
						{typ: ':', intlen: 0},
					},
				),
				slicemsg( // proactive unsubscribe before user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						strmsg('+', "b"),
						{typ: ':', intlen: 0},
					},
				),
			}, {
				// empty
			}, {
				slicemsg( // proactive unsubscribe after user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						{typ: '_'},
						{typ: ':', intlen: 0},
					},
				),
				strmsg('+', "mk"),
			},
		}

		p.background()

		// proactive unsubscribe before other commands
		mock.Expect().Reply(slicemsg( // proactive unsubscribe before user unsubscribe
			'>',
			[]RedisMessage{
				strmsg('+', "sunsubscribe"),
				strmsg('+', "0"),
				{typ: ':', intlen: 0},
			},
		))

		time.Sleep(time.Millisecond * 100)

		for i, cmd1 := range commands {
			cmd2 := builder.Get().Key(strconv.Itoa(i)).Build()
			go func() {
				if cmd1.IsUnsub() {
					mock.Expect(cmd1.Commands()...).Expect(cmds.PingCmd.Commands()...).
						Reply(replies[i]...).
						Reply(strmsg( // failed unsubReply
							'-',
							"LOADING server is loading the dataset in memory",
						)).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				} else {
					mock.Expect(cmd1.Commands()...).Reply(replies[i]...).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				}
			}()
			if i == 2 {
				if v, err := p.Do(ctx, cmd1).ToString(); err != nil || v != "mk" {
					t.Fatalf("unexpected err %v", err)
				}
			} else {
				if err := p.Do(ctx, cmd1).Error(); err != nil {
					t.Fatalf("unexpected err %v", err)
				}
			}
			if v, err := p.Do(ctx, cmd2).ToString(); err != nil || v != strconv.Itoa(i) {
				t.Fatalf("unexpected val %v %v", v, err)
			}
		}
		cancel()
	})

	t.Run("PubSub unsubReply failed because of error BUSY from server", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		commands := []Completed{
			builder.Sunsubscribe().Channel("1").Build(),
			builder.Sunsubscribe().Channel("2").Build(),
			builder.Get().Key("mk").Build(),
		}

		replies := [][]RedisMessage{
			{
				slicemsg( // proactive unsubscribe before user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						strmsg('+', "a"),
						{typ: ':', intlen: 0},
					},
				),
				slicemsg( // proactive unsubscribe before user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						strmsg('+', "b"),
						{typ: ':', intlen: 0},
					},
				),
			}, {
				// empty
			}, {
				slicemsg( // proactive unsubscribe after user unsubscribe
					'>',
					[]RedisMessage{
						strmsg('+', "sunsubscribe"),
						{typ: '_'},
						{typ: ':', intlen: 0},
					},
				),
				strmsg('+', "mk"),
			},
		}

		p.background()

		// proactive unsubscribe before other commands
		mock.Expect().Reply(slicemsg( // proactive unsubscribe before user unsubscribe
			'>',
			[]RedisMessage{
				strmsg('+', "sunsubscribe"),
				strmsg('+', "0"),
				{typ: ':', intlen: 0},
			},
		))

		time.Sleep(time.Millisecond * 100)

		for i, cmd1 := range commands {
			cmd2 := builder.Get().Key(strconv.Itoa(i)).Build()
			go func() {
				if cmd1.IsUnsub() {
					mock.Expect(cmd1.Commands()...).Expect(cmds.PingCmd.Commands()...).
						Reply(replies[i]...).
						Reply(strmsg( // failed unsubReply
							'-',
							"BUSY",
						)).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				} else {
					mock.Expect(cmd1.Commands()...).Reply(replies[i]...).Expect(cmd2.Commands()...).ReplyString(strconv.Itoa(i))
				}
			}()
			if i == 2 {
				if v, err := p.Do(ctx, cmd1).ToString(); err != nil || v != "mk" {
					t.Fatalf("unexpected err %v", err)
				}
			} else {
				if err := p.Do(ctx, cmd1).Error(); err != nil {
					t.Fatalf("unexpected err %v", err)
				}
			}
			if v, err := p.Do(ctx, cmd2).ToString(); err != nil || v != strconv.Itoa(i) {
				t.Fatalf("unexpected val %v %v", v, err)
			}
		}
		cancel()
	})

	t.Run("PubSub Unexpected Subscribe", func(t *testing.T) {
		shouldPanic := func(push string) (pass bool) {
			defer func() { pass = isProtocolBug(recover()) }()

			p, mock, _, _ := setup(t, ClientOption{})
			atomic.StoreInt32(&p.state, 1)
			p.queue.PutOne(context.Background(), builder.Get().Key("a").Build())
			p.queue.NextWriteCmd()
			go func() {
				mock.Expect().Reply(slicemsg(
					'>', []RedisMessage{
						strmsg('+', push),
						strmsg('+', ""),
					},
				))
			}()
			p._backgroundRead()
			return
		}
		for _, push := range []string{
			"subscribe",
			"psubscribe",
			"ssubscribe",
		} {
			if !shouldPanic(push) {
				t.Fatalf("should panic on protocolbug")
			}
		}
	})

	t.Run("PubSub MULTI/EXEC Subscribe", func(t *testing.T) {
		shouldPanic := func(cmd Completed) (pass bool) {
			defer func() { pass = recover() == multiexecsub }()

			p, mock, _, _ := setup(t, ClientOption{})
			atomic.StoreInt32(&p.state, 1)
			p.queue.PutOne(context.Background(), cmd)
			p.queue.NextWriteCmd()
			go func() {
				mock.Expect().Reply(strmsg('+', "QUEUED"))
			}()
			p._backgroundRead()
			return
		}
		for _, push := range []Completed{
			builder.Subscribe().Channel("ch1").Build(),
			builder.Psubscribe().Pattern("ch1").Build(),
			builder.Ssubscribe().Channel("ch1").Build(),
			builder.Unsubscribe().Channel("ch1").Build(),
			builder.Punsubscribe().Pattern("ch1").Build(),
			builder.Sunsubscribe().Channel("ch1").Build(),
		} {
			if !shouldPanic(push) {
				t.Fatalf("should panic on protocolbug")
			}
		}
	})

	t.Run("PubSub blocking mixed", func(t *testing.T) {
		p, _, cancel, _ := setup(t, ClientOption{})
		defer cancel()

		commands := []Completed{
			builder.Subscribe().Channel("a").Build(),
			builder.Psubscribe().Pattern("b").Build(),
			builder.Blpop().Key("c").Timeout(0).Build(),
		}
		for _, resp := range p.DoMulti(context.Background(), commands...).s {
			if e := resp.Error(); e != ErrBlockingPubSubMixed {
				t.Fatalf("unexpected err %v", e)
			}
		}
	})

	t.Run("RESP2 pubsub mixed", func(t *testing.T) {
		p, _, cancel, _ := setup(t, ClientOption{})
		p.version = 5
		defer cancel()

		commands := []Completed{
			builder.Subscribe().Channel("a").Build(),
			builder.Psubscribe().Pattern("b").Build(),
			builder.Get().Key("c").Build(),
		}
		for _, resp := range p.DoMulti(context.Background(), commands...).s {
			if e := resp.Error(); e != ErrRESP2PubSubMixed {
				t.Fatalf("unexpected err %v", e)
			}
		}
	})

	t.Run("RESP2 pubsub connect error", func(t *testing.T) {
		p, _, cancel, _ := setup(t, ClientOption{})
		p.version = 5
		e := errors.New("any")
		p.r2p = &r2p{
			f: func(_ context.Context) (p *pipe, err error) {
				return nil, e
			},
		}
		defer cancel()

		if err := p.Receive(context.Background(), builder.Subscribe().Channel("a").Build(), nil); err != e {
			t.Fatalf("unexpected err %v", err)
		}

		if err := p.Do(context.Background(), builder.Subscribe().Channel("a").Build()).Error(); err != e {
			t.Fatalf("unexpected err %v", err)
		}

		if err := p.DoMulti(context.Background(), builder.Subscribe().Channel("a").Build()).s[0].Error(); err != e {
			t.Fatalf("unexpected err %v", err)
		}
	})
}

//gocyclo:ignore
func TestPubSubHooks(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	builder := cmds.NewBuilder(cmds.NoSlot)

	t.Run("Empty Hooks", func(t *testing.T) {
		p, _, cancel, _ := setup(t, ClientOption{})
		defer cancel()
		if ch := p.SetPubSubHooks(PubSubHooks{}); ch != nil {
			t.Fatalf("unexpected ch %v", ch)
		}
	})

	t.Run("Close on error", func(t *testing.T) {
		p, _, cancel, closeConn := setup(t, ClientOption{})
		defer cancel()
		ch := p.SetPubSubHooks(PubSubHooks{
			OnMessage: func(m PubSubMessage) {},
		})
		closeConn()
		if err := <-ch; err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Fatalf("unexpected err %v", err)
		}
	})

	t.Run("Swap Hooks", func(t *testing.T) {
		p, _, cancel, _ := setup(t, ClientOption{})
		defer cancel()
		ch1 := p.SetPubSubHooks(PubSubHooks{
			OnMessage: func(m PubSubMessage) {},
		})
		ch2 := p.SetPubSubHooks(PubSubHooks{
			OnSubscription: func(s PubSubSubscription) {},
		})
		if err := <-ch1; err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		ch3 := p.SetPubSubHooks(PubSubHooks{})
		if err := <-ch2; err != nil {
			t.Fatalf("unexpected err %v", err)
		}
		if ch3 != nil {
			t.Fatalf("unexpected ch %v", ch3)
		}
	})

	t.Run("PubSubHooks OnSubscription", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		var s1, s2, u1, u2 bool

		ch := p.SetPubSubHooks(PubSubHooks{
			OnSubscription: func(s PubSubSubscription) {
				if s.Kind == "subscribe" && s.Channel == "1" && s.Count == 1 {
					s1 = true
				}
				if s.Kind == "psubscribe" && s.Channel == "2" && s.Count == 2 {
					s2 = true
				}
				if s.Kind == "unsubscribe" && s.Channel == "1" && s.Count == 1 {
					u1 = true
				}
				if s.Kind == "punsubscribe" && s.Channel == "2" && s.Count == 2 {
					u2 = true
				}
			},
		})

		activate1 := builder.Subscribe().Channel("1").Build()
		activate2 := builder.Psubscribe().Pattern("2").Build()
		deactivate1 := builder.Unsubscribe().Channel("1").Build()
		deactivate2 := builder.Punsubscribe().Pattern("2").Build()
		go func() {
			mock.Expect(activate1.Commands()...).Expect(activate2.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "subscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 1},
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "psubscribe"),
					strmsg('+', "2"),
					{typ: ':', intlen: 2},
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "message"),
					strmsg('+', "1"),
					strmsg('+', "11"),
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "pmessage"),
					strmsg('+', "2"),
					strmsg('+', "22"),
					strmsg('+', "222"),
				}),
			)
			mock.Expect(deactivate1.Commands()...).Expect(cmds.PingCmd.Commands()...).Expect(deactivate2.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "unsubscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 1},
				}),
				strmsg('+', "PONG"),
				slicemsg('>', []RedisMessage{
					strmsg('+', "punsubscribe"),
					strmsg('+', "2"),
					{typ: ':', intlen: 2},
				}),
				strmsg('+', "PONG"),
			)
			cancel()
		}()

		for _, r := range p.DoMulti(ctx, activate1, activate2).s {
			if err := r.Error(); err != nil {
				t.Fatalf("unexpected err %v", err)
			}
		}
		for _, r := range p.DoMulti(ctx, deactivate1, deactivate2).s {
			if err := r.Error(); err != nil {
				t.Fatalf("unexpected err %v", err)
			}
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected err %v", err)
		}
		if !s1 {
			t.Fatalf("unexpected s1")
		}
		if !s2 {
			t.Fatalf("unexpected s2")
		}
		if !u1 {
			t.Fatalf("unexpected u1")
		}
		if !u2 {
			t.Fatalf("unexpected u2")
		}
	})

	t.Run("PubSubHooks OnMessage", func(t *testing.T) {
		ctx := context.Background()
		p, mock, cancel, _ := setup(t, ClientOption{})

		var m1, m2 bool

		ch := p.SetPubSubHooks(PubSubHooks{
			OnMessage: func(m PubSubMessage) {
				if m.Channel == "1" && m.Message == "11" {
					m1 = true
				}
				if m.Pattern == "2" && m.Channel == "22" && m.Message == "222" {
					m2 = true
				}
			},
		})

		activate1 := builder.Subscribe().Channel("1").Build()
		activate2 := builder.Psubscribe().Pattern("2").Build()
		deactivate1 := builder.Unsubscribe().Channel("1").Build()
		deactivate2 := builder.Punsubscribe().Pattern("2").Build()
		go func() {
			mock.Expect(activate1.Commands()...).Expect(activate2.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "subscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 1},
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "psubscribe"),
					strmsg('+', "2"),
					{typ: ':', intlen: 2},
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "message"),
					strmsg('+', "1"),
					strmsg('+', "11"),
				}),
				slicemsg('>', []RedisMessage{
					strmsg('+', "pmessage"),
					strmsg('+', "2"),
					strmsg('+', "22"),
					strmsg('+', "222"),
				}),
			)
			mock.Expect(deactivate1.Commands()...).Expect(cmds.PingCmd.Commands()...).Expect(deactivate2.Commands()...).Expect(cmds.PingCmd.Commands()...).Reply(
				slicemsg('>', []RedisMessage{
					strmsg('+', "unsubscribe"),
					strmsg('+', "1"),
					{typ: ':', intlen: 1},
				}),
				strmsg('+', "PONG"),
				slicemsg('>', []RedisMessage{
					strmsg('+', "punsubscribe"),
					strmsg('+', "2"),
					{typ: ':', intlen: 2},
				}),
				strmsg('+', "PONG"),
			)
			cancel()
		}()

		for _, r := range p.DoMulti(ctx, activate1, activate2).s {
			if err := r.Error(); err != nil {
				t.Fatalf("unexpected err %v", err)
			}
		}
		for _, r := range p.DoMulti(ctx, deactivate1, deactivate2).s {
			if err := r.Error(); err != nil {
				t.Fatalf("unexpected err %v", err)
			}
		}
		if err := <-ch; err != ErrClosing {
			t.Fatalf("unexpected err %v", err)
		}
		if !m1 {
			t.Fatalf("unexpected m1")
		}
		if !m2 {
			t.Fatalf("unexpected m2")
		}
	})
}

func TestExitOnWriteError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{})

	closeConn()

	for range 2 {
		if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Errorf("unexpected cached result, expected io err, got %v", err)
		}
	}
}

func TestExitOnPubSubSubscribeWriteError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{})

	activate := cmds.NewBuilder(cmds.NoSlot).Subscribe().Channel("a").Build()

	count := int64(0)
	wg := sync.WaitGroup{}
	times := 2000
	wg.Add(times)
	for range times {
		go func() {
			defer wg.Done()
			atomic.AddInt64(&count, 1)
			if err := p.Do(context.Background(), activate).NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
				t.Errorf("unexpected result, expected io err, got %v", err)
			}
		}()
	}
	for atomic.LoadInt64(&count) < 1000 {
		runtime.Gosched()
	}
	closeConn()
	wg.Wait()
}

func TestExitOnWriteMultiError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{})

	closeConn()

	for range 2 {
		if err := p.DoMulti(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Errorf("unexpected result, expected io err, got %v", err)
		}
	}
}

func TestExitOnRingFullAndConnError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{
		RingScaleEachConn: 1,
	})
	p.background()

	// fill the ring
	for i := 0; i < len(p.queue.(*ring).store); i++ {
		go func() {
			if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).Error(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
				t.Errorf("unexpected result, expected io err, got %v", err)
			}
		}()
	}
	// let writer loop over the ring
	for i := 0; i < len(p.queue.(*ring).store); i++ {
		mock.Expect("GET", "a")
	}

	time.Sleep(time.Second) // make sure the writer is waiting for the next write
	closeConn()

	if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).Error(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
		t.Errorf("unexpected result, expected io err, got %v", err)
	}
}

func TestExitOnRingFullAndPingTimeout(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{
		RingScaleEachConn: 1,
		ConnWriteTimeout:  500 * time.Millisecond,
		Dialer:            net.Dialer{KeepAlive: 500 * time.Millisecond},
	})
	p.background()

	// fill the ring
	for i := 0; i < len(p.queue.(*ring).store); i++ {
		go func() {
			if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).Error(); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("unexpected result, expected context.DeadlineExceeded, got %v", err)
			}
		}()
	}
	// let writer loop over the ring
	for i := 0; i < len(p.queue.(*ring).store); i++ {
		mock.Expect("GET", "a")
	}

	if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).Error(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("unexpected result, expected context.DeadlineExceeded, got %v", err)
	}
}

func TestExitOnFlowBufferFullAndConnError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	queueTypeFromEnv = "flowbuffer"
	defer func() { queueTypeFromEnv = "" }()

	p, mock, _, closeConn := setup(t, ClientOption{
		RingScaleEachConn: 1,
	})
	p.background()

	// fill the buffer
	for range 2 {
		go func() {
			if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).Error(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
				t.Errorf("unexpected result, expected io err, got %v", err)
			}
		}()
	}
	// let writer loop over the buffer
	for range 2 {
		mock.Expect("GET", "a")
	}

	time.Sleep(time.Second) // make sure the writer is waiting for the next write
	closeConn()

	if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).Error(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
		t.Errorf("unexpected result, expected io err, got %v", err)
	}
}

func TestExitOnFlowBufferFullAndPingTimeout(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	queueTypeFromEnv = "flowbuffer"
	defer func() { queueTypeFromEnv = "" }()

	p, mock, _, _ := setup(t, ClientOption{
		RingScaleEachConn: 1,
		ConnWriteTimeout:  500 * time.Millisecond,
		Dialer:            net.Dialer{KeepAlive: 500 * time.Millisecond},
	})
	p.background()

	// fill the buffer
	for range 2 {
		go func() {
			if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).Error(); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("unexpected result, expected context.DeadlineExceeded, got %v", err)
			}
		}()
	}
	// let writer loop over the buffer
	for range 2 {
		mock.Expect("GET", "a")
	}

	if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).Error(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("unexpected result, expected context.DeadlineExceeded, got %v", err)
	}
}

func TestExitAllGoroutineOnWriteError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	conn, mock, _, closeConn := setup(t, ClientOption{})

	// start the background worker
	activate := cmds.NewBuilder(cmds.NoSlot).Subscribe().Channel("a").Build()
	go conn.Do(context.Background(), activate)
	mock.Expect(activate.Commands()...)

	closeConn()
	wg := sync.WaitGroup{}
	times := 2000
	wg.Add(times)
	for range times {
		go func() {
			defer wg.Done()
			if err := conn.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
				t.Errorf("unexpected result, expected io err, got %v", err)
			}
			if err := conn.DoMulti(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
				t.Errorf("unexpected result, expected io err, got %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestExitOnReadError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})

	go func() {
		mock.Expect("GET", "a")
		closeConn()
	}()

	for range 2 {
		if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Errorf("unexpected result, expected io err, got %v", err)
		}
	}
}

func TestExitOnReadMultiError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})

	go func() {
		mock.Expect("GET", "a")
		closeConn()
	}()

	for range 2 {
		if err := p.DoMulti(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Errorf("unexpected result, expected io err, got %v", err)
		}
	}
}

func TestExitAllGoroutineOnReadError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})

	go func() {
		mock.Expect("GET", "a")
		closeConn()
	}()

	wg := sync.WaitGroup{}
	times := 2000
	wg.Add(times)
	for range times {
		go func() {
			defer wg.Done()
			if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
				t.Errorf("unexpected result, expected io err, got %v", err)
			}
			if err := p.DoMulti(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
				t.Errorf("unexpected result, expected io err, got %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestCloseAndWaitPendingCMDs(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{})

	var (
		loop = 2000
		wg   sync.WaitGroup
	)

	wg.Add(loop)
	for range loop {
		go func() {
			defer wg.Done()
			if v, _ := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).ToMessage(); v.string() != "b" {
				t.Errorf("unexpected GET result %v", v.string())
			}
		}()
	}
	for i := range loop {
		r := mock.Expect("GET", "a")
		if i == loop-1 {
			go p.Close()
			time.Sleep(time.Second / 2)
		}
		r.ReplyString("b")
	}
	mock.Expect("PING").ReplyString("OK")
	mock.Close()
	wg.Wait()
}

func TestCloseWithGracefulPeriodExceeded(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{})
	go func() {
		p.Close()
	}()
	mock.Expect("PING")
	<-p.close
}

func TestCloseWithPipeliningAndGracefulPeriodExceeded(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{AlwaysPipelining: true})
	go func() {
		p.Close()
	}()
	mock.Expect("PING")
	<-p.close
}

func TestCloseWithConcurrentWaiter(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, cancel, _ := setup(t, ClientOption{})
	// A concurrent Close, or a Do that then sees the pipe stopping, has counted
	// itself as a waiter before this Close does. So this Close neither starts
	// the background worker nor can rely on a syncDo to start it.
	p.incrWaits()
	closed := make(chan struct{})
	go func() {
		p.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close hung without a background worker")
	}
	p.decrWaits()
	<-p.close
	cancel()
}

func TestAlreadyCanceledContext(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, close, closeConn := setup(t, ClientOption{})
	defer closeConn()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := p.Do(ctx, cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected err %v", err)
	}
	if err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected err %v", err)
	}

	cp := newPool(1, nil, 0, 0, nil)
	if s := p.DoStream(ctx, cp, cmds.NewCompleted([]string{"GET", "a"})); !errors.Is(s.Error(), context.Canceled) {
		t.Fatalf("unexpected err %v", s.Error())
	}
	if s := p.DoMultiStream(ctx, cp, cmds.NewCompleted([]string{"GET", "a"})); !errors.Is(s.Error(), context.Canceled) {
		t.Fatalf("unexpected err %v", s.Error())
	}

	ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-1*time.Second))
	cancel()

	if err := p.Do(ctx, cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	if err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	close()
}

func TestCancelContext_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, shutdown, _ := setup(t, ClientOption{})

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		mock.Expect("GET", "a")
		cancel()
		mock.Expect().ReplyString("OK")
	}()

	if err := p.Do(ctx, cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected err %v", err)
	}
	shutdown()
}

func TestCancelContext_DoStream(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, _ := setup(t, ClientOption{})

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond*50)
	defer cancel()

	cp := newPool(1, nil, 0, 0, nil)
	s := p.DoStream(ctx, cp, cmds.NewCompleted([]string{"GET", "a"}))
	if err := s.Error(); err != io.EOF && !strings.Contains(err.Error(), "i/o") {
		t.Fatalf("unexpected err %v", err)
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestWriteDeadlineIsShorterThanContextDeadline_DoStream(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, _ := setup(t, ClientOption{ConnWriteTimeout: 100 * time.Millisecond})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	cp := newPool(1, nil, 0, 0, nil)
	startTime := time.Now()
	s := p.DoStream(ctx, cp, cmds.NewCompleted([]string{"GET", "a"}))
	if err := s.Error(); err != io.EOF && !strings.Contains(err.Error(), "i/o") {
		t.Fatalf("unexpected err %v", err)
	}
	if time.Since(startTime) >= time.Second {
		t.Fatalf("unexpected time %v", time.Since(startTime))
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestWriteDeadlineIsNoShorterThanContextDeadline_DoStreamBlocked(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, _ := setup(t, ClientOption{ConnWriteTimeout: 5 * time.Millisecond})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	cp := newPool(1, nil, 0, 0, nil)
	startTime := time.Now()
	s := p.DoStream(ctx, cp, cmds.NewBlockingCompleted([]string{"BLPOP", "a"}))
	if err := s.Error(); err != io.EOF && !strings.Contains(err.Error(), "i/o") {
		t.Fatalf("unexpected err %v", err)
	}
	if time.Since(startTime) < 100*time.Millisecond {
		t.Fatalf("unexpected time %v", time.Since(startTime))
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestCancelContext_Do_Block(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, shutdown, _ := setup(t, ClientOption{})

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		mock.Expect("GET", "a")
		cancel()
		mock.Expect().ReplyString("OK")
	}()

	if err := p.Do(ctx, cmds.NewBlockingCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected err %v", err)
	}
	shutdown()
}

func TestCancelContext_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, shutdown, _ := setup(t, ClientOption{})

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		mock.Expect("GET", "a")
		cancel()
		mock.Expect().ReplyString("OK")
	}()

	if err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected err %v", err)
	}
	shutdown()
}

func TestCancelContext_DoMulti_Block(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, shutdown, _ := setup(t, ClientOption{})

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		mock.Expect("GET", "a")
		cancel()
		mock.Expect().ReplyString("OK")
	}()

	if err := p.DoMulti(ctx, cmds.NewBlockingCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected err %v", err)
	}
	shutdown()
}

func TestCancelContext_DoMultiStream(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, _ := setup(t, ClientOption{})

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond*50)
	defer cancel()

	cp := newPool(1, nil, 0, 0, nil)
	s := p.DoMultiStream(ctx, cp, cmds.NewCompleted([]string{"GET", "a"}))
	if err := s.Error(); err != io.EOF && !strings.Contains(err.Error(), "i/o") {
		t.Fatalf("unexpected err %v", err)
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestWriteDeadlineIsShorterThanContextDeadline_DoMultiStream(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, _ := setup(t, ClientOption{ConnWriteTimeout: 100 * time.Millisecond})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	cp := newPool(1, nil, 0, 0, nil)
	startTime := time.Now()
	s := p.DoMultiStream(ctx, cp, cmds.NewCompleted([]string{"GET", "a"}))
	if err := s.Error(); err != io.EOF && !strings.Contains(err.Error(), "i/o") {
		t.Fatalf("unexpected err %v", err)
	}
	if time.Since(startTime) >= time.Second {
		t.Fatalf("unexpected time %v", time.Since(startTime))
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestWriteDeadlineIsNoShorterThanContextDeadline_DoMultiStreamBlocked(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, _ := setup(t, ClientOption{ConnWriteTimeout: 5 * time.Millisecond})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	cp := newPool(1, nil, 0, 0, nil)
	startTime := time.Now()
	s := p.DoMultiStream(ctx, cp, cmds.NewBlockingCompleted([]string{"BLPOP", "a"}))
	if err := s.Error(); err != io.EOF && !strings.Contains(err.Error(), "i/o") {
		t.Fatalf("unexpected err %v", err)
	}
	if time.Since(startTime) < 100*time.Millisecond {
		t.Fatalf("unexpected time %v", time.Since(startTime))
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestForceClose_Do_Block(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{})

	go func() {
		mock.Expect("GET", "a")
		p.Close()
	}()

	if err := p.Do(context.Background(), cmds.NewBlockingCompleted([]string{"GET", "a"})).NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
		t.Fatalf("unexpected err %v", err)
	}
}

func TestTimeout_DoStream(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, _ := setup(t, ClientOption{ConnWriteTimeout: time.Millisecond * 30})

	cp := newPool(1, nil, 0, 0, nil)

	s := p.DoStream(context.Background(), cp, cmds.NewCompleted([]string{"GET", "a"}))
	if err := s.Error(); err != io.EOF && !strings.Contains(err.Error(), "i/o") {
		t.Fatalf("unexpected err %v", s.Error())
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestForceClose_DoStream_Block(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{ConnWriteTimeout: time.Second})

	go func() {
		mock.Expect("GET", "a")
		p.Close()
	}()

	cp := newPool(1, nil, 0, 0, nil)

	s := p.DoStream(context.Background(), cp, cmds.NewBlockingCompleted([]string{"GET", "a"}))
	if s.Error() != nil {
		t.Fatalf("unexpected err %v", s.Error())
	}
	buf := bytes.NewBuffer(nil)
	for s.HasNext() {
		n, err := s.WriteTo(buf)
		if err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Errorf("unexpected err %v\n", err)
		}
		if n != 0 {
			t.Errorf("unexpected n %v\n", n)
		}
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestForceClose_Do_Canceled_Block(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{})

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		mock.Expect("GET", "a")
		cancel()
		mock.Expect().ReplyString("OK")
	}()

	if err := p.Do(ctx, cmds.NewBlockingCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected err %v", err)
	}
	p.Close()
}

func TestForceClose_DoMulti_Block(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{})

	go func() {
		mock.Expect("GET", "a")
		p.Close()
	}()

	if err := p.DoMulti(context.Background(), cmds.NewBlockingCompleted([]string{"GET", "a"})).s[0].NonRedisError(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
		t.Fatalf("unexpected err %v", err)
	}
}

func TestTimeout_DoMultiStream(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, _ := setup(t, ClientOption{ConnWriteTimeout: time.Millisecond * 30})

	cp := newPool(1, nil, 0, 0, nil)

	s := p.DoMultiStream(context.Background(), cp, cmds.NewCompleted([]string{"GET", "a"}))
	if err := s.Error(); err != io.EOF && !strings.Contains(err.Error(), "i/o") {
		t.Fatalf("unexpected err %v", s.Error())
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestForceClose_DoMultiStream_Block(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{ConnWriteTimeout: time.Second})

	go func() {
		mock.Expect("GET", "a")
		p.Close()
	}()

	cp := newPool(1, nil, 0, 0, nil)

	s := p.DoMultiStream(context.Background(), cp, cmds.NewBlockingCompleted([]string{"GET", "a"}))
	if s.Error() != nil {
		t.Fatalf("unexpected err %v", s.Error())
	}
	buf := bytes.NewBuffer(nil)
	for s.HasNext() {
		n, err := s.WriteTo(buf)
		if err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Errorf("unexpected err %v\n", err)
		}
		if n != 0 {
			t.Errorf("unexpected n %v\n", n)
		}
	}
	if len(cp.list) != 0 {
		t.Fatalf("unexpected pool length %v", len(cp.list))
	}
}

func TestForceClose_DoMulti_Canceled_Block(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, _ := setup(t, ClientOption{})

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		mock.Expect("GET", "a")
		cancel()
		mock.Expect().ReplyString("OK")
	}()

	if err := p.DoMulti(ctx, cmds.NewBlockingCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected err %v", err)
	}
	p.Close()
}

func TestSyncModeSwitchingWithDeadlineExceed_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})
	defer closeConn()

	ctx, cancel := context.WithTimeout(context.Background(), time.Microsecond*100)
	defer cancel()

	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			if err := p.Do(ctx, cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("unexpected err %v", err)
			}
			wg.Done()
		}()
	}

	mock.Expect("GET", "a")
	time.Sleep(time.Second / 2)
	mock.Expect().ReplyString("OK")
	wg.Wait()
	p.Close()
}

func TestSyncModeSwitchingWithDeadlineExceed_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})
	defer closeConn()

	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond*100)
	defer cancel()

	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			if err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("unexpected err %v", err)
			}
			wg.Done()
		}()
	}

	mock.Expect("GET", "a")
	time.Sleep(time.Second / 2)
	mock.Expect().ReplyString("OK")
	wg.Wait()
	p.Close()
}

func TestOngoingDeadlineShortContextInSyncMode_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: 1 * time.Second})
	defer closeConn()

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(1*time.Second/2))
	defer cancel()

	if err := p.Do(ctx, cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	p.Close()
}

func TestOngoingDeadlineLongContextInSyncMode_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: 1 * time.Second / 4})
	defer closeConn()

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(1*time.Second/2))
	defer cancel()

	if err := p.Do(ctx, cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	p.Close()
}

func TestWriteDeadlineInSyncMode_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: 1 * time.Second / 2, Dialer: net.Dialer{KeepAlive: time.Second / 3}})
	defer closeConn()

	if err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	p.Close()
}

func TestWriteDeadlineIsShorterThanContextDeadlineInSyncMode_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: 100 * time.Millisecond, Dialer: net.Dialer{KeepAlive: time.Second}})
	defer closeConn()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	startTime := time.Now()
	if err := p.Do(ctx, cmds.NewCompleted([]string{"GET", "a"})).NonRedisError(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}

	if time.Since(startTime) >= time.Second {
		t.Fatalf("unexpected time %v", time.Since(startTime))
	}

	p.Close()
}

func TestWriteDeadlineIsNoShorterThanContextDeadlineInSyncMode_DoBlocked(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: 5 * time.Second, Dialer: net.Dialer{KeepAlive: time.Second}})
	defer closeConn()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	startTime := time.Now()
	if err := p.Do(ctx, cmds.NewBlockingCompleted([]string{"BLPOP", "a"})).NonRedisError(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}

	if time.Since(startTime) < 100*time.Millisecond {
		t.Fatalf("unexpected time %v", time.Since(startTime))
	}

	p.Close()
}

func TestBlockingDeadlineClosesPipeWithoutUnblockOnCancel_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, _, closeConn := setup(t, ClientOption{})
	defer closeConn()

	ctx, cancelCtx := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelCtx()

	go func() {
		mock.Expect("BLPOP", "a", "0")
	}()
	if err := p.Do(ctx, cmds.NewBlockingCompleted([]string{"BLPOP", "a", "0"})).NonRedisError(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	if err := p.Error(); err == nil {
		t.Fatalf("the pipe should be closed by the deadline of a blocking cmd without UnblockOnCancel()")
	}
	p.Close()
}

func TestBlockingDeadlineKeepsPipeForUnblock_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	ctx, cancelCtx := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelCtx()

	go func() {
		mock.Expect("BLPOP", "a", "0")
		<-ctx.Done()
		mock.Expect().Reply(RedisMessage{typ: '_'}) // replied by a CLIENT UNBLOCK from another conn
		mock.Expect("GET", "a").ReplyString("OK")
	}()
	if err := p.Do(ctx, cmds.NewBlockingCompleted([]string{"BLPOP", "a", "0"}).UnblockOnCancel()).NonRedisError(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	if err := p.Error(); err != nil {
		t.Fatalf("the pipe should not be closed by the deadline of a blocking cmd: %v", err)
	}
	if val, err := p.Do(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).ToString(); err != nil || val != "OK" {
		t.Fatalf("unexpected response %v %v", val, err)
	}
	for atomic.LoadInt32(&p.blcksig) != 0 {
		t.Log("wait for the blcksig to be released")
		time.Sleep(time.Millisecond * 10)
	}
}

func TestBlockingCancelReleasesBlcksig_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	ctx, cancelCtx := context.WithCancel(context.Background())
	defer cancelCtx()

	go func() {
		mock.Expect("BLPOP", "a", "0")
		cancelCtx()
	}()
	if err := p.Do(ctx, cmds.NewBlockingCompleted([]string{"BLPOP", "a", "0"})).NonRedisError(); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected err %v", err)
	}
	if v := atomic.LoadInt32(&p.blcksig); v != 1 {
		t.Fatalf("the blcksig should be held until the abandoned blocking cmd is replied, got %v", v)
	}
	mock.Expect().Reply(RedisMessage{typ: '_'})
	for atomic.LoadInt32(&p.blcksig) != 0 {
		t.Log("wait for the blcksig to be released")
		time.Sleep(time.Millisecond * 10)
	}
}

func TestOngoingDeadlineShortContextInSyncMode_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: time.Second})
	defer closeConn()

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(1*time.Second/2))
	defer cancel()

	if err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	p.Close()
}

func TestOngoingDeadlineLongContextInSyncMode_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: time.Second / 4})
	defer closeConn()

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(1*time.Second/2))
	defer cancel()

	if err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	p.Close()
}

func TestWriteDeadlineInSyncMode_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: time.Second / 2, Dialer: net.Dialer{KeepAlive: time.Second / 3}})
	defer closeConn()

	if err := p.DoMulti(context.Background(), cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}
	p.Close()
}

func TestWriteDeadlineIsShorterThanContextDeadlineInSyncMode_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: 100 * time.Millisecond, Dialer: net.Dialer{KeepAlive: time.Second}})
	defer closeConn()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	startTime := time.Now()
	if err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}

	if time.Since(startTime) >= time.Second {
		t.Fatalf("unexpected time %v", time.Since(startTime))
	}

	p.Close()
}

func TestWriteDeadlineIsNoShorterThanContextDeadlineInSyncMode_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: time.Second, Dialer: net.Dialer{KeepAlive: time.Second}})
	defer closeConn()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second/2)
	defer cancel()

	startTime := time.Now()
	if err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].NonRedisError(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}

	if time.Since(startTime) >= time.Second {
		t.Fatalf("unexpected time %v", time.Since(startTime))
	}

	p.Close()
}

func TestWriteDeadlineIsNoShorterThanContextDeadlineInSyncMode_DoMultiBlocked(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: 5 * time.Millisecond, Dialer: net.Dialer{KeepAlive: time.Second}})
	defer closeConn()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	startTime := time.Now()
	if err := p.DoMulti(ctx, cmds.NewBlockingCompleted([]string{"BLPOP", "a"})).s[0].NonRedisError(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected err %v", err)
	}

	if time.Since(startTime) < 100*time.Millisecond {
		t.Fatalf("unexpected time %v", time.Since(startTime))
	}

	p.Close()
}

func TestOngoingCancelContextInPipelineMode_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, close, closeConn := setup(t, ClientOption{})
	defer closeConn()

	p.background()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	canceled := int32(0)

	for range 5 {
		go func() {
			_, err := p.Do(ctx, cmds.NewCompleted([]string{"GET", "a"})).ToString()
			if errors.Is(err, context.Canceled) {
				atomic.AddInt32(&canceled, 1)
			} else {
				t.Errorf("unexpected err %v", err)
			}
		}()
	}

	for p.loadWaits() != 5 {
		t.Logf("wait p.waits to be 5 %v", p.loadWaits())
		time.Sleep(time.Millisecond * 100)
	}

	cancel()

	for atomic.LoadInt32(&canceled) != 5 {
		t.Logf("wait canceled count to be 5 %v", atomic.LoadInt32(&canceled))
		time.Sleep(time.Millisecond * 100)
	}
	// the rest command is still send
	for range 5 {
		mock.Expect("GET", "a").ReplyString("OK")
	}
	close()
}

func TestOngoingWriteTimeoutInPipelineMode_Do(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: time.Second / 2, Dialer: net.Dialer{KeepAlive: time.Second / 3}})
	defer closeConn()

	p.background()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	timeout := int32(0)

	for range 5 {
		go func() {
			_, err := p.Do(ctx, cmds.NewCompleted([]string{"GET", "a"})).ToString()
			if errors.Is(err, os.ErrDeadlineExceeded) {
				atomic.AddInt32(&timeout, 1)
			} else {
				t.Errorf("unexpected err %v", err)
			}
		}()
	}
	for p.loadWaits() != 5 {
		t.Logf("wait p.waits to be 5 %v", p.loadWaits())
		time.Sleep(time.Millisecond * 100)
	}
	for atomic.LoadInt32(&timeout) != 5 {
		t.Logf("wait timeout count to be 5 %v", atomic.LoadInt32(&timeout))
		time.Sleep(time.Millisecond * 100)
	}
	p.Close()
}

func TestOngoingCancelContextInPipelineMode_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, close, closeConn := setup(t, ClientOption{})
	defer closeConn()

	p.background()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	canceled := int32(0)

	for range 5 {
		go func() {
			_, err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].ToString()
			if errors.Is(err, context.Canceled) {
				atomic.AddInt32(&canceled, 1)
			} else {
				t.Errorf("unexpected err %v", err)
			}
		}()
	}

	for p.loadWaits() != 5 {
		t.Logf("wait p.waits to be 5 %v", p.loadWaits())
		time.Sleep(time.Millisecond * 100)
	}

	cancel()

	for atomic.LoadInt32(&canceled) != 5 {
		t.Logf("wait canceled count to be 5 %v", atomic.LoadInt32(&canceled))
		time.Sleep(time.Millisecond * 100)
	}
	// the rest command is still send
	for range 5 {
		mock.Expect("GET", "a").ReplyString("OK")
	}
	close()
}

func TestOngoingWriteTimeoutInPipelineMode_DoMulti(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, _, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: time.Second / 2, Dialer: net.Dialer{KeepAlive: time.Second / 3}})
	defer closeConn()

	p.background()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	timeout := int32(0)

	for range 5 {
		go func() {
			_, err := p.DoMulti(ctx, cmds.NewCompleted([]string{"GET", "a"})).s[0].ToString()
			if errors.Is(err, os.ErrDeadlineExceeded) {
				atomic.AddInt32(&timeout, 1)
			} else {
				t.Errorf("unexpected err %v", err)
			}
		}()
	}
	for p.loadWaits() != 5 {
		t.Logf("wait p.waits to be 5 %v", p.loadWaits())
		time.Sleep(time.Millisecond * 100)
	}
	for atomic.LoadInt32(&timeout) != 5 {
		t.Logf("wait timeout count to be 5 %v", atomic.LoadInt32(&timeout))
		time.Sleep(time.Millisecond * 100)
	}
	p.Close()
}

func TestPipe_CleanSubscriptions_6(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{ConnWriteTimeout: time.Second / 2, Dialer: net.Dialer{KeepAlive: time.Second / 3}})
	defer cancel()
	p.background()
	go func() {
		p.CleanSubscriptions()
	}()
	mock.Expect("UNSUBSCRIBE").Expect(cmds.PingCmd.Commands()...).Expect("PUNSUBSCRIBE").Expect(cmds.PingCmd.Commands()...).Expect("DISCARD").Reply(
		slicemsg('>', []RedisMessage{
			strmsg('+', "unsubscribe"),
			{typ: '_'},
			{typ: ':', intlen: 1},
		}),
		strmsg('+', "PONG"),
		slicemsg('>', []RedisMessage{
			strmsg('+', "punsubscribe"),
			{typ: '_'},
			{typ: ':', intlen: 2},
		}),
		strmsg('+', "PONG"),
		strmsg('+', "OK"),
	)
}

func TestPipe_CleanSubscriptions_Blocking(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{ConnWriteTimeout: time.Second / 2, Dialer: net.Dialer{KeepAlive: time.Second / 3}})
	defer cancel()
	p.background()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		mock.Expect("BLPOP")
		cancel()
	}()
	p.Do(ctx, cmds.NewBlockingCompleted([]string{"BLPOP"}))
	p.CleanSubscriptions()
	if p.Error() != ErrClosing {
		t.Fatal("unexpected error")
	}
}

func TestPipe_CleanSubscriptions_7(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{ConnWriteTimeout: time.Second / 2, Dialer: net.Dialer{KeepAlive: time.Second / 3}})
	p.version = 7
	defer cancel()
	p.background()
	go func() {
		p.CleanSubscriptions()
	}()
	mock.Expect("UNSUBSCRIBE").Expect(cmds.PingCmd.Commands()...).Expect("PUNSUBSCRIBE").Expect(cmds.PingCmd.Commands()...).Expect("SUNSUBSCRIBE").Expect(cmds.PingCmd.Commands()...).Expect("DISCARD").Reply(
		slicemsg('>', []RedisMessage{
			strmsg('+', "unsubscribe"),
			{typ: '_'},
			{typ: ':', intlen: 1},
		}),
		strmsg('+', "PONG"),
		slicemsg('>', []RedisMessage{
			strmsg('+', "punsubscribe"),
			{typ: '_'},
			{typ: ':', intlen: 2},
		}),
		strmsg('+', "PONG"),
		slicemsg('>', []RedisMessage{
			strmsg('+', "sunsubscribe"),
			{typ: '_'},
			{typ: ':', intlen: 3},
		}),
		strmsg('+', "PONG"),
		strmsg('+', "OK"),
	)
}

func TestPingOnConnError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("sync", func(t *testing.T) {
		p, mock, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: 3 * time.Second, Dialer: net.Dialer{KeepAlive: time.Second / 3}})
		mock.Expect("PING")
		closeConn()
		time.Sleep(time.Second / 2)
		p.Close()
		if err := p.Error(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Fatalf("unexpect err %v", err)
		}
	})
	t.Run("pipelining", func(t *testing.T) {
		p, mock, _, closeConn := setup(t, ClientOption{ConnWriteTimeout: 3 * time.Second, Dialer: net.Dialer{KeepAlive: time.Second / 3}})
		p.background()
		mock.Expect("PING")
		closeConn()
		time.Sleep(time.Second / 2)
		p.Close()
		if err := p.Error(); err != io.EOF && !strings.HasPrefix(err.Error(), "io:") {
			t.Fatalf("unexpect err %v", err)
		}
	})
}

//gocyclo:ignore
func TestBlockingCommandNoDeadline(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	// blocking command should not apply timeout
	timeout := 100 * time.Millisecond
	t.Run("sync do", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{ConnWriteTimeout: timeout})
		defer cancel()
		go func() {
			time.Sleep(2 * timeout)
			mock.Expect("BLOCK").ReplyString("OK")
		}()
		if val, err := p.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"})).ToString(); err != nil || val != "OK" {
			t.Fatalf("unexpect resp %v %v", err, val)
		}
	})
	t.Run("sync do multi", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{ConnWriteTimeout: timeout})
		defer cancel()
		go func() {
			time.Sleep(3 * timeout)
			mock.Expect("READ").ReplyString("READ").
				Expect("BLOCK").ReplyString("OK")
		}()
		if val, err := p.DoMulti(context.Background(),
			cmds.NewReadOnlyCompleted([]string{"READ"}),
			cmds.NewBlockingCompleted([]string{"BLOCK"})).s[1].ToString(); err != nil || val != "OK" {
			t.Fatalf("unexpect resp %v %v", err, val)
		}
	})
	t.Run("pipeline do - no ping", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{ConnWriteTimeout: timeout, Dialer: net.Dialer{KeepAlive: timeout}})
		defer cancel()
		p.background()
		go func() {
			time.Sleep(3 * timeout)
			mock.Expect("BLOCK").ReplyString("OK")
		}()
		if val, err := p.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"})).ToString(); err != nil || val != "OK" {
			t.Fatalf("unexpect resp %v %v", err, val)
		}
	})
	t.Run("pipeline do - ignore ping timeout", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{ConnWriteTimeout: timeout, Dialer: net.Dialer{KeepAlive: timeout}})
		defer cancel()
		p.background()
		wait := make(chan struct{})
		go func() {
			mock.Expect("PING")
			close(wait)
			time.Sleep(2 * timeout)
			mock.Expect("BLOCK").ReplyString("OK").ReplyString("OK")
		}()
		<-wait
		if val, err := p.Do(context.Background(), cmds.NewBlockingCompleted([]string{"BLOCK"})).ToString(); err != nil || val != "OK" {
			t.Fatalf("unexpect resp %v %v", err, val)
		}
	})
	t.Run("pipeline do multi - no ping", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{ConnWriteTimeout: timeout, Dialer: net.Dialer{KeepAlive: timeout}})
		defer cancel()
		p.background()
		go func() {
			time.Sleep(3 * timeout)
			mock.Expect("READ").ReplyString("READ").
				Expect("BLOCK").ReplyString("OK")
		}()
		if val, err := p.DoMulti(context.Background(),
			cmds.NewReadOnlyCompleted([]string{"READ"}),
			cmds.NewBlockingCompleted([]string{"BLOCK"})).s[1].ToString(); err != nil || val != "OK" {
			t.Fatalf("unexpect resp %v %v", err, val)
		}
	})
	t.Run("pipeline do multi - ignore ping timeout", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{ConnWriteTimeout: timeout, Dialer: net.Dialer{KeepAlive: timeout}})
		defer cancel()
		p.background()
		wait := make(chan struct{})
		go func() {
			mock.Expect("PING")
			close(wait)
			time.Sleep(2 * timeout)
			mock.Expect("READ").Expect("BLOCK").ReplyString("OK").ReplyString("READ").ReplyString("OK")
		}()
		<-wait
		if val, err := p.DoMulti(context.Background(),
			cmds.NewReadOnlyCompleted([]string{"READ"}),
			cmds.NewBlockingCompleted([]string{"BLOCK"})).s[1].ToString(); err != nil || val != "OK" {
			t.Fatalf("unexpect resp %v %v", err, val)
		}
	})
}

func TestDeadPipe(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	ctx := context.Background()
	if err := deadFn().Error(); err != ErrClosing {
		t.Fatalf("unexpected err %v", err)
	}
	if err := deadFn().Do(ctx, cmds.NewCompleted(nil)).Error(); err != ErrClosing {
		t.Fatalf("unexpected err %v", err)
	}
	if err := deadFn().DoMulti(ctx, cmds.NewCompleted(nil)).s[0].Error(); err != ErrClosing {
		t.Fatalf("unexpected err %v", err)
	}
	if err := deadFn().DoCache(ctx, Cacheable(cmds.NewCompleted(nil)), time.Second).Error(); err != ErrClosing {
		t.Fatalf("unexpected err %v", err)
	}
	if err := deadFn().Receive(ctx, cmds.NewCompleted(nil), func(message PubSubMessage) {}); err != ErrClosing {
		t.Fatalf("unexpected err %v", err)
	}
	if err := <-deadFn().SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != ErrClosing {
		t.Fatalf("unexpected err %v", err)
	}
}

func TestErrorPipe(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	ctx := context.Background()
	target := errors.New("any")
	if err := epipeFn(target).Error(); err != target {
		t.Fatalf("unexpected err %v", err)
	}
	if err := epipeFn(target).Do(ctx, cmds.NewCompleted(nil)).Error(); err != target {
		t.Fatalf("unexpected err %v", err)
	}
	if err := epipeFn(target).DoMulti(ctx, cmds.NewCompleted(nil)).s[0].Error(); err != target {
		t.Fatalf("unexpected err %v", err)
	}
	if err := epipeFn(target).DoCache(ctx, Cacheable(cmds.NewCompleted(nil)), time.Second).Error(); err != target {
		t.Fatalf("unexpected err %v", err)
	}
	if err := epipeFn(target).Receive(ctx, cmds.NewCompleted(nil), func(message PubSubMessage) {}); err != target {
		t.Fatalf("unexpected err %v", err)
	}
	if err := <-epipeFn(target).SetPubSubHooks(PubSubHooks{OnMessage: func(m PubSubMessage) {}}); err != target {
		t.Fatalf("unexpected err %v", err)
	}
}

func TestBackgroundPing(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	timeout := 100 * time.Millisecond
	t.Run("background ping", func(t *testing.T) {
		opt := ClientOption{ConnWriteTimeout: timeout,
			Dialer:                net.Dialer{KeepAlive: timeout},
			DisableAutoPipelining: true}
		p, mock, cancel, _ := setup(t, opt)
		defer cancel()
		time.Sleep(50 * time.Millisecond)
		prev := p.loadRecvs()

		for i := range 10 {
			atomic.AddInt32(&p.blcksig, 1) // block
			time.Sleep(timeout)
			atomic.AddInt32(&p.blcksig, -1) // unblock
			recv := p.loadRecvs()
			if prev != recv {
				t.Fatalf("round %d unexpect recv %v, need be equal to prev %v", i, recv, prev)
			}
		}

		go func() {
			for range 10 {
				mock.Expect("PING").ReplyString("OK")
			}
		}()
		for i := range 10 {
			time.Sleep(timeout)
			recv := p.loadRecvs()

			if prev == recv {
				t.Fatalf("round %d unexpect recv %v, need be different from prev %v", i, recv, prev)
			}
			prev = recv
		}
	})
}

func TestCloseHook(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	t.Run("normal close", func(t *testing.T) {
		var flag int32
		p, _, cancel, _ := setup(t, ClientOption{})
		p.SetOnCloseHook(func(error) {
			atomic.StoreInt32(&flag, 1)
		})
		cancel()
		if atomic.LoadInt32(&flag) != 1 {
			t.Fatalf("hook not be invoked")
		}
	})
	t.Run("disconnect", func(t *testing.T) {
		var flag int32
		p, _, _, closeConn := setup(t, ClientOption{})
		p.SetOnCloseHook(func(error) {
			atomic.StoreInt32(&flag, 1)
		})
		p.background()
		closeConn()
		for atomic.LoadInt32(&flag) != 1 {
			time.Sleep(time.Millisecond * 100)
			t.Log("wait close hook to be invoked")
		}
	})
}

func TestNoHelloRegex(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	tests := []struct {
		name  string
		resp  string
		match bool
	}{
		{
			name:  "lowercase hello",
			match: true,
			resp:  "unknown command hello",
		},
		{
			name:  "uppercase hello",
			match: true,
			resp:  "unknown command HELLO",
		},
		{
			name:  "not hello",
			match: false,
			resp:  "unknown command not hello",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if match := noHello.MatchString(tt.resp); match != tt.match {
				t.Fatalf("unexpected match %v", match)
			}
		})
	}
}

// TestPipe_BackgroundPing_NoDataRace tests that backgroundPing doesn't have data races
// when timer callbacks fire repeatedly. This is the simplest test to catch the race.
// This test will fail with -race if the data race exists in backgroundPing.
func TestPipe_BackgroundPing_NoDataRace(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("Skipping race detection test in short mode")
	}

	// Use the existing setup function with a short keep-alive interval
	option := ClientOption{
		ConnWriteTimeout: 100 * time.Millisecond,
	}
	option.Dialer.KeepAlive = 20 * time.Millisecond // Short interval for rapid timer firings

	p, mock, cancel, closeConn := setup(t, option)
	defer cancel()
	_ = closeConn
	_ = mock
	_ = p

	// Simply let the pipe exist with background ping active
	// The background ping timer will fire multiple times
	// If there's a race in the prev variable or timer access, -race will catch it
	time.Sleep(300 * time.Millisecond) // Let timer fire ~15 times

	// The race detector will report any concurrent access to 'prev' variable
}

// TestPipe_BackgroundPing_ConcurrentClients tests backgroundPing with multiple
// concurrent clients, each with their own background ping timers.
func TestPipe_BackgroundPing_ConcurrentClients(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("Skipping concurrent race test in short mode")
	}

	numClients := 10
	var wg sync.WaitGroup

	for i := range numClients {
		wg.Add(1)
		go func(clientID int) {
			defer wg.Done()

			// Use the existing setup function with a short keep-alive interval
			option := ClientOption{
				ConnWriteTimeout: 100 * time.Millisecond,
			}
			option.Dialer.KeepAlive = 30 * time.Millisecond

			_, _, cancel, _ := setup(t, option)
			defer cancel()

			// Let the pipe exist with background ping active
			time.Sleep(200 * time.Millisecond) // Let timer fire multiple times
		}(i)
	}

	wg.Wait()
}

// TestPipe_BackgroundPing_RapidConnectDisconnect reproduces the scenario
// where pipes are created and destroyed rapidly (like crash recovery).
func TestPipe_BackgroundPing_RapidConnectDisconnect(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("Skipping rapid connect/disconnect test in short mode")
	}

	for range 20 {
		// Use the existing setup function with a short keep-alive interval
		option := ClientOption{
			ConnWriteTimeout: 100 * time.Millisecond,
		}
		option.Dialer.KeepAlive = 40 * time.Millisecond

		p, _, cancel, _ := setup(t, option)

		// Brief operation period
		time.Sleep(50 * time.Millisecond)

		// Immediate close (like consumer crash)
		cancel()

		// Brief pause to let background goroutines settle
		time.Sleep(5 * time.Millisecond)

		_ = p
	}
}

// =============================================================================
// Cacheable.ToStaticTTL (no MULTI/PTTL/EXEC wrapper) — opt-in CSC tests.
// =============================================================================

func TestClientSideCachingStaticClientTTL(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	expectWire := func(resp string) {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("GET", "a").
			ReplyString("OK").
			ReplyString(resp)
	}
	invalidate := func(keys RedisMessage) {
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				keys,
			},
		))
	}

	ctx := context.Background()

	go func() { expectWire("1") }()

	miss := uint64(0)
	hits := uint64(0)
	times := 500
	wg := sync.WaitGroup{}
	wg.Add(times)
	for i := 0; i < times; i++ {
		go func() {
			defer wg.Done()
			v, _ := p.DoCache(ctx, Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), 10*time.Second).ToMessage()
			if v.string() != "1" {
				t.Errorf("unexpected cached result, expected %v, got %v", "1", v.string())
			}
			if v.IsCacheHit() {
				atomic.AddUint64(&hits, 1)
			} else {
				atomic.AddUint64(&miss, 1)
			}
		}()
	}
	wg.Wait()

	if v := atomic.LoadUint64(&miss); v != 1 {
		t.Fatalf("expected 1 cache miss, got %v", v)
	}
	if v := atomic.LoadUint64(&hits); v != uint64(times-1) {
		t.Fatalf("expected %v cache hits, got %v", times-1, v)
	}

	invalidate(slicemsg('*', []RedisMessage{strmsg('+', "a")}))
	go func() { expectWire("2") }()
	for {
		if v, _ := p.DoCache(ctx, Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), time.Second).ToMessage(); v.string() == "2" {
			break
		}
		t.Logf("waiting for invalidation to apply")
	}
}

func TestClientSideCachingStaticClientTTLDoMultiCache(t *testing.T) {
	t.Run("Hit", func(t *testing.T) {
		defer ShouldNotLeak(SetupLeakDetection())
		p, mock, cancel, _ := setup(t, ClientOption{})
		defer cancel()
		ctx := context.Background()

		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "a").
				Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "b").
				ReplyString("OK").
				ReplyString("av").
				ReplyString("OK").
				ReplyString("bv")
		}()

		results := p.DoMultiCache(ctx,
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "b"})).ToStaticTTL(), 10*time.Second),
		)
		for i, want := range []string{"av", "bv"} {
			v, err := results.s[i].ToMessage()
			if err != nil {
				t.Fatalf("unexpected err at %d: %v", i, err)
			}
			if v.string() != want {
				t.Fatalf("at %d: expected %q got %q", i, want, v.string())
			}
			if v.IsCacheHit() {
				t.Fatalf("at %d: first call must be a miss", i)
			}
		}

		results2 := p.DoMultiCache(ctx,
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "b"})).ToStaticTTL(), 10*time.Second),
		)
		for i, want := range []string{"av", "bv"} {
			v, _ := results2.s[i].ToMessage()
			if v.string() != want {
				t.Fatalf("hit at %d: expected %q got %q", i, want, v.string())
			}
			if !v.IsCacheHit() {
				t.Fatalf("at %d: second call must be a cache hit", i)
			}
		}
	})

	t.Run("PartialError", func(t *testing.T) {
		defer ShouldNotLeak(SetupLeakDetection())
		p, mock, cancel, _ := setup(t, ClientOption{})
		defer cancel()
		ctx := context.Background()

		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "a").
				Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "b").
				Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "c").
				ReplyString("OK").
				ReplyString("av").
				ReplyString("OK").
				ReplyError("WRONGTYPE Operation against a key holding the wrong kind of value").
				ReplyString("OK").
				ReplyString("cv")
		}()

		results := p.DoMultiCache(ctx,
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "b"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "c"})).ToStaticTTL(), 10*time.Second),
		)
		if v, _ := results.s[0].ToMessage(); v.string() != "av" {
			t.Fatalf("result[0]: expected av, got %q", v.string())
		}
		if err := results.s[1].Error(); err == nil {
			t.Fatalf("result[1]: expected WRONGTYPE error, got nil")
		}
		if v, _ := results.s[2].ToMessage(); v.string() != "cv" {
			t.Fatalf("result[2]: expected cv, got %q", v.string())
		}

		// Errored slot must have been cancelled (not left pending); a re-read must fire a fresh wire trip.
		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "b").
				ReplyString("OK").
				ReplyString("bv2")
		}()
		v, err := p.DoCache(ctx, Cacheable(cmds.NewCompleted([]string{"GET", "b"})).ToStaticTTL(), 10*time.Second).ToMessage()
		if err != nil {
			t.Fatalf("re-read after partial error: %v", err)
		}
		if v.string() != "bv2" {
			t.Fatalf("expected bv2 on re-read, got %q", v.string())
		}

		results2 := p.DoMultiCache(ctx,
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "c"})).ToStaticTTL(), 10*time.Second),
		)
		for i, want := range []string{"av", "cv"} {
			v, _ := results2.s[i].ToMessage()
			if v.string() != want || !v.IsCacheHit() {
				t.Fatalf("client-side cache hit[%d]: want %q hit=true, got %q hit=%v", i, want, v.string(), v.IsCacheHit())
			}
		}
	})

	t.Run("MixedHitMiss", func(t *testing.T) {
		defer ShouldNotLeak(SetupLeakDetection())
		p, mock, cancel, _ := setup(t, ClientOption{})
		defer cancel()
		ctx := context.Background()

		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "a").
				Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "c").
				ReplyString("OK").
				ReplyString("av").
				ReplyString("OK").
				ReplyString("cv")
		}()
		_ = p.DoMultiCache(ctx,
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "c"})).ToStaticTTL(), 10*time.Second),
		)

		// Now [a, b, c] — a and c hit the client-side cache; only b on the wire.
		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "b").
				ReplyString("OK").
				ReplyString("bv")
		}()
		results := p.DoMultiCache(ctx,
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "b"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "c"})).ToStaticTTL(), 10*time.Second),
		)
		for i, want := range []string{"av", "bv", "cv"} {
			v, _ := results.s[i].ToMessage()
			if v.string() != want {
				t.Fatalf("result[%d]: expected %q got %q", i, want, v.string())
			}
		}
		if v, _ := results.s[0].ToMessage(); !v.IsCacheHit() {
			t.Fatalf("result[0] (a) must be a client-side cache hit")
		}
		if v, _ := results.s[1].ToMessage(); v.IsCacheHit() {
			t.Fatalf("result[1] (b) must be initial miss")
		}
		if v, _ := results.s[2].ToMessage(); !v.IsCacheHit() {
			t.Fatalf("result[2] (c) must be a client-side cache hit")
		}
	})
}

// TestClientSideCachingStaticClientTTLDoMultiCacheWireUnchanged is the
// regression guard: without the ctx flag, DoMultiCache MUST still emit the
// standard [OPT_IN, MULTI, PTTL, cmd, EXEC] x N wire.
func TestClientSideCachingStaticClientTTLDoMultiCacheWireUnchanged(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "a").
			Expect("GET", "a").
			Expect("EXEC").
			Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "b").
			Expect("GET", "b").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("QUEUED").
			ReplyString("QUEUED").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 1000},
				strmsg('$', "av"),
			})).
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("QUEUED").
			ReplyString("QUEUED").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 1000},
				strmsg('$', "bv"),
			}))
	}()

	results := p.DoMultiCache(context.Background(),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "b"})), 10*time.Second),
	)
	for i, want := range []string{"av", "bv"} {
		v, _ := results.s[i].ToMessage()
		if v.string() != want || v.IsCacheHit() {
			t.Fatalf("result[%d]: want %q miss, got %q hit=%v", i, want, v.string(), v.IsCacheHit())
		}
	}

	results2 := p.DoMultiCache(context.Background(),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})), 10*time.Second),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "b"})), 10*time.Second),
	)
	for i, want := range []string{"av", "bv"} {
		v, _ := results2.s[i].ToMessage()
		if v.string() != want || !v.IsCacheHit() {
			t.Fatalf("hit[%d]: want %q hit=true, got %q hit=%v", i, want, v.string(), v.IsCacheHit())
		}
	}
}

// TestClientSideCachingStaticClientTTLInvalidation proves the invalidation
// race window is closed: a CLIENT TRACKING push that arrives right after a
// reply must purge the just-committed client-side cache entry.
func TestClientSideCachingStaticClientTTLInvalidation(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	ctx := context.Background()

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("GET", "k").
			ReplyString("OK").
			ReplyString("v1")
		mock.Expect().Reply(slicemsg(
			'>',
			[]RedisMessage{
				strmsg('+', "invalidate"),
				slicemsg('*', []RedisMessage{strmsg('+', "k")}),
			},
		))
	}()

	v, err := p.DoCache(ctx, Cacheable(cmds.NewCompleted([]string{"GET", "k"})).ToStaticTTL(), 10*time.Second).ToMessage()
	if err != nil || v.string() != "v1" {
		t.Fatalf("first read: %q / %v", v.string(), err)
	}

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("GET", "k").
			ReplyString("OK").
			ReplyString("v2")
	}()
	deadline := time.After(2 * time.Second)
	for {
		v, _ := p.DoCache(ctx, Cacheable(cmds.NewCompleted([]string{"GET", "k"})).ToStaticTTL(), 10*time.Second).ToMessage()
		if v.string() == "v2" {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("invalidation never applied; still reading %q", v.string())
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
}

// TestClientSideCachingStaticClientTTLNilReply verifies that a Redis nil
// reply (absent key) caches and serves from the client-side cache,
// identical to standard CSC.
func TestClientSideCachingStaticClientTTLNilReply(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	ctx := context.Background()

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("GET", "absent").
			ReplyString("OK").
			Reply(RedisMessage{typ: typeNull})
	}()
	_ = p.DoCache(ctx, Cacheable(cmds.NewCompleted([]string{"GET", "absent"})).ToStaticTTL(), 10*time.Second)

	ctx2, cancel2 := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel2()
	r2 := p.DoCache(ctx2, Cacheable(cmds.NewCompleted([]string{"GET", "absent"})).ToStaticTTL(), 10*time.Second)
	v2, err2 := r2.ToMessage()
	if err2 != nil && err2 != Nil {
		t.Fatalf("second DoCache: err=%v (likely deadlock — nil reply was not cached)", err2)
	}
	if !v2.IsCacheHit() {
		t.Errorf("second DoCache: expected IsCacheHit=true on a cached nil")
	}
}

// TestClientSideCachingStaticClientTTLArrayReplyAtGate is the gate-ordering
// regression guard. In a multi-key DoMultiCache batch where a cacheable cmd
// returns an array reply of length >= 2 (e.g. LRANGE), the IsStaticTTL gate
// MUST be checked before the standard CSC gate; otherwise the standard gate
// fires incidentally on the array reply, the client-side cache Flight slot
// leaks, and the next call deadlocks.
func TestClientSideCachingStaticClientTTLArrayReplyAtGate(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	ctx := context.Background()

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("LRANGE", "k1", "0", "-1").
			Expect("CLIENT", "CACHING", "YES").
			Expect("LRANGE", "k2", "0", "-1").
			Expect("CLIENT", "CACHING", "YES").
			Expect("LRANGE", "k3", "0", "-1").
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				strmsg('$', "a1"),
				strmsg('$', "a2"),
			})).
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				strmsg('$', "b1"),
				strmsg('$', "b2"),
				strmsg('$', "b3"),
			})).
			ReplyString("OK").
			Reply(slicemsg('*', []RedisMessage{
				strmsg('$', "c1"),
				strmsg('$', "c2"),
			}))
	}()

	results := p.DoMultiCache(ctx,
		CT(Cacheable(cmds.NewCompleted([]string{"LRANGE", "k1", "0", "-1"})).ToStaticTTL(), 10*time.Second),
		CT(Cacheable(cmds.NewCompleted([]string{"LRANGE", "k2", "0", "-1"})).ToStaticTTL(), 10*time.Second),
		CT(Cacheable(cmds.NewCompleted([]string{"LRANGE", "k3", "0", "-1"})).ToStaticTTL(), 10*time.Second),
	)
	for i, want := range [][]string{{"a1", "a2"}, {"b1", "b2", "b3"}, {"c1", "c2"}} {
		v, err := results.s[i].ToArray()
		if err != nil {
			t.Fatalf("result[%d]: %v", i, err)
		}
		if len(v) != len(want) {
			t.Fatalf("result[%d]: expected len %d got %d", i, len(want), len(v))
		}
		for j, w := range want {
			if v[j].string() != w {
				t.Fatalf("result[%d][%d]: expected %q got %q", i, j, w, v[j].string())
			}
		}
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	done := make(chan struct{})
	var results2 *redisresults
	go func() {
		results2 = p.DoMultiCache(ctx2,
			CT(Cacheable(cmds.NewCompleted([]string{"LRANGE", "k1", "0", "-1"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"LRANGE", "k2", "0", "-1"})).ToStaticTTL(), 10*time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"LRANGE", "k3", "0", "-1"})).ToStaticTTL(), 10*time.Second),
		)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("second DoMultiCache deadlocked: standard CSC gate mis-fired on a static-TTL array reply, leaking the Flight slot")
	}
	for i := range results2.s {
		v, _ := results2.s[i].ToMessage()
		if !v.IsCacheHit() {
			t.Errorf("result2[%d]: expected client-side cache hit, got miss", i)
		}
	}
}

// TestClientSideCachingStaticClientTTLNoLeakOnPreCancel asserts both: the
// ctx.Canceled error is surfaced AND no Flight slot is leaked (a fresh
// follow-up DoCache must not deadlock).
func TestClientSideCachingStaticClientTTLNoLeakOnPreCancel(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	cancelledCtx, cancelCtx := context.WithCancel(context.Background())
	cancelCtx()

	results := p.DoMultiCache(cancelledCtx,
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "leak_k1"})).ToStaticTTL(), 10*time.Second),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "leak_k2"})).ToStaticTTL(), 10*time.Second),
	)
	for i, r := range results.s {
		if !errors.Is(r.err, context.Canceled) {
			t.Errorf("result[%d]: expected context.Canceled, got %v", i, r.err)
		}
	}

	// Follow-up DoCache with a fresh ctx must not deadlock on a leaked slot.
	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("GET", "leak_k1").
			ReplyString("OK").
			ReplyString("fresh-val")
	}()

	freshCtx, freshCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer freshCancel()
	v, err := p.DoCache(freshCtx, Cacheable(cmds.NewCompleted([]string{"GET", "leak_k1"})).ToStaticTTL(), 10*time.Second).ToMessage()
	if err != nil {
		t.Fatalf("fresh DoCache: %v (likely a leaked Flight slot)", err)
	}
	if v.string() != "fresh-val" {
		t.Fatalf("fresh DoCache: expected %q got %q", "fresh-val", v.string())
	}
}

// TestClientSideCachingStaticClientTTLCleanupNoRaceWithReadLoop pins the
// caller-side leak guard to only react to transport errors (.err), never
// wire-level results that the read loop is responsible for. Otherwise the
// caller-side cleanup could race the read loop's Update/Cancel.
func TestClientSideCachingStaticClientTTLCleanupNoRaceWithReadLoop(t *testing.T) {
	t.Run("OnNilReply", func(t *testing.T) {
		defer ShouldNotLeak(SetupLeakDetection())
		p, mock, cancel, _ := setup(t, ClientOption{})
		defer cancel()
		ctx := context.Background()

		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "nil_no_race").
				ReplyString("OK").
				Reply(RedisMessage{typ: typeNull})
		}()
		r1 := p.DoCache(ctx, Cacheable(cmds.NewCompleted([]string{"GET", "nil_no_race"})).ToStaticTTL(), 10*time.Second)
		if _, err := r1.ToMessage(); err != nil && !errors.Is(err, Nil) {
			t.Fatalf("first read: %v", err)
		}

		ctx2, cancel2 := context.WithTimeout(context.Background(), 1*time.Second)
		defer cancel2()
		v2, err2 := p.DoCache(ctx2, Cacheable(cmds.NewCompleted([]string{"GET", "nil_no_race"})).ToStaticTTL(), 10*time.Second).ToMessage()
		if err2 != nil && !errors.Is(err2, Nil) {
			t.Fatalf("second read: %v (caller-side Cancel may have raced the read-loop Update)", err2)
		}
		if !v2.IsCacheHit() {
			t.Errorf("second read: expected IsCacheHit=true; nil reply must be cached, not cancelled by the caller side")
		}
	})

	t.Run("OnWireError", func(t *testing.T) {
		defer ShouldNotLeak(SetupLeakDetection())
		p, mock, cancel, _ := setup(t, ClientOption{})
		defer cancel()
		ctx := context.Background()

		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "wrongtype_no_race").
				ReplyString("OK").
				ReplyError("WRONGTYPE Operation against a key holding the wrong kind of value")
		}()
		r1 := p.DoCache(ctx, Cacheable(cmds.NewCompleted([]string{"GET", "wrongtype_no_race"})).ToStaticTTL(), 10*time.Second)
		if err := r1.Error(); err == nil {
			t.Fatalf("first read: expected WRONGTYPE, got nil")
		}

		go func() {
			mock.Expect("CLIENT", "CACHING", "YES").
				Expect("GET", "wrongtype_no_race").
				ReplyString("OK").
				ReplyString("now-ok")
		}()
		ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel2()
		v2, err2 := p.DoCache(ctx2, Cacheable(cmds.NewCompleted([]string{"GET", "wrongtype_no_race"})).ToStaticTTL(), 10*time.Second).ToMessage()
		if err2 != nil {
			t.Fatalf("second read: %v (Flight slot likely leaked)", err2)
		}
		if v2.string() != "now-ok" {
			t.Fatalf("second read: expected %q got %q", "now-ok", v2.string())
		}
	})
}

// TestClientSideCachingStaticClientTTLDoCacheCancelOnTransportError exercises
// the caller-side cleanup when DoMulti reports a transport error on the inner
// cmd (resp.s[1].err non-nil — distinct from a wire-level RedisError). The
// static-TTL DoCache path must Cancel() the Flight slot so a follow-up DoCache
// on the same key takes a fresh wire trip rather than waiting on a stranded
// slot.
func TestClientSideCachingStaticClientTTLDoCacheCancelOnTransportError(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	cancelledCtx, cancelCtx := context.WithCancel(context.Background())
	cancelCtx()

	r := p.DoCache(cancelledCtx, Cacheable(cmds.NewCompleted([]string{"GET", "txerr_k"})).ToStaticTTL(), 10*time.Second)
	if !errors.Is(r.err, context.Canceled) {
		t.Fatalf("expected context.Canceled on transport error, got %v", r.err)
	}

	// Follow-up with fresh ctx must take a fresh wire trip — the slot was cancelled.
	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("GET", "txerr_k").
			ReplyString("OK").
			ReplyString("fresh")
	}()
	freshCtx, freshCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer freshCancel()
	v, err := p.DoCache(freshCtx, Cacheable(cmds.NewCompleted([]string{"GET", "txerr_k"})).ToStaticTTL(), 10*time.Second).ToMessage()
	if err != nil {
		t.Fatalf("fresh DoCache: %v (likely a leaked Flight slot)", err)
	}
	if v.string() != "fresh" {
		t.Fatalf("fresh DoCache: expected %q got %q", "fresh", v.string())
	}
}

// TestClientSideCachingStaticClientTTLDoMultiCache_CustomCacheStore exercises
// the non-LRU branch of DoMultiCache. When NewCacheStoreFn returns a custom
// CacheStore (anything that isn't *lru, e.g. via NewSimpleCacheAdapter), the
// missing-list build loop takes a separate per-key Flight() path instead of
// the LRU's batch Flights() optimization; the skipMultiExec arm of that path
// needs its own coverage.
func TestClientSideCachingStaticClientTTLDoMultiCache_CustomCacheStore(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{
		NewCacheStoreFn: func(option CacheStoreOption) CacheStore {
			return NewSimpleCacheAdapter(&simple{store: map[string]RedisMessage{}})
		},
	})
	defer cancel()

	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("GET", "ak").
			Expect("CLIENT", "CACHING", "YES").
			Expect("GET", "bk").
			ReplyString("OK").
			ReplyString("av").
			ReplyString("OK").
			ReplyString("bv")
	}()

	results := p.DoMultiCache(context.Background(),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "ak"})).ToStaticTTL(), 10*time.Second),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "bk"})).ToStaticTTL(), 10*time.Second),
	)
	for i, want := range []string{"av", "bv"} {
		v, err := results.s[i].ToMessage()
		if err != nil {
			t.Fatalf("at %d: %v", i, err)
		}
		if v.string() != want {
			t.Fatalf("at %d: expected %q got %q", i, want, v.string())
		}
	}
}

// TestClientSideCachingStaticClientTTLDoMultiCacheMixedNoPollution pins
// the all-or-nothing enforcement for DoMultiCache: when the batch contains
// at least one untagged cmd, every cmd's wire-side Completed must have
// staticTTLTag cleared. Otherwise the read loop's static-TTL gate fires on
// the cmd's "QUEUED" reply inside MULTI/EXEC and Update()s the cache (and
// resolves the Flight slot) with "QUEUED" before the standard CSC gate can
// fill in the real EXEC-unwrapped value — leaving the cache permanently
// polluted for the tagged-but-mixed key.
func TestClientSideCachingStaticClientTTLDoMultiCacheMixedNoPollution(t *testing.T) {
	defer ShouldNotLeak(SetupLeakDetection())
	p, mock, cancel, _ := setup(t, ClientOption{})
	defer cancel()

	// Mixed batch: k1 tagged with .ToStaticTTL(), k2 untagged.
	// Since not all are tagged, DoMultiCache picks the wrapped stride-5
	// wire for the entire batch.
	go func() {
		mock.Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "k1").
			Expect("GET", "k1").
			Expect("EXEC").
			Expect("CLIENT", "CACHING", "YES").
			Expect("MULTI").
			Expect("PTTL", "k2").
			Expect("GET", "k2").
			Expect("EXEC").
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("QUEUED").
			ReplyString("QUEUED").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 10000},
				strmsg('$', "v1"),
			})).
			ReplyString("OK").
			ReplyString("OK").
			ReplyString("QUEUED").
			ReplyString("QUEUED").
			Reply(slicemsg('*', []RedisMessage{
				{typ: ':', intlen: 10000},
				strmsg('$', "v2"),
			}))
	}()

	results := p.DoMultiCache(context.Background(),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "k1"})).ToStaticTTL(), 10*time.Second),
		CT(Cacheable(cmds.NewCompleted([]string{"GET", "k2"})), 10*time.Second),
	)

	// First-pass results: both must be the real values.
	for i, want := range []string{"v1", "v2"} {
		v, err := results.s[i].ToMessage()
		if err != nil {
			t.Fatalf("first-pass result[%d]: err %v", i, err)
		}
		if v.string() != want {
			t.Fatalf("first-pass result[%d]: got %q want %q", i, v.string(), want)
		}
	}

	// Second pass — read each key. If the cache state for k1 is polluted
	// with "QUEUED", we'd see it here. The mock has no more wire to serve,
	// so a real cache hit returns instantly; a miss would deadlock the test.
	r1 := p.DoCache(context.Background(),
		Cacheable(cmds.NewCompleted([]string{"GET", "k1"})).ToStaticTTL(),
		10*time.Second).val
	if r1.string() != "v1" {
		t.Fatalf("k1 cache state after mixed batch: got %q want %q (pollution)", r1.string(), "v1")
	}

	r2 := p.DoCache(context.Background(),
		Cacheable(cmds.NewCompleted([]string{"GET", "k2"})),
		10*time.Second).val
	if r2.string() != "v2" {
		t.Fatalf("k2 cache state: got %q want %q", r2.string(), "v2")
	}
}

func TestDisableCacheStaticClientTTLDoMultiCache(t *testing.T) {
	t.Run("Success", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{DisableCache: true})
		defer cancel()

		go func() {
			mock.Expect("GET", "a").
				Expect("GET", "b").
				ReplyString("av").
				ReplyString("bv")
		}()

		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		results := p.DoMultiCache(ctx,
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "b"})).ToStaticTTL(), time.Second),
		)
		for i, want := range []string{"av", "bv"} {
			got, err := results.s[i].ToString()
			if err != nil || got != want {
				t.Fatalf("result[%d]: got %q / %v, want %q", i, got, err, want)
			}
		}
	})

	t.Run("RedisError", func(t *testing.T) {
		p, mock, cancel, _ := setup(t, ClientOption{DisableCache: true})
		defer cancel()

		go func() {
			mock.Expect("GET", "a").
				Expect("GET", "b").
				ReplyString("av").
				ReplyError("WRONGTYPE Operation against a key holding the wrong kind of value")
		}()

		ctx, cancelCtx := context.WithCancel(context.Background())
		defer cancelCtx()
		results := p.DoMultiCache(ctx,
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "a"})).ToStaticTTL(), time.Second),
			CT(Cacheable(cmds.NewCompleted([]string{"GET", "b"})).ToStaticTTL(), time.Second),
		)
		if got, err := results.s[0].ToString(); err != nil || got != "av" {
			t.Fatalf("result[0]: got %q / %v", got, err)
		}
		err := results.s[1].Error()
		if _, ok := err.(*RedisError); !ok {
			t.Fatal("result[1]: expected Redis error")
		}
	})
}

func TestDisableCacheStaticClientTTLDoCache(t *testing.T) {
	p, mock, cancel, _ := setup(t, ClientOption{DisableCache: true})
	defer cancel()

	go func() {
		mock.Expect("GET", "k").ReplyString("value")
	}()

	ctx, cancelCtx := context.WithCancel(context.Background())
	defer cancelCtx()
	got, err := p.DoCache(ctx,
		Cacheable(cmds.NewCompleted([]string{"GET", "k"})).ToStaticTTL(), time.Second).ToString()
	if err != nil || got != "value" {
		t.Fatalf("got %q / %v", got, err)
	}
}

func setupLifetimeNoBg(t *testing.T, lifetime time.Duration) (*pipe, func()) {
	t.Helper()
	return setupLifetimePipe(t, lifetime, true, false)
}

func setupLifetimePipe(t *testing.T, lifetime time.Duration, noBg, peerEOF bool) (*pipe, func()) {
	t.Helper()
	client, server := net.Pipe()
	mock := &redisMock{t: t, buf: bufio.NewReader(server), conn: server}
	go func() {
		mock.Expect("HELLO", "3").Reply(slicemsg('%', []RedisMessage{
			strmsg('+', "proto"), {typ: ':', intlen: 3},
		}))
		if peerEOF {
			server.Close()
		} else if !noBg {
			mock.Expect("PING").ReplyString("OK")
		}
	}()
	constructor := newPipe
	if noBg {
		constructor = newPipeNoBg
	}
	p, err := constructor(context.Background(), func(context.Context) (net.Conn, error) {
		return client, nil
	}, &ClientOption{ConnLifetime: lifetime, DisableCache: true, ClientSetInfo: []string{}, AlwaysPipelining: !noBg})
	if err != nil {
		client.Close()
		server.Close()
		t.Fatal(err)
	}
	return p, func() { client.Close(); server.Close() }
}

func TestLifetimeTimerStopsOnClose(t *testing.T) {
	for _, peerClosed := range []bool{false, true} {
		name := "explicit close"
		if peerClosed {
			name = "peer EOF"
		}
		t.Run(name, func(t *testing.T) {
			p, mock, closePipe, closeConn := setup(t, ClientOption{ConnLifetime: time.Hour})
			defer closeConn()
			defer p.lftmTimer.Stop()
			if peerClosed {
				p.background()
				mock.Close()
				waitPipeClosed(t, p)
			} else {
				closePipe()
			}
			if p.lftmTimer.Stop() {
				t.Fatal("closed pipe still has a pending lifetime timer")
			}
			p.ResetTimer()
			if p.lftmTimer.Stop() {
				t.Fatal("ResetTimer rearmed a closed pipe")
			}
		})
	}
}

func TestLifetimeTimerNoBgClose(t *testing.T) {
	p, closeConn := setupLifetimeNoBg(t, time.Hour)
	defer closeConn()
	defer p.lftmTimer.Stop()
	p.Close()
	if p.lftmTimer.Stop() {
		t.Fatal("closed no-background pipe still has a pending lifetime timer")
	}
}

func TestLifetimeTimerTinyLifetime(t *testing.T) {
	for range 200 {
		p, closeConn := setupLifetimeNoBg(t, time.Nanosecond)
		deadline := time.Now().Add(time.Second)
		for p.Error() == nil && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if p.Error() != errConnExpired {
			closeConn()
			t.Fatalf("tiny lifetime did not expire: %v", p.Error())
		}
		p.Close()
		closeConn()
	}
}

func TestLifetimeTimerPoolLifecycle(t *testing.T) {
	var closeConn func()
	pool := newPool(1, deadFn(), 0, 0, func(context.Context) wire {
		p, closeFn := setupLifetimeNoBg(t, time.Hour)
		closeConn = closeFn
		return p
	})
	p := pool.Acquire(context.Background()).(*pipe)
	defer closeConn()
	defer pool.Close()
	if p.lftmTimer.Stop() {
		t.Fatal("checked-out pipe still has a pending lifetime timer")
	}
	pool.Store(p)
	if !p.lftmTimer.Reset(time.Hour) {
		t.Fatal("stored pipe has no pending lifetime timer")
	}
	if next := pool.Acquire(context.Background()); next != p {
		t.Fatal("pool did not reuse the pipe")
	}
	if p.lftmTimer.Stop() {
		t.Fatal("reacquired pipe still has a pending lifetime timer")
	}
	pool.Store(p)
	pool.Close()
	if p.lftmTimer.Stop() {
		t.Fatal("pool close left a pending lifetime timer")
	}
}

func TestLifetimeTimerZeroLifetimeClose(t *testing.T) {
	p, closeConn := setupLifetimeNoBg(t, 0)
	defer closeConn()
	if p.lftmTimer != nil {
		t.Fatal("zero lifetime created a timer")
	}
	p.Close()
	p.Close()
	if p.Error() != ErrClosing {
		t.Fatalf("unexpected close error: %v", p.Error())
	}
}

func TestLifetimeTimerConcurrentResetClose(t *testing.T) {
	for range 100 {
		p, closeConn := setupLifetimeNoBg(t, time.Hour)
		done := make(chan struct{})
		go func() { p.ResetTimer(); close(done) }()
		p.Close()
		<-done
		closeConn()
		if p.lftmTimer.Stop() {
			t.Fatal("concurrent ResetTimer rearmed a closed pipe")
		}
	}
}

func TestLifetimeTimerTinyBackgroundLifetime(t *testing.T) {
	for range 50 {
		p, closeConn := setupLifetimePipe(t, time.Nanosecond, false, false)
		waitPipeClosed(t, p)
		closeConn()
		if p.Error() != errConnExpired {
			t.Fatalf("unexpected expiry error: %v", p.Error())
		}
		if p.lftmTimer.Stop() {
			t.Fatal("expired pipe has a pending timer")
		}
	}
}

func TestLifetimeTimerConstructorPeerEOF(t *testing.T) {
	for range 100 {
		p, closeConn := setupLifetimePipe(t, time.Hour, false, true)
		waitPipeClosed(t, p)
		closeConn()
		if p.Error() == nil {
			t.Fatal("peer EOF did not fail pipe")
		}
		if p.lftmTimer.Stop() {
			t.Fatal("constructor left a timer on a failed pipe")
		}
	}
}

func TestLifetimeTimerPoolExpiry(t *testing.T) {
	var closeConn func()
	pool := newPool(1, deadFn(), 0, 0, func(context.Context) wire {
		p, closeFn := setupLifetimeNoBg(t, 100*time.Millisecond)
		closeConn = closeFn
		return p
	})
	p := pool.Acquire(context.Background()).(*pipe)
	defer closeConn()
	defer pool.Close()
	time.Sleep(150 * time.Millisecond)
	if p.Error() != nil {
		t.Fatalf("checked-out pipe expired: %v", p.Error())
	}
	pool.Store(p)
	deadline := time.Now().Add(2 * time.Second)
	for p.Error() == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if p.Error() != errConnExpired {
		t.Fatalf("stored pipe did not expire: %v", p.Error())
	}
}

// Timer callbacks that fire before _newPipe returns reach the other timers'
// fields. A due auth refresh whose AUTH fails starts _background, which reads
// pingTimer and authTimer, and its _exit reads lftmTimer. A tiny lifetime
// calls Close, which reads authTimer and pingTimer. Run with -race.
func TestLifetimeTimerCrossTimerConstruction(t *testing.T) {
	for _, c := range []struct {
		name     string
		lifetime time.Duration
		refresh  time.Duration
	}{
		{name: "due auth refresh", lifetime: time.Hour, refresh: -time.Second},
		{name: "tiny lifetime", lifetime: time.Nanosecond, refresh: time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			for range 500 {
				client, server := net.Pipe()
				mock := &redisMock{t: t, buf: bufio.NewReader(server), conn: server}
				go func() {
					mock.Expect("HELLO", "3", "AUTH", "default", "pa").Reply(slicemsg('%', []RedisMessage{
						strmsg('+', "proto"), {typ: ':', intlen: 3},
					}))
					server.Close() // fail the refresh AUTH and everything after it
				}()
				var calls atomic.Int64
				p, err := newPipe(context.Background(), func(context.Context) (net.Conn, error) {
					return client, nil
				}, &ClientOption{
					ConnLifetime:     c.lifetime,
					ConnWriteTimeout: time.Second,
					Dialer:           net.Dialer{KeepAlive: time.Hour}, // start pingTimer, but never fire it
					DisableCache:     true,
					ClientSetInfo:    []string{},
					AuthCredentialsFn: func(AuthCredentialsContext) (AuthCredentials, error) {
						if calls.Add(1) == 1 {
							return AuthCredentials{Password: "pa", RefreshAfter: time.Now().Add(c.refresh)}, nil
						}
						return AuthCredentials{Password: "pa2"}, nil
					},
				})
				if err != nil {
					client.Close()
					t.Fatal(err)
				}
				deadline := time.Now().Add(5 * time.Second)
				for p.Error() == nil && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				if p.Error() == nil {
					t.Fatal("pipe did not fail")
				}
				p.Close()
				client.Close()
				if p.lftmTimer.Stop() {
					t.Fatal("failed pipe still has a pending lifetime timer")
				}
			}
		})
	}
}

func TestDropsSubscribedAuth(t *testing.T) {
	for _, c := range []struct {
		name    string
		server  string
		version string
		want    bool
	}{
		{name: "8.0.9", server: "valkey", version: "8.0.9", want: false},
		{name: "8.1.0", server: "valkey", version: "8.1.0", want: false},
		{name: "8.1.1", server: "valkey", version: "8.1.1", want: true},
		{name: "8.1.11", server: "valkey", version: "8.1.11", want: true},
		{name: "8.1.12", server: "valkey", version: "8.1.12", want: false},
		{name: "8.2.0", server: "valkey", version: "8.2.0", want: false},
		{name: "9.0.0", server: "valkey", version: "9.0.0", want: true},
		{name: "9.0.7", server: "valkey", version: "9.0.7", want: true},
		{name: "9.0.8", server: "valkey", version: "9.0.8", want: false},
		{name: "9.1.0", server: "valkey", version: "9.1.0", want: true},
		{name: "9.1.3", server: "valkey", version: "9.1.3", want: true},
		{name: "9.1.4", server: "valkey", version: "9.1.4", want: false},
		{name: "9.2.0", server: "valkey", version: "9.2.0", want: false},
		{name: "10.0.0", server: "valkey", version: "10.0.0", want: false},
		{name: "redis 9.1.0", server: "redis", version: "9.1.0", want: false},
		{name: "trailing suffix", server: "valkey", version: "9.1.0-suffix", want: true},
		{name: "incomplete version", server: "valkey", version: "9.1", want: false},
		{name: "empty version", server: "valkey", version: "", want: false},
		{name: "missing version", server: "valkey", want: false},
		{name: "missing server", version: "9.1.0", want: false},
	} {
		t.Run(c.name, func(t *testing.T) {
			info := map[string]RedisMessage{}
			if c.server != "" {
				info["server"] = strmsg('+', c.server)
			}
			if c.version != "" {
				info["version"] = strmsg('+', c.version)
			}
			if got := dropsSubscribedAuth(info); got != c.want {
				t.Fatalf("dropsSubscribedAuth(server=%q, version=%q) = %v, want %v", c.server, c.version, got, c.want)
			}
		})
	}
	if dropsSubscribedAuth(nil) {
		t.Fatal("dropsSubscribedAuth(nil) = true, want false")
	}
}

// A dedicated RESP3 subscription against a server that leaves the credential refresh AUTH
// unanswered, the failure from valkey-io/valkey#231: on the affected Valkey releases a module
// AUTH on a subscribed RESP3 connection gets no reply, so the reply of every later command is
// matched to the command before it. The server here is a few lines of in-memory RESP3 over
// net.Pipe: it answers everything except an AUTH that arrives on a connection holding a
// subscription, which it drops without a reply while it keeps serving that connection.
//
// _newPipe reads the server and version fields of the HELLO reply and dropsSubscribedAuth
// (see pipe.go) marks the affected releases. Their pipes pause the auth refresh while checked
// out, like every pipe did before v1.0.80, so the refresh AUTH never lands on a subscribed
// connection. A connection to a release outside the range keeps renewing as before.

// silentAuthServer counts the AUTH commands it receives by whether the connection that sent
// them held a subscription at the time.
type silentAuthServer struct {
	version                   string
	authSubscribed, authPlain atomic.Int64
}

func (s *silentAuthServer) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	subscriptions := 0
	for {
		m, err := readNextMessage(r)
		if err != nil {
			return
		}
		args := m.values()
		var reply RedisMessage
		switch strings.ToUpper(args[0].string()) {
		case "HELLO":
			reply = slicemsg('%', []RedisMessage{
				strmsg('+', "server"), strmsg('+', "valkey"),
				strmsg('+', "version"), strmsg('+', s.version),
				strmsg('+', "proto"), {typ: ':', intlen: 3},
			})
		case "CLIENT":
			reply = strmsg('+', "OK")
		case "SUBSCRIBE":
			subscriptions++
			reply = slicemsg('>', []RedisMessage{
				strmsg('+', "subscribe"),
				strmsg('$', args[1].string()),
				{typ: ':', intlen: int64(subscriptions)},
			})
		case "AUTH":
			if subscriptions > 0 {
				s.authSubscribed.Add(1)
				continue // no reply, and the connection stays usable
			}
			s.authPlain.Add(1)
			reply = strmsg('+', "OK")
		case "PING":
			reply = strmsg('+', "PONG")
		case "GET":
			reply = strmsg('$', "value-of-"+args[1].string())
		default:
			reply = strmsg('-', "ERR unknown command")
		}
		if err := write(conn, reply); err != nil {
			return
		}
	}
}

const silentAuthFirstRefresh = 200 * time.Millisecond

// newSilentAuthClient connects a client to srv. With refresh set, each of its connections asks
// for the next credentials shortly after it opens and after every refresh; without, none ever does.
func newSilentAuthClient(t *testing.T, srv *silentAuthServer, refresh bool) Client {
	t.Helper()
	client, err := NewClient(ClientOption{
		InitAddress:       []string{"in-memory:6379"},
		ForceSingleClient: true,
		DisableCache:      true,
		// No background PING, so that the only commands on the wire are the test's.
		Dialer: net.Dialer{KeepAlive: -1},
		DialCtxFn: func(context.Context, string, *net.Dialer, *tls.Config) (net.Conn, error) {
			c, s := net.Pipe()
			go srv.serve(s)
			return c, nil
		},
		AuthCredentialsFn: func(AuthCredentialsContext) (AuthCredentials, error) {
			creds := AuthCredentials{Username: "u", Password: "p"}
			if refresh {
				// Every invocation asks for the next refresh shortly, so the test does not depend
				// on the order in which the connections call back: a client-wide call count would
				// let an early refresh of the shared connection consume the short deadline of the
				// dedicated connection, whose timer is paused and would never refresh again.
				creds.RefreshAfter = time.Now().Add(silentAuthFirstRefresh)
			}
			return creds, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

// subscribeDedicated returns a dedicated connection of client subscribed to channel "a".
func subscribeDedicated(t *testing.T, client Client) DedicatedClient {
	t.Helper()
	ded, release := client.Dedicate()
	t.Cleanup(release)
	ded.SetPubSubHooks(PubSubHooks{OnMessage: func(PubSubMessage) {}})
	if err := ded.Do(t.Context(), ded.B().Subscribe().Channel("a").Build()).Error(); err != nil {
		t.Fatal(err)
	}
	return ded
}

// setupSilentAuth returns a dedicated connection that is subscribed to channel "a" and has
// been through its first credential refresh time, with the server it talks to.
func setupSilentAuth(t *testing.T, version string) (*silentAuthServer, DedicatedClient) {
	t.Helper()
	srv := &silentAuthServer{version: version}
	client := newSilentAuthClient(t, srv, true)
	if err := client.Do(t.Context(), client.B().Ping().Build()).Error(); err != nil { // opens the shared connection
		t.Fatal(err)
	}
	ded := subscribeDedicated(t, client)
	time.Sleep(3 * silentAuthFirstRefresh) // both connections are past their refresh time
	return srv, ded
}

// getSilentAuth runs GET key with a deadline and reports the value, or the error.
func getSilentAuth(t *testing.T, ded DedicatedClient, key string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	return ded.Do(ctx, ded.B().Get().Key(key).Build()).ToString()
}

// An affected release pauses the refresh on the dedicated connection: no AUTH is sent on the
// subscribed connection, the shared connection of the same client still renews, and every reply
// reaches the command that issued it.
func TestDedicatedAuthRefreshDetectedServer(t *testing.T) {
	srv, ded := setupSilentAuth(t, "9.1.0")
	if n := srv.authSubscribed.Load(); n != 0 {
		t.Errorf("%d refresh AUTH sent on the subscribed connection", n)
	}
	if n := srv.authPlain.Load(); n == 0 {
		t.Errorf("the connection without a subscription did not refresh")
	}
	if v, err := getSilentAuth(t, ded, "k1"); err != nil || v != "value-of-k1" {
		t.Errorf("GET k1 = %q, %v", v, err)
	}
	// A SUBSCRIBE after the first refresh must not trip the out-of-order panic.
	if err := ded.Do(t.Context(), ded.B().Subscribe().Channel("b").Build()).Error(); err != nil {
		t.Errorf("SUBSCRIBE b = %v", err)
	}
}

// A release outside the affected range keeps the v1.0.80 behavior: the refresh AUTH is still
// sent on a dedicated connection, because the server does not drop it there.
func TestDedicatedAuthRefreshUnaffectedServer(t *testing.T) {
	srv, _ := setupSilentAuth(t, "9.1.4")
	for deadline := time.Now().Add(2 * time.Second); srv.authSubscribed.Load() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the refresh AUTH was not sent on the subscribed connection")
		}
	}
}
