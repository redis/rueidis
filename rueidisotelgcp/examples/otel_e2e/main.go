// Command otel_e2e sends traffic to a Memorystore for Valkey instance through rueidisotelgcp,
// so rueidis's metrics show up in Cloud Monitoring and its traces in Cloud Trace. Stop it
// with Ctrl+C: it sends the last metrics and spans before it exits. Run it from the
// rueidisotelgcp/examples directory, a separate Go module:
//
//	MEMORYSTORE_TEST_DISCOVERY_ENDPOINT=10.0.0.15:6379 go run ./otel_e2e
//
// Optional settings of this command:
//   - MEMORYSTORE_TEST_TOKEN: a password or Token Auth token, sent as AUTH default <token>.
//   - RUEIDISOTEL_GCP_INSTANCE: the Memorystore instance ID, added as the redis.instance label.
//   - RUEIDISOTEL_GCP_INTERVAL: how often metrics are sent, for example 10s (default 60s).
//   - RUEIDISOTEL_GCP_TRACE_RATIO: the share of new traces sampled, for example 0.1 (default
//     0.01); negative turns tracing off.
//
// rueidisotelgcp also reads the standard OpenTelemetry variables, for example:
//   - OTEL_SERVICE_NAME: the service name, the job label (default rueidisotel-gcp-e2e).
//   - OTEL_RESOURCE_ATTRIBUTES=service.instance.id=copy-a: a fixed ID for this copy. Starting
//     two copies with the same ID is the control case of the two-copies test: their points
//     collide. Without it, each copy generates its own ID, which is logged at startup.
//   - OTEL_METRIC_EXPORT_INTERVAL=10000 and OTEL_TRACES_SAMPLER=always_on: the interval (in
//     milliseconds) and the sampler, when the two settings above aren't set.
//   - OTEL_EXPORTER_OTLP_METRICS_DEFAULT_HISTOGRAM_AGGREGATION=base2_exponential_bucket_histogram:
//     exponential latency histograms instead of the fixed buckets.
//   - OTEL_EXPORTER_OTLP_HEADERS=x-goog-user-project=PROJECT_ID: the quota project, which
//     Google needs when the credentials are a user's rather than a service account's.
//
// Every 200ms it writes a key, reads it back, reads a hot key through the client-side cache
// (DoCache) and reads a key that doesn't exist. Each round stops after 5 seconds, so a network
// outage shows up as failed rounds and Ctrl+C still works. The keys it writes carry a random
// prefix of their own, so two copies don't overwrite each other's keys, and the hot key is set
// again every 10 minutes, so it never expires. It logs the counts about once a minute.
package main

