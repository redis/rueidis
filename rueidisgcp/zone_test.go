package rueidisgcp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/redis/rueidis"
	"github.com/redis/rueidis/internal/cmds"
)

func TestWithZoneAwareReads(t *testing.T) {
	t.Setenv("GCP_ZONE", "projects/1234567890/zones/us-central1-a")
	option, err := ResolveClientOption(context.Background(), rueidis.ClientOption{InitAddress: []string{"127.0.0.1:7001"}},
		WithZoneAwareReads())
	if err != nil {
		t.Fatal(err)
	}
	if !option.EnableReplicaAZInfo {
		t.Fatal("EnableReplicaAZInfo should be enabled")
	}
	b := cmds.NewBuilder(cmds.InitSlot)
	if !option.SendToReplicas(b.Get().Key("k").Build()) || option.SendToReplicas(b.Xread().Block(0).Streams().Key("k").Id("$").Build()) {
		t.Fatal("SendToReplicas should send the reads that don't block to replicas")
	}
	nodes := []rueidis.NodeInfo{{AZ: "us-central1-a"}, {AZ: "us-central1-b"}, {AZ: "us-central1-a"}} // nodes[0] is the primary
	if got := option.ReadNodeSelector(0, nodes); got != 2 {
		t.Fatalf("ReadNodeSelector picked node %d, want the replica in us-central1-a (2)", got)
	}
}

func TestWithZoneAwareReadsKeepsUserFunctions(t *testing.T) {
	fakeMetadataServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected metadata server request")
	})
	option, err := ResolveClientOption(context.Background(), rueidis.ClientOption{
		InitAddress:      []string{"127.0.0.1:7001"},
		SendToReplicas:   func(rueidis.Completed) bool { return false },
		ReadNodeSelector: func(uint16, []rueidis.NodeInfo) int { return 1 },
	}, WithZoneAwareReads())
	if err != nil {
		t.Fatal(err)
	}
	if option.SendToReplicas(cmds.NewBuilder(cmds.InitSlot).Get().Key("k").Build()) || option.ReadNodeSelector(0, nil) != 1 {
		t.Fatal("SendToReplicas and ReadNodeSelector should be kept")
	}
}

// rueidis rejects a ReadNodeSelector next to a ReplicaSelector, so the ReplicaSelector picks the replica.
func TestWithZoneAwareReadsKeepsReplicaSelector(t *testing.T) {
	fakeMetadataServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected metadata server request")
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens there, so NewClient fails to dial once rueidis has accepted the options
	ctx := context.Background()
	option := rueidis.ClientOption{
		InitAddress:     []string{addr},
		ReplicaSelector: func(uint16, []rueidis.NodeInfo) int { return 1 },
	}
	resolved, err := ResolveClientOption(ctx, option, WithZoneAwareReads())
	if err != nil {
		t.Fatal(err)
	}
	if resolved.ReadNodeSelector != nil || resolved.ReplicaSelector(0, nil) != 1 {
		t.Fatal("the ReplicaSelector should be kept, without a ReadNodeSelector")
	}
	if !resolved.EnableReplicaAZInfo || resolved.SendToReplicas == nil {
		t.Fatal("EnableReplicaAZInfo and SendToReplicas should be set")
	}
	if _, err := NewClient(ctx, option, WithZoneAwareReads()); err == nil ||
		errors.Is(err, rueidis.ErrReplicaSelectorConflictWithReadNodeSelector) {
		t.Fatalf("NewClient should fail to dial, not reject the options: %v", err)
	}
}

// rueidis rejects ReplicaOnly next to the SendToReplicas and ReadNodeSelector that WithZoneAwareReads sets.
func TestWithZoneAwareReadsReplicaOnly(t *testing.T) {
	fakeMetadataServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected metadata server request")
	})
	ctx := context.Background()
	option := rueidis.ClientOption{InitAddress: []string{"127.0.0.1:7001"}, ReplicaOnly: true}
	if _, err := ResolveClientOption(ctx, option, WithZoneAwareReads()); !errors.Is(err, errZoneAwareReadsReplicaOnly) {
		t.Fatalf("ResolveClientOption: got %v, want %v", err, errZoneAwareReadsReplicaOnly)
	}
	if _, err := NewClient(ctx, option, WithZoneAwareReads()); !errors.Is(err, errZoneAwareReadsReplicaOnly) {
		t.Fatalf("NewClient: got %v, want %v", err, errZoneAwareReadsReplicaOnly)
	}
	if _, err := ResolveClientOption(ctx, option); err != nil {
		t.Fatalf("ReplicaOnly without WithZoneAwareReads: %v", err)
	}
	// With a reader endpoint, WithZoneAwareReads changes nothing, so it doesn't conflict with ReplicaOnly.
	option.Standalone.ReplicaAddress = []string{"127.0.0.1:7002"}
	if _, err := ResolveClientOption(ctx, option, WithZoneAwareReads()); err != nil {
		t.Fatalf("ReplicaOnly with a reader endpoint: %v", err)
	}
}

