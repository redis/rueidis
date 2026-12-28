// Package rueidisentra provides Microsoft Entra authentication for Azure Redis.
package rueidisentra

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/redis/rueidis"
)

const (
	redisScope    = "https://redis.azure.com/.default"
	refreshBefore = 5 * time.Minute
	retryInterval = 30 * time.Second
	fetchTimeout  = 10 * time.Second
)

// NewAuthCredentialsFn returns a callback for rueidis.ClientOption.AuthCredentialsFn.
// principalObjectID is the object ID of the identity granted Redis access.
// The callback shares one token across connections and schedules reauthentication
// before it expires. Token acquisition starts on the first call.
func NewAuthCredentialsFn(credential azcore.TokenCredential, principalObjectID string) (func(rueidis.AuthCredentialsContext) (rueidis.AuthCredentials, error), error) {
	if credential == nil {
		return nil, errors.New("rueidisentra: Azure credential is required")
	}
	principalObjectID = strings.TrimSpace(principalObjectID)
	if !validObjectID(principalObjectID) {
		return nil, errors.New("rueidisentra: principal object ID must be a UUID")
	}

	var (
		mu        sync.Mutex
		token     azcore.AccessToken
		nextFetch time.Time
	)
	return func(rueidis.AuthCredentialsContext) (rueidis.AuthCredentials, error) {
		mu.Lock()
		defer mu.Unlock()

		if now := time.Now(); !now.Before(nextFetch) || !now.Before(token.ExpiresOn) {
			ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
			fresh, err := credential.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{redisScope}})
			cancel()
			now = time.Now()

			if err == nil && (fresh.Token == "" || !fresh.ExpiresOn.After(now)) {
				err = errors.New("Azure credential returned an empty or expired token")
			}
			if err != nil && !token.ExpiresOn.After(now) {
				return rueidis.AuthCredentials{}, fmt.Errorf("rueidisentra: token acquisition failed: %w", err)
			}
			if err == nil {
				token = fresh
				nextFetch = token.ExpiresOn.Add(-refreshBefore)
				if !token.RefreshOn.IsZero() && token.RefreshOn.Before(nextFetch) {
					nextFetch = token.RefreshOn
				}
			}
			// The SDK may return the same cached token. Give it time to refresh
			// and retry while the current token is still usable.
			if !nextFetch.After(now) {
				remaining := token.ExpiresOn.Sub(now)
				nextFetch = now.Add(min(retryInterval, max(time.Second, remaining/2), remaining))
			}
		}
		return rueidis.AuthCredentials{
			Username:     principalObjectID,
			Password:     token.Token,
			RefreshAfter: nextFetch,
		}, nil
	}, nil
}

func validObjectID(id string) bool {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return false
	}
	for i, c := range id {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !('0' <= c && c <= '9') && !('a' <= c && c <= 'f') && !('A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}
