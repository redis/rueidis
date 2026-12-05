package rueidisentra_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/redis/rueidis"
	"github.com/redis/rueidis/rueidisentra"
)

type tokenCredentialFunc func(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error)

func (f tokenCredentialFunc) GetToken(ctx context.Context, opts policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return f(ctx, opts)
}

const objectID = "00000000-0000-0000-0000-000000000001"

func TestConcurrentReuseAndRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const callers = 16
		now := time.Now()
		calls := 0
		token := azcore.AccessToken{Token: "first", ExpiresOn: now.Add(time.Hour)}
		callback, err := rueidisentra.NewAuthCredentialsFn(tokenCredentialFunc(func(ctx context.Context, opts policy.TokenRequestOptions) (azcore.AccessToken, error) {
			calls++
			if !slices.Equal(opts.Scopes, []string{"https://redis.azure.com/.default"}) {
				t.Errorf("unexpected scopes: %v", opts.Scopes)
			}
			if deadline, ok := ctx.Deadline(); !ok || !deadline.After(time.Now()) {
				t.Error("GetToken requires a deadline")
			}
			return token, nil
		}), objectID)
		if err != nil {
			t.Fatal(err)
		}

		check := func(want rueidis.AuthCredentials) {
			var wg sync.WaitGroup
			start := make(chan struct{})
			for range callers {
				wg.Go(func() {
					<-start
					got, err := callback(rueidis.AuthCredentialsContext{})
					if err != nil || got != want {
						t.Errorf("credentials = %+v, %v, want %+v", got, err, want)
					}
				})
			}
			close(start)
			wg.Wait()
		}
		refresh := token.ExpiresOn.Add(-5 * time.Minute)
		check(rueidis.AuthCredentials{Username: objectID, Password: "first", RefreshAfter: refresh})
		if calls != 1 {
			t.Fatalf("initial GetToken calls = %d, want 1", calls)
		}

		time.Sleep(time.Until(refresh))
		token = azcore.AccessToken{Token: "second", ExpiresOn: time.Now().Add(time.Hour), RefreshOn: time.Now().Add(20 * time.Minute)}
		check(rueidis.AuthCredentials{Username: objectID, Password: "second", RefreshAfter: token.RefreshOn})
		if calls != 2 {
			t.Fatalf("GetToken calls after rotation = %d, want 2", calls)
		}
	})
}

func TestRefreshFailureAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		outage := errors.New("token service unavailable")
		token := azcore.AccessToken{Token: "first", ExpiresOn: time.Now().Add(time.Hour)}
		calls := 0
		tokenErr := outage
		callback, err := rueidisentra.NewAuthCredentialsFn(tokenCredentialFunc(func(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
			calls++
			return token, tokenErr
		}), objectID)
		if err != nil {
			t.Fatal(err)
		}
		ctx := rueidis.AuthCredentialsContext{}
		if got, err := callback(ctx); !errors.Is(err, outage) || got != (rueidis.AuthCredentials{}) {
			t.Fatalf("initial failure = %+v, %v", got, err)
		}
		tokenErr = nil
		first, err := callback(ctx)
		if err != nil || first.Password != "first" {
			t.Fatalf("initial credentials = %+v, %v", first, err)
		}

		time.Sleep(time.Until(first.RefreshAfter))
		tokenErr = outage
		fallback, err := callback(ctx)
		if err != nil || fallback.Username != objectID || fallback.Password != "first" ||
			!fallback.RefreshAfter.After(time.Now()) || !fallback.RefreshAfter.Before(token.ExpiresOn) {
			t.Fatalf("fallback credentials = %+v, %v", fallback, err)
		}
		if got, err := callback(ctx); err != nil || got != fallback || calls != 3 {
			t.Fatalf("fallback reuse = %+v, %v after %d calls", got, err, calls)
		}

		time.Sleep(time.Until(fallback.RefreshAfter))
		tokenErr = nil
		token = azcore.AccessToken{Token: "second", ExpiresOn: time.Now().Add(time.Hour)}
		second, err := callback(ctx)
		if err != nil || second.Password != "second" || calls != 4 {
			t.Fatalf("recovered credentials = %+v, %v after %d calls", second, err, calls)
		}

		time.Sleep(time.Until(token.ExpiresOn))
		tokenErr = outage
		if got, err := callback(ctx); !errors.Is(err, outage) || got != (rueidis.AuthCredentials{}) {
			t.Fatalf("failure after expiry = %+v, %v", got, err)
		}
	})
}

func TestSDKReturnsSameToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		token := azcore.AccessToken{Token: "first", ExpiresOn: time.Now().Add(time.Minute)}
		calls := 0
		callback, err := rueidisentra.NewAuthCredentialsFn(tokenCredentialFunc(func(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
			calls++
			return token, nil
		}), objectID)
		if err != nil {
			t.Fatal(err)
		}
		ctx := rueidis.AuthCredentialsContext{}
		first, err := callback(ctx)
		if err != nil || first.Password != token.Token || !first.RefreshAfter.After(time.Now()) ||
			!first.RefreshAfter.Before(token.ExpiresOn) {
			t.Fatalf("short-lived credentials = %+v, %v", first, err)
		}
		time.Sleep(time.Until(first.RefreshAfter))
		second, err := callback(ctx)
		if err != nil || second.Password != token.Token || !second.RefreshAfter.After(first.RefreshAfter) ||
			second.RefreshAfter.After(token.ExpiresOn) {
			t.Fatalf("reused SDK credentials = %+v, %v", second, err)
		}
		if got, err := callback(ctx); err != nil || got != second || calls != 2 {
			t.Fatalf("reuse before next retry = %+v, %v after %d calls", got, err, calls)
		}
		time.Sleep(time.Until(token.ExpiresOn))
		if got, err := callback(ctx); err == nil || got != (rueidis.AuthCredentials{}) {
			t.Fatalf("expired SDK token = %+v, %v", got, err)
		}
	})
}

func TestInvalidInputs(t *testing.T) {
	credential := tokenCredentialFunc(func(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
		return azcore.AccessToken{ExpiresOn: time.Now().Add(time.Hour)}, nil
	})
	if _, err := rueidisentra.NewAuthCredentialsFn(nil, objectID); err == nil {
		t.Error("expected an error for a nil credential")
	}
	if _, err := rueidisentra.NewAuthCredentialsFn(credential, " "); err == nil {
		t.Error("expected an error for a blank object ID")
	}
	if _, err := rueidisentra.NewAuthCredentialsFn(credential, "not-a-uuid"); err == nil {
		t.Error("expected an error for a malformed object ID")
	}
	trimmed, err := rueidisentra.NewAuthCredentialsFn(tokenCredentialFunc(func(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
		return azcore.AccessToken{Token: "valid", ExpiresOn: time.Now().Add(time.Hour)}, nil
	}), " "+objectID+" ")
	if err != nil {
		t.Fatalf("trimmed object ID: %v", err)
	}
	if got, err := trimmed(rueidis.AuthCredentialsContext{}); err != nil || got.Username != objectID {
		t.Fatalf("trimmed object ID credentials = %+v, %v", got, err)
	}
	callback, err := rueidisentra.NewAuthCredentialsFn(credential, objectID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := callback(rueidis.AuthCredentialsContext{}); err == nil || got != (rueidis.AuthCredentials{}) {
		t.Fatalf("empty SDK token = %+v, %v", got, err)
	}
}

func TestClientReauthenticatesOnLiveConnection(t *testing.T) {
	calls := 0
	callback, err := rueidisentra.NewAuthCredentialsFn(tokenCredentialFunc(func(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
		calls++
		if calls == 1 {
			return azcore.AccessToken{Token: "first", ExpiresOn: time.Now().Add(time.Hour), RefreshOn: time.Now().Add(100 * time.Millisecond)}, nil
		}
		return azcore.AccessToken{Token: "second", ExpiresOn: time.Now().Add(time.Hour)}, nil
	}), objectID)
	if err != nil {
		t.Fatal(err)
	}

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()
	_ = serverConn.SetDeadline(time.Now().Add(5 * time.Second))
	reauth := make(chan error, 1)
	go func() {
		defer serverConn.Close()
		commands := []struct{ request, reply string }{
			{"*5\r\n$5\r\nHELLO\r\n$1\r\n3\r\n$4\r\nAUTH\r\n$36\r\n" + objectID + "\r\n$5\r\nfirst\r\n", "%1\r\n+proto\r\n:3\r\n"},
			{"*3\r\n$4\r\nAUTH\r\n$36\r\n" + objectID + "\r\n$6\r\nsecond\r\n", "+OK\r\n"},
		}
		for _, command := range commands {
			got := make([]byte, len(command.request))
			if _, err := io.ReadFull(serverConn, got); err != nil {
				reauth <- err
				return
			}
			if string(got) != command.request {
				reauth <- fmt.Errorf("got %q, want %q", got, command.request)
				return
			}
			if _, err := io.WriteString(serverConn, command.reply); err != nil {
				reauth <- err
				return
			}
		}
		reauth <- nil
	}()

	client, err := rueidis.NewClient(rueidis.ClientOption{
		InitAddress:       []string{"redis:10000"},
		ForceSingleClient: true,
		DisableCache:      true,
		ClientSetInfo:     []string{},
		AuthCredentialsFn: callback,
		DialCtxFn: func(context.Context, string, *net.Dialer, *tls.Config) (net.Conn, error) {
			return clientConn, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := <-reauth; err != nil {
		t.Fatal(err)
	}
}