// Without a zone, WithZoneAwareReads fails rather than create a client that ignores zones.
func TestWithZoneAwareReadsWithoutZone(t *testing.T) {
	fakeMetadataServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	option := rueidis.ClientOption{InitAddress: []string{"127.0.0.1:7001"}}
	for name, connect := range map[string]func(context.Context) error{
		"ResolveClientOption": func(ctx context.Context) error {
			_, err := ResolveClientOption(ctx, option, WithZoneAwareReads())
			return err
		},
		"NewClient": func(ctx context.Context) error {
			_, err := NewClient(ctx, option, WithZoneAwareReads())
			return err
		},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		if err := connect(ctx); err == nil || !strings.Contains(err.Error(), "GCP_ZONE") {
			t.Errorf("%s: got %v, want an error about the zone", name, err)
		}
		cancel()
	}
}

func TestWithZoneAwareReadsReaderEndpoint(t *testing.T) {
	fakeMetadataServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected metadata server request")
	})
	option, err := ResolveClientOption(context.Background(), rueidis.ClientOption{
		InitAddress: []string{"10.0.0.2:6379"},
		Standalone:  rueidis.StandaloneOption{ReplicaAddress: []string{"10.0.0.3:6379"}},
	}, WithZoneAwareReads())
	if err != nil {
		t.Fatal(err)
	}
	if option.EnableReplicaAZInfo || option.ReadNodeSelector != nil {
		t.Fatal("zone options should not be set: the reader endpoint picks the replica")
	}
}

func TestWithoutZoneAwareReads(t *testing.T) {
	fakeMetadataServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected metadata server request")
	})
	option, err := ResolveClientOption(context.Background(), rueidis.ClientOption{InitAddress: []string{"127.0.0.1:7001"}})
	if err != nil {
		t.Fatal(err)
	}
	if option.EnableReplicaAZInfo || option.SendToReplicas != nil || option.ReadNodeSelector != nil {
		t.Fatal("replica reads should be left off without WithZoneAwareReads")
	}
}

func TestNewClientZoneAwareReads(t *testing.T) {
	const addr = "127.0.0.1:7001" // the cluster of the repository's docker compose setup
	dialer := net.Dialer{Timeout: 300 * time.Millisecond}
	if c, err := dialer.DialContext(context.Background(), "tcp", addr); err != nil {
		t.Skipf("no local Redis cluster at %s: %v", addr, err)
	} else {
		_ = c.Close()
	}
	t.Setenv("GCP_ZONE", "us-central1-a")
	ctx := context.Background()
	for _, opts := range [][]Option{{WithZoneAwareReads()}, {WithZoneAwareReads(), WithReadYourWrites(0)}} {
		client, err := NewClient(ctx, rueidis.ClientOption{InitAddress: []string{addr}}, opts...)
		if err != nil {
			t.Fatal(err)
		}
		if r, ok := client.(*readYourWrites); ok != (len(opts) > 1) || ok && r.window != defaultReadYourWritesWindow {
			t.Fatalf("got client %T, want read-your-writes: %v", client, len(opts) > 1)
		}
		if err := client.Do(ctx, client.B().Set().Key("rueidisgcp").Value("1").Build()).Error(); err != nil {
			t.Fatal(err)
		}
		resps := client.DoMulti(ctx, client.B().Incr().Key("rueidisgcp").Build(), client.B().Get().Key("rueidisgcp").Build())
		if v, err := resps[1].ToString(); err != nil || v != "2" {
			t.Fatalf("got %q, %v, want %q", v, err, "2")
		}
		client.Close()
	}
}

// fakeMetadataServer points DetectCurrentGCPZone at a metadata server served by handler, through the GCE_METADATA_HOST
// environment variable of cloud.google.com/go/compute/metadata, and clears the environment variables that take
// precedence.
func fakeMetadataServer(t *testing.T, handler http.HandlerFunc) {
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("GCP_ZONE", "")
	t.Setenv("CLOUD_ZONE", "")
	t.Setenv("GCE_METADATA_HOST", server.Listener.Addr().String())
}

func TestDetectCurrentGCPZoneFromEnv(t *testing.T) {
	fakeMetadataServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected metadata server request")
	})
	for _, tc := range []struct {
		gcpZone, cloudZone, want string
	}{
		{"us-central1-a", "", "us-central1-a"},
		{"projects/1234567890/zones/us-central1-b\n", "", "us-central1-b"},
		{"", "us-east1-c", "us-east1-c"},
		{" ", "projects/1234567890/zones/us-east1-d", "us-east1-d"},
		{"us-central1-a", "us-east1-c", "us-central1-a"},
	} {
		t.Setenv("GCP_ZONE", tc.gcpZone)
		t.Setenv("CLOUD_ZONE", tc.cloudZone)
		if got, err := DetectCurrentGCPZone(context.Background()); err != nil || got != tc.want {
			t.Errorf("GCP_ZONE=%q CLOUD_ZONE=%q: got %q, %v, want %q", tc.gcpZone, tc.cloudZone, got, err, tc.want)
		}
	}
}

func TestDetectCurrentGCPZoneFromMetadataServer(t *testing.T) {
	fakeMetadataServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/computeMetadata/v1/instance/zone" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("projects/987654321/zones/us-central1-f"))
	})
	if got, err := DetectCurrentGCPZone(context.Background()); err != nil || got != "us-central1-f" {
		t.Fatalf("got %q, %v, want %q", got, err, "us-central1-f")
	}
}
