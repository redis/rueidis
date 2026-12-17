package rueidisgcp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/redis/rueidis"
)

// newRefusingValkey starts a fake server on loopback that answers the command named refused
// with reply, HELLO as newFakeValkey does, and any other command with +OK. It returns the
// server's address, and stops when the test ends.
func newRefusingValkey(t *testing.T, refused, reply string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				r := bufio.NewReader(c)
				for {
					args, err := readCommand(r)
					if err != nil || len(args) == 0 {
						return
					}
					resp := "+OK\r\n"
					switch {
					case strings.EqualFold(args[0], refused):
						resp = reply
					case strings.EqualFold(args[0], "HELLO"):
						resp = helloReply
					}
					if _, err := io.WriteString(c, resp); err != nil {
						return
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

// rueidis sends SELECT on every new connection when ClientOption.SelectDB isn't 0. When the
// instance has no such database, NewClient says how an instance gets its databases, and keeps
// the instance's reply: the cluster-mode reply before Valkey 9.0, or the out-of-range reply.
// The hint wraps the reply, so errors.As reaches it as the instance's *rueidis.RedisError.
func TestNewClient_SelectDBHint(t *testing.T) {
	const hint = "rueidisgcp: the instance has no database 3 (ClientOption.SelectDB)"
	for _, refusal := range []string{"SELECT is not allowed in cluster mode", "DB index is out of range"} {
		addr := newRefusingValkey(t, "SELECT", "-ERR "+refusal+"\r\n")
		_, err := NewClient(context.Background(), rueidis.ClientOption{
			InitAddress:       []string{addr},
			ForceSingleClient: true, // the fake server doesn't answer CLUSTER commands
			SelectDB:          3,
		}, WithIAMOptions(staticTokenIAM("t")))
		var verr *rueidis.RedisError
		if err == nil || !strings.Contains(err.Error(), hint) || !strings.HasSuffix(err.Error(), ": "+refusal) || !errors.As(err, &verr) {
			t.Fatalf("%q: got %v, want the hint, then the instance's reply", refusal, err)
		}
		if verr.Error() != refusal {
			t.Fatalf("%q: errors.As found %q, want the instance's reply", refusal, verr.Error())
		}
	}
}

// NewClient doesn't refuse ClientOption.SelectDB before connecting: a Cluster Mode Disabled
// instance has 16 databases by default, and from Valkey 9.0 a Cluster Mode Enabled instance can
// have more. ResolveClientOption keeps SelectDB, and rueidis selects the database.
func TestNewClient_SelectDBSent(t *testing.T) {
	srv := newFakeValkey(t)
	opt := rueidis.ClientOption{InitAddress: []string{srv.addr()}, ForceSingleClient: true, SelectDB: 3}
	resolved, err := ResolveClientOption(context.Background(), opt, WithIAMOptions(staticTokenIAM("t")))
	if err != nil || resolved.SelectDB != 3 {
		t.Fatalf("ResolveClientOption: SelectDB = %d, %v; want 3, kept", resolved.SelectDB, err)
	}
	client, err := NewClient(context.Background(), opt, WithIAMOptions(staticTokenIAM("t")))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if got := srv.command("SELECT"); !slices.Equal(got, []string{"SELECT", "3"}) {
		t.Fatalf("the server got %q, want SELECT 3", got)
	}
}

// explainSelectDB leaves other errors as they are, and a SELECT refusal too when
// ClientOption.SelectDB is 0, as only a SelectDB set by the caller can cause one.
func TestExplainSelectDB_PassThrough(t *testing.T) {
	refusing := newRefusingValkey(t, "SELECT", "-ERR DB index is out of range\r\n")
	_, refusal := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{refusing}, ForceSingleClient: true, SelectDB: 3})
	wrongPass := newRefusingValkey(t, "HELLO", "-WRONGPASS invalid username-password pair or user is disabled\r\n")
	_, wrongPassErr := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{wrongPass}, ForceSingleClient: true})
	if refusal == nil || wrongPassErr == nil {
		t.Fatalf("rueidis.NewClient errors = %v, %v; want both", refusal, wrongPassErr)
	}
	for _, c := range []struct {
		err      error
		selectDB int
	}{
		{refusal, 0},
		{wrongPassErr, 3},
		{errors.New("dial tcp 10.0.0.1:6379: i/o timeout"), 3},
	} {
		if got := explainSelectDB(c.err, c.selectDB); got != c.err {
			t.Errorf("explainSelectDB(%v, %d) = %v, want it unchanged", c.err, c.selectDB, got)
		}
	}
}
