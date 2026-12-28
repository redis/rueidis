# OpenTelemetry Tracing & Connection Metrics

Use `rueidisotel.NewClient` to create a client with OpenTelemetry Tracing and Connection Metrics enabled.
Builtin connection metrics are:
- `rueidis_dial_attempt`: number of dial attempts
- `rueidis_dial_success`: number of successful dials
- `rueidis_dial_conns`: number of connections
- `rueidis_dial_latency`: dial latency in seconds

Client side caching metrics:
- `rueidis_do_cache_miss`: number of cache miss on client side
- `rueidis_do_cache_hits`: number of cache hits on client side

These metrics can include additional labels using `Labeler` (see below).

Pass `rueidisotel.WithCacheMetrics()` to `NewClient` to observe the built-in
client-side caches:

- `rueidis_client_cache_usage_bytes` is the total estimated size of cached entries.
- `rueidis_client_cache_capacity_bytes` is the total configured capacity across live caches.
- `rueidis_client_cache_max_utilization_ratio` is the highest usage-to-capacity ratio of any live cache.

Collection uses `MetricAttrs` and reads local accounting. Expired entries
continue to count until the cache removes them. The client emits these gauges
while at least one built-in cache is live. Use distinct `MetricAttrs` to identify
clients that share a meter provider.

Client side command metrics:
- `rueidis_command_duration_seconds`: histogram of command duration
- `rueidis_command_errors`: number of command errors

`rueidis_command_duration_seconds` samples recorded by `DoCache`/`DoMultiCache` carry a
`db.cache.source` attribute saying where the response(s) came from: `local` (every
result was served from the client-side memory) or `remote` (at least one result needed
the server, including results with errors). An empty `DoMultiCache` call, as well as
plain `Do`/`DoMulti`/... calls, produce samples with no such attribute.

`rueidisotel.WithHistogramOption` sets the bucket boundaries, in seconds, of both latency histograms: `rueidis_command_duration_seconds` and `rueidis_dial_latency`.

```golang
package main

import (
    "context"
    "time"

    "github.com/redis/rueidis"
    "github.com/redis/rueidis/rueidisotel"
    "go.opentelemetry.io/otel/attribute"
)

func main() {
    client, err := rueidisotel.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
    if err != nil {
        panic(err)
    }
    defer client.Close()

    // Basic usage
    ctx := context.Background()
    client.DoCache(ctx, client.B().Get().Key("mykey").Cache(), time.Minute)

    // Add custom labels to cache metrics using Labeler
    // Check if labeler exists in context, create new context only if needed
    bookLabeler, ok := valkeyotel.LabelerFromContext(ctx)
    if !ok {
        ctx = valkeyotel.ContextWithLabeler(ctx, bookLabeler)
    }
    bookLabeler.Add(attribute.String("key_pattern", "book"))
    client.DoCache(ctx, client.B().Get().Key("book:123").Cache(), time.Minute)

    // Track with multiple attributes
    authorLabeler, ok := valkeyotel.LabelerFromContext(ctx)
    if !ok {
        ctx = valkeyotel.ContextWithLabeler(ctx, authorLabeler)
    }
    authorLabeler.Add(
        attribute.String("key_pattern", "author"),
        attribute.String("tenant", "acme"),
    )
    client.DoCache(ctx, client.B().Get().Key("author:456").Cache(), time.Minute)
}
```

See [rueidishook](../rueidishook) if you want more customizations.

To send these metrics to Cloud Monitoring and the traces to Cloud Trace, see [rueidisotelgcp](../rueidisotelgcp).

Note: `rueidisotel.NewClient` is not supported on go1.18 and go1.19 builds. [Reference](https://github.com/redis/rueidis/issues/442#issuecomment-1886993707)