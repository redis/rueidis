package rueidisgcp

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/redis/rueidis"
)

func TestNewClientReaderEndpoint(t *testing.T) {
	noMetadataServer(t)
	primary, reader := newFakeValkey(t), newFakeValkey(t)
	ctx := context.Background()
	client, err := NewClient(ctx, readerEndpointOption(primary, reader))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	const k = "k"
	for _, cmd := range []rueidis.Completed{
		client.B().Get().Key(k).Build(),
		client.B().Set().Key(k).Value("v").Build(),
		client.B().Xread().Block(1).Streams().Key(k).Id("$").Build(),
	} {
		if err := client.Do(ctx, cmd).Error(); err != nil {
			t.Fatal(err)
		}
	}
	for _, multi := range [][]rueidis.Completed{
		{client.B().Multi().Build(), client.B().Get().Key(k + ":tx").Build(), client.B().Exec().Build()},
		{client.B().Get().Key(k + ":a").Build(), client.B().Get().Key(k + ":b").Build()},
	} {
		for _, resp := range client.DoMulti(ctx, multi...) {
			if err := resp.Error(); err != nil {
				t.Fatal(err)
			}
		}
	}

	for _, want := range []struct {
		cmd      []string
		toReader bool
	}{
		{[]string{"GET", k}, true},
		{[]string{"SET", k, "v"}, false},
		{[]string{"XREAD", "BLOCK", "1", "STREAMS", k, "$"}, false}, // blocking
		{[]string{"GET", k + ":tx"}, false},                         // in a transaction
		{[]string{"GET", k + ":a"}, true},                           // in a batch of reads
	} {
		if onReader, onPrimary := reader.got(want.cmd...), primary.got(want.cmd...); onReader != want.toReader || onPrimary == want.toReader {
			t.Errorf("%q went to the reader endpoint: %v, the primary endpoint: %v; want the reader endpoint: %v",
				want.cmd, onReader, onPrimary, want.toReader)
		}
	}
}

func TestNewClientReaderEndpointWithoutReplicas(t *testing.T) {
	noMetadataServer(t)
	primary, reader := newFakeValkey(t), newFakeValkey(t)
	reader.setErrReply("ERR no replicas found")
	ctx := context.Background()
	client, err := NewClient(ctx, readerEndpointOption(primary, reader))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if reader.command("HELLO") == nil {
		t.Fatal("NewClient should have tried the reader endpoint")
	}
	if err := client.Do(ctx, client.B().Get().Key("k").Build()).Error(); err != nil {
		t.Fatal(err)
	}
	if !primary.got("GET", "k") || reader.got("GET", "k") {
		t.Fatal("without replicas, reads should go to the primary endpoint")
	}
}

// A client created while the instance has no replicas switches to the reader endpoint once it accepts connections.
func TestNewClientReaderEndpointReplicasAdded(t *testing.T) {
	noMetadataServer(t)
	shortReaderRetries(t)
	ctx := context.Background()
	for _, noReplicas := range []string{"ERR no replicas found", "ERR No replicas available"} {
		t.Run(noReplicas, func(t *testing.T) {
			primary, reader := newFakeValkey(t), newFakeValkey(t)
			reader.setErrReply(noReplicas)
			client, err := NewClient(ctx, readerEndpointOption(primary, reader), WithReadYourWrites(time.Minute))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := client.Do(ctx, client.B().Set().Key("{w}k").Value("v").Build()).Error(); err != nil {
				t.Fatal(err)
			}

			reader.setErrReply("") // a replica is added
			for deadline := time.Now().Add(5 * time.Second); !reader.got("GET", "k"); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("reads should go to the reader endpoint once it accepts connections")
				}
				if err := client.Do(ctx, client.B().Get().Key("k").Build()).Error(); err != nil {
					t.Fatal(err)
				}
			}
			// The slot written before the switch is still pinned.
			if err := client.Do(ctx, client.B().Get().Key("{w}k").Build()).Error(); err != nil {
				t.Fatal(err)
			}
			if !primary.got("GET", "{w}k") || reader.got("GET", "{w}k") {
				t.Error("a read of a key just written should go to the primary endpoint")
			}
		})
	}
}

func TestNewClientReaderEndpointCloseStopsRetries(t *testing.T) {
	noMetadataServer(t)
	shortReaderRetries(t)
	primary, reader := newFakeValkey(t), newFakeValkey(t)
	reader.setErrReply("ERR no replicas found")
	client, err := NewClient(context.Background(), readerEndpointOption(primary, reader))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // a few tries
	client.Close()
	time.Sleep(200 * time.Millisecond) // a try under way at Close ends
	tries := reader.count("HELLO")
	time.Sleep(200 * time.Millisecond)
	if n := reader.count("HELLO"); n != tries {
		t.Fatalf("the reader endpoint got %d more tries after Close", n-tries)
	}
}

// shortReaderRetries shortens the delays between the tries of the reader endpoint by clients created during the test.
func shortReaderRetries(t *testing.T) {
	minDelay, maxDelay := readerRetryMin, readerRetryMax
	readerRetryMin, readerRetryMax = 10*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { readerRetryMin, readerRetryMax = minDelay, maxDelay })
}

func TestNewClientReaderEndpointError(t *testing.T) {
	noMetadataServer(t)
	primary, reader := newFakeValkey(t), newFakeValkey(t)
	reader.setErrReply("ERR something else")
	client, err := NewClient(context.Background(), readerEndpointOption(primary, reader))
	if err == nil {
		client.Close()
		t.Fatal("NewClient should return the other errors of the reader endpoint")
	}
	if !strings.Contains(err.Error(), "something else") {
		t.Fatalf("got %v, want the error of the reader endpoint", err)
	}
}

func TestNewClientReaderEndpointReadYourWrites(t *testing.T) {
	noMetadataServer(t)
	primary, reader := newFakeValkey(t), newFakeValkey(t)
	ctx := context.Background()
	client, err := NewClient(ctx, readerEndpointOption(primary, reader), WithReadYourWrites(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for _, cmd := range []rueidis.Completed{
		client.B().Set().Key("{a}k").Value("v").Build(),
		client.B().Get().Key("{a}k").Build(),
		client.B().Get().Key("{b}k").Build(),
	} {
		if err := client.Do(ctx, cmd).Error(); err != nil {
			t.Fatal(err)
		}
	}
	if !primary.got("GET", "{a}k") || reader.got("GET", "{a}k") {
		t.Error("a read of a key just written should go to the primary endpoint")
	}
	if !reader.got("GET", "{b}k") || primary.got("GET", "{b}k") {
		t.Error("a read of another slot should go to the reader endpoint")
	}
}

// noMetadataServer fails the test if the zone is detected: with a reader endpoint, the reader endpoint, not the
// client, picks the replica.
func noMetadataServer(t *testing.T) {
	fakeMetadataServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected metadata server request")
	})
}

// readerEndpointOption returns the ClientOption of an instance with the primary endpoint primary and the reader
// endpoint reader.
func readerEndpointOption(primary, reader *fakeValkey) rueidis.ClientOption {
	return rueidis.ClientOption{
		InitAddress: []string{primary.addr()},
		Standalone:  rueidis.StandaloneOption{ReplicaAddress: []string{reader.addr()}},
	}
}

// got reports whether the server received the command cmd.
func (f *fakeValkey) got(cmd ...string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.cmds, func(c []string) bool { return slices.Equal(c, cmd) })
}

// count returns how many commands named name the server received.
func (f *fakeValkey) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.cmds {
		if strings.EqualFold(c[0], name) {
			n++
		}
	}
	return n
}
