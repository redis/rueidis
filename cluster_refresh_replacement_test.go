package rueidis

import (
	"context"
	"testing"

	"github.com/redis/rueidis/internal/cmds"
)

func TestClusterReplicaOnlyRefreshReconcilesPrimaryConnections(t *testing.T) {
	const primary, replica = "127.0.0.1:0", "127.0.1.1:1"
	retired := false
	oldPrimary := &mockConn{AddrFn: func() string { return primary }, CloseFn: func() { retired = true }, DoFn: func(Completed) RedisResult {
		if retired {
			return NewErrorResult(ErrClosing)
		}
		return NewResult(strmsg('+', "retired primary"), nil)
	}}
	oldReplica := &mockConn{AddrFn: func() string { return replica }}
	installedPrimary := &mockConn{AddrFn: func() string { return primary }, DoFn: func(Completed) RedisResult { return NewResult(strmsg('+', "installed primary"), nil) }}
	installedReplica := &mockConn{AddrFn: func() string { return replica }}
	g := group{nodes: nodes{{Addr: primary, conn: oldPrimary}, {Addr: replica, conn: oldReplica}}, slots: [][2]int64{{0, 16383}}}
	c := &clusterClient{opt: &ClientOption{ReplicaOnly: true}, retry: true, primaryGroups: map[string]group{primary: g}}
	c.wslots[15495] = oldReplica

	// These are the connections a MOVED installs after the refresh snapshot.
	// Exercise the same reconciliation step used before _refresh publishes it.
	replaced := map[conn]conn{oldPrimary: installedPrimary, oldReplica: installedReplica}
	reconcileReplacedConns([]group{g}, replaced, &c.wslots, nil)
	oldPrimary.Close()
	moved := []unknownMoved{{slot: 15495, primary: true}}
	if !c.resolveMoved(moved) {
		t.Fatal("primary write route not resolved")
	}
	cmd := cmds.NewCompleted([]string{"SET", "a", "v"})
	defer cmds.PutCompleted(cmd)
	value, err := moved[0].target.Do(context.Background(), cmd).ToString()
	if err != nil || value != "installed primary" {
		t.Fatalf("ReplicaOnly write used the retired connection: value=%q err=%v", value, err)
	}
	if p := c._pick(15495, false); p != installedReplica {
		t.Fatal("replica route was not reconciled")
	}
	if p := c.primaryGroups[primary].nodes[1].conn; p != installedReplica {
		t.Fatal("group retained the old replica connection")
	}
}

func TestClusterReceivePreservesCleanResultDuringClose(t *testing.T) {
	c := newMovedEndpointClient(t, ClientOption{}, func() RedisResult { return slotsResp }, func(string, Completed) RedisResult { return NewResult(strmsg('+', "OK"), nil) })
	c._pick(15495, false).(*mockConn).ReceiveFn = func(context.Context, Completed, func(PubSubMessage)) error { c.Close(); return nil }
	if err := c.Receive(context.Background(), c.B().Ssubscribe().Channel("a").Build(), func(PubSubMessage) {}); err != nil {
		t.Fatalf("clean subscription completion became %v", err)
	}
}