import (
	"context"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/redis/rueidis"
	"github.com/redis/rueidis/rueidisotelgcp"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	endpoint := os.Getenv("MEMORYSTORE_TEST_DISCOVERY_ENDPOINT")
	if endpoint == "" {
		return fmt.Errorf("MEMORYSTORE_TEST_DISCOVERY_ENDPOINT must be set (e.g. 10.0.0.15:6379)")
	}
	opt := rueidisotelgcp.Options{MemorystoreInstance: os.Getenv("RUEIDISOTEL_GCP_INSTANCE")}
	if os.Getenv("OTEL_SERVICE_NAME") == "" {
		opt.ServiceName = "rueidisotel-gcp-e2e" // otherwise Setup reads OTEL_SERVICE_NAME
	}
	if s := os.Getenv("RUEIDISOTEL_GCP_INTERVAL"); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("RUEIDISOTEL_GCP_INTERVAL=%q: %w", s, err)
		}
		opt.MetricInterval = d
	}
	if s := os.Getenv("RUEIDISOTEL_GCP_TRACE_RATIO"); s != "" {
		r, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return fmt.Errorf("RUEIDISOTEL_GCP_TRACE_RATIO=%q: %w", s, err)
		}
		opt.TraceSampleRatio = r
	}

	ctx := context.Background()
	tel, err := rueidisotelgcp.Setup(ctx, opt)
	if err != nil {
		return fmt.Errorf("telemetry setup failed: %w", err)
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := tel.Shutdown(sctx); err != nil {
			log.Printf("⚠️ sending the last metrics and spans failed: %v", err)
			return
		}
		log.Println("📤 last metrics and spans sent")
	}()
	log.Printf("📊 sending rueidis telemetry (service.instance.id %q, redis.instance %q)", tel.ServiceInstanceID(), opt.MemorystoreInstance)

	// From here on, Ctrl+C or SIGTERM ends the run, and the deferred Shutdown sends the last
	// metrics and spans. NewClient can't be interrupted, so a signal while it connects takes
	// effect when it returns. After the first signal, AfterFunc stops listening, so a second
	// one quits at once, during Shutdown too.
	sigCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	context.AfterFunc(sigCtx, stopSignals)

	client, err := tel.NewClient(rueidis.ClientOption{
		InitAddress: []string{endpoint},
		Password:    os.Getenv("MEMORYSTORE_TEST_TOKEN"),
	})
	if err != nil {
		return fmt.Errorf("failed to connect to %s: %w", endpoint, err)
	}
	defer client.Close()

	const hotKey = "otel-e2e:hot"
	sctx, cancel := context.WithTimeout(sigCtx, roundTimeout)
	err = setHotKey(sctx, client, hotKey)
	cancel()
	if err != nil {
		if sigCtx.Err() != nil { // Ctrl+C or SIGTERM came while connecting or during the SET
			log.Println("Stopping before the traffic started")
			return nil
		}
		return fmt.Errorf("initial SET failed: %w", err)
	}
	// The keys of this run, under a random prefix, so two copies can't overwrite each other's.
	// service.instance.id wouldn't do: the control test gives both copies the same one.
	keyPrefix := fmt.Sprintf("otel-e2e:%08x:key:", rand.Uint32())
	hotKeySet := time.Now() // when the hot key was last set
	log.Printf("✅ connected to %s; sending traffic (press Ctrl+C to stop)...", endpoint)

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	start := time.Now()
	var ticks, failed int
	for {
		select {
		case <-ticker.C:
			if sigCtx.Err() != nil {
				continue // Ctrl+C came during the last round: stop instead of starting another
			}
			ticks++
			if !tick(ctx, client, ticks, keyPrefix, hotKey, &hotKeySet) {
				failed++
			}
			if ticks%300 == 0 {
				log.Printf("[Elapsed: %v] %d rounds, %d failed", time.Since(start).Round(time.Second), ticks, failed)
			}
		case <-sigCtx.Done():
			log.Printf("Stopping: %d rounds, %d failed in %v", ticks, failed, time.Since(start).Round(time.Second))
			return nil
		}
	}
}

// roundTimeout limits one round of commands. Without it, a network outage would keep
// rueidis retrying the reads indefinitely, so the loop could neither count the failure nor
// notice Ctrl+C, and the last metrics and spans would never be sent.
const roundTimeout = 5 * time.Second

// hotKeyRefresh is how often the hot key is set again, well within its 1-hour expiry. It is a
// time rather than a number of rounds, because a slow round can take up to roundTimeout.
const hotKeyRefresh = 10 * time.Minute

// setHotKey writes the key that every round reads through the client-side cache. It expires
// after an hour, so a stopped copy leaves nothing behind.
func setHotKey(ctx context.Context, client rueidis.Client, hotKey string) error {
	return client.Do(ctx, client.B().Set().Key(hotKey).Value("hot").Ex(time.Hour).Build()).Error()
}

// tick sends one round of commands and reports whether all of them worked. hotKeySet is when
// the hot key was last set: once hotKeyRefresh has passed, tick sets it again, and a failed
// refresh is tried again in the next round.
func tick(ctx context.Context, client rueidis.Client, n int, keyPrefix, hotKey string, hotKeySet *time.Time) bool {
	ctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	ok := true
	if time.Since(*hotKeySet) >= hotKeyRefresh { // set the hot key again before it expires
		if err := setHotKey(ctx, client, hotKey); err != nil {
			log.Printf("❌ refreshing the hot key failed: %v", err)
			ok = false
		} else {
			*hotKeySet = time.Now()
		}
	}
	key := keyPrefix + strconv.Itoa(n%100)
	val := strconv.Itoa(n)
	if err := client.Do(ctx, client.B().Set().Key(key).Value(val).Ex(time.Minute).Build()).Error(); err != nil {
		log.Printf("❌ SET failed: %v", err)
		ok = false
	}
	if got, err := client.Do(ctx, client.B().Get().Key(key).Build()).ToString(); err != nil || got != val {
		log.Printf("❌ GET failed or returned the wrong value: %v", err)
		ok = false
	}
	if err := client.DoCache(ctx, client.B().Get().Key(hotKey).Cache(), 30*time.Second).Error(); err != nil {
		log.Printf("❌ cached GET failed: %v", err)
		ok = false
	}
	if err := client.Do(ctx, client.B().Get().Key("otel-e2e:missing").Build()).Error(); !rueidis.IsRedisNil(err) {
		log.Printf("❌ GET of a missing key: got %v, want a nil reply", err)
		ok = false
	}
	return ok
}
