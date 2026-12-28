package otterexample

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/maypok86/otter/v2"
	"github.com/redis/rueidis"
)

func openClient(t *testing.T, option rueidis.ClientOption) rueidis.Client {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Skip("set REDIS_ADDR to run against a standalone Redis server")
	}
	option.InitAddress = []string{addr}
	option.ForceSingleClient = true
	option.PipelineMultiplex = -1
	client, err := rueidis.NewClient(option)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

func setValues(t *testing.T, client rueidis.Client, values map[string]string) {
	t.Helper()
	cmd := client.B().Mset().KeyValue()
	keys := make([]string, 0, len(values))
	for key, value := range values {
		cmd = cmd.KeyValue(key, value)
		keys = append(keys, key)
	}
	if err := client.Do(t.Context(), cmd.Build()).Error(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := client.Do(ctx, client.B().Del().Key(keys...).Build()).Error(); err != nil {
			t.Error(err)
		}
	})
}

func TestOtterCache(t *testing.T) {
	key := fmt.Sprintf("rueidis-otter:%016x", time.Now().UnixNano())
	writer := openClient(t, rueidis.ClientOption{DisableCache: true})
	setValues(t, writer, map[string]string{key: "before"})
	invalidated := make(chan struct{}, 1)
	reader := openClient(t, rueidis.ClientOption{
		NewCacheStoreFn: func(rueidis.CacheStoreOption) rueidis.CacheStore {
			return newOtterStore(&otter.Options[string, rueidis.RedisMessage]{MaximumSize: 16})
		},
		OnInvalidations: func(keys []rueidis.RedisMessage) {
			for _, msg := range keys {
				if k, err := msg.ToString(); err == nil && k == key {
					select {
					case invalidated <- struct{}{}:
					default:
					}
				}
			}
		},
	})
	check := func(want string, ttl time.Duration, hit bool) rueidis.RedisResult {
		t.Helper()
		result := reader.DoCache(t.Context(), reader.B().Get().Key(key).Cache(), ttl)
		if got, err := result.ToString(); err != nil || got != want || result.IsCacheHit() != hit {
			t.Fatalf("GET %s = %q, hit %t, err %v; want %q, hit %t", key, got, result.IsCacheHit(), err, want, hit)
		}
		return result
	}
	check("before", time.Minute, false)
	check("before", time.Minute, true)

	if err := writer.Do(t.Context(), writer.B().Set().Key(key).Value("after").Px(time.Minute).Build()).Error(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-invalidated:
	case <-time.After(5 * time.Second):
		t.Fatal("Redis did not invalidate the cached key")
	}

	ttl := 200 * time.Millisecond
	start := time.Now()
	result := check("after", ttl, false)
	expires := time.UnixMilli(result.CachePXAT())
	if expires.Before(start.Add(ttl).Truncate(time.Millisecond)) || expires.After(time.Now().Add(ttl)) {
		t.Fatalf("client cache deadline = %v; want approximately %v", expires, start.Add(ttl))
	}
	time.Sleep(time.Until(expires))
	result = check("after", 2*time.Minute, false)
	serverTTL, err := writer.Do(t.Context(), writer.B().Pexpiretime().Key(key).Build()).AsInt64()
	if err != nil {
		t.Fatal(err)
	}
	// Redis returns PTTL to Rueidis, which converts it to a local absolute time.
	if delta := result.CachePXAT() - serverTTL; delta < -1000 || delta > 1000 {
		t.Fatalf("cache deadline = %d, Redis deadline = %d", result.CachePXAT(), serverTTL)
	}
	check("after", 2*time.Minute, true)
}

func TestHitRate(t *testing.T) {
	const (
		lruBytes     = 64 << 10
		hotKeys      = 16
		scanSize     = 512
		rounds       = 6
		hotPasses    = 4
		warmupPasses = 64
	)
	writer := openClient(t, rueidis.ClientOption{DisableCache: true})
	prefix := fmt.Sprintf("rueidis-otter:%016x:", time.Now().UnixNano())
	keys := make([]string, hotKeys+rounds*scanSize)
	values := make(map[string]string, len(keys))
	for i := range keys {
		keys[i] = fmt.Sprintf("%s%04d", prefix, i)
		values[keys[i]] = keys[i] + strings.Repeat("v", 96)
	}
	setValues(t, writer, values)
	read := func(client rueidis.Client, key string) bool {
		t.Helper()
		result := client.DoCache(t.Context(), client.B().Get().Key(key).Cache(), time.Hour)
		if got, err := result.ToString(); err != nil || got != values[key] {
			t.Fatalf("GET %s = %q, err %v; want %q", key, got, err, values[key])
		}
		return result.IsCacheHit()
	}

	// The LRU uses estimated bytes. Measure how many of these equal-sized records fit.
	lruOption := rueidis.ClientOption{CacheSizeEachConn: lruBytes}
	probe := openClient(t, lruOption)
	for _, key := range keys[:scanSize] {
		read(probe, key)
	}
	capacity := 0
	for i := scanSize - 1; i >= 0 && read(probe, keys[i]); i-- {
		capacity++
	}
	if capacity <= hotKeys || capacity >= scanSize {
		t.Fatalf("LRU retained %d entries; want more than %d and fewer than %d", capacity, hotKeys, scanSize)
	}

	lru := openClient(t, lruOption)
	frequency := openClient(t, rueidis.ClientOption{
		NewCacheStoreFn: func(rueidis.CacheStoreOption) rueidis.CacheStore {
			return newOtterStore(&otter.Options[string, rueidis.RedisMessage]{
				MaximumSize: capacity,
				Executor:    func(task func()) { task() },
			})
		},
	})

	count := func(client rueidis.Client) (hits int) {
		for range warmupPasses {
			for _, key := range keys[:hotKeys] {
				read(client, key)
			}
		}
		for round := range rounds {
			start := hotKeys + round*scanSize
			for _, key := range keys[start : start+scanSize] {
				if read(client, key) {
					hits++
				}
			}
			for range hotPasses {
				for _, key := range keys[:hotKeys] {
					if read(client, key) {
						hits++
					}
				}
			}
		}
		return hits
	}
	lruHits, otterHits := count(lru), count(frequency)
	const requests = rounds * (hotPasses*hotKeys + scanSize)
	t.Logf("budget %d entries per cache (LRU %d estimated bytes), %d GETs", capacity, lruBytes, requests)
	t.Logf("LRU %d hits (%.2f%%); Otter %d hits (%.2f%%)", lruHits, 100*float64(lruHits)/requests, otterHits, 100*float64(otterHits)/requests)
}
