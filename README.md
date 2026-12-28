# rueidis

[![Go Reference](https://pkg.go.dev/badge/github.com/redis/rueidis.svg)](https://pkg.go.dev/github.com/redis/rueidis)
[![CircleCI](https://dl.circleci.com/status-badge/img/gh/redis/rueidis/tree/main.svg?style=shield)](https://dl.circleci.com/status-badge/redirect/gh/redis/rueidis/tree/main)
[![Go Report Card](https://goreportcard.com/badge/github.com/redis/rueidis)](https://goreportcard.com/report/github.com/redis/rueidis)
[![codecov](https://codecov.io/gh/redis/rueidis/branch/master/graph/badge.svg?token=wGTB8GdY06)](https://codecov.io/gh/redis/rueidis)

A fast Golang Redis client that does auto pipelining and supports server-assisted client-side caching.

## Features

- [Auto pipelining for non-blocking redis commands](#auto-pipelining)
- [Server-assisted client-side caching](#server-assisted-client-side-caching)
- [Generic Object Mapping with client-side caching](./om)
- [Cache-Aside pattern with client-side caching](./rueidisaside)
- [Distributed Locks with client-side caching](./rueidislock)
- [Distributed Rate Limiting (GCRA & Fixed Window)](./rueidislimiter)
- [Helpers for writing tests with rueidis mock](./mock)
- [OpenTelemetry integration](./rueidisotel)
- [Hooks and other integrations](./rueidishook)
- [Google Cloud Memorystore integration with native IAM authentication](./rueidisgcp)
- [Go-redis like API adapter](./rueidiscompat) by [@418Coffee](https://github.com/418Coffee)
- [Go-redis redis_rate parity adapter](./rueidiscompatrate)
- Pub/Sub, Sharded Pub/Sub, Streams
- Redis Cluster, Sentinel, RedisJSON, RedisBloom, RediSearch, RedisTimeseries, etc.
- [Probabilistic Data Structures without Redis Stack](./rueidisprob)
- [Availability zone affinity routing](#availability-zone-affinity-routing)

---

## Getting Started

```golang
package main

import (
  "context"
  "github.com/redis/rueidis"
)

func main() {
  client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
  if err != nil {
    panic(err)
  }
  defer client.Close()

  ctx := context.Background()
  // SET key val NX
  err = client.Do(ctx, client.B().Set().Key("key").Value("val").Nx().Build()).Error()
  // HGETALL hm
  hm, err := client.Do(ctx, client.B().Hgetall().Key("hm").Build()).AsStrMap()
}
```

Check out more examples: [Command Response Cheatsheet](https://github.com/redis/rueidis#command-response-cheatsheet)

## Developer Friendly Command Builder

`client.B()` is the builder entry point to construct a redis command:

![Developer friendly command builder](https://user-images.githubusercontent.com/2727535/209358313-39000aee-eaa4-42e1-9748-0d3836c1264f.gif)\
<sub>_Recorded by @FZambia [Improving Centrifugo Redis Engine throughput and allocation efficiency with Rueidis Go library
](https://centrifugal.dev/blog/2022/12/20/improving-redis-engine-performance)_</sub>

Once a command is built, use either `client.Do()` or `client.DoMulti()` to send it to redis.

**You ❗️SHOULD NOT❗️ reuse the command to another `client.Do()` or `client.DoMulti()` call because it has been recycled to the underlying `sync.Pool` by default.**

To reuse a command, use `Pin()` after `Build()` and it will prevent the command from being recycled.

## [Pipelining](https://redis.io/docs/latest/develop/using-commands/pipelining/)

### Auto Pipelining

All concurrent non-blocking redis commands (such as `GET`, `SET`) are automatically pipelined by default,
which reduces the overall round trips and system calls and gets higher throughput. You can easily get the benefit
of [pipelining technique](https://redis.io/docs/latest/develop/using-commands/pipelining/) by just calling `client.Do()` from multiple goroutines concurrently.
For example:

```go
func BenchmarkPipelining(b *testing.B, client rueidis.Client) {
  // the below client.Do() operations will be issued from
  // multiple goroutines and thus will be pipelined automatically.
  b.RunParallel(func(pb *testing.PB) {
    for pb.Next() {
      client.Do(context.Background(), client.B().Get().Key("k").Build()).ToString()
    }
  })
}
```

### Benchmark Comparison with go-redis and GLIDE

rueidis had the highest throughput of the three clients in every case below. With 640 goroutines on a single server, it handled about 15 times the commands of go-redis, and 2.3 times go-redis with its experimental auto-pipelining. At a fixed, moderate request rate, its p99 latency was about the same as go-redis's, or lower.

**Throughput:** SET with 64-byte values on 1,024 keys, in commands per second, measured with [rueidis-benchmark](https://github.com/rueian/rueidis-benchmark), the harness behind this section's original chart, updated to today's clients.

| Goroutines | rueidis | go-redis | go-redis auto-pipelining | GLIDE |
| :--- | ---: | ---: | ---: | ---: |
| Single server, 10 | 74k | 54k | 59k | 36k |
| Single server, 80 | 300k | 55k | 175k | 38k |
| Single server, 640 | 853k | 55k | 370k | 37k |
| 3-node cluster, 40 | 266k | 148k | 111k | 34k |
| 3-node cluster, 160 | 851k | 157k | 241k | 43k |
| 3-node cluster, 960 | 1,896k | 158k | 461k | 43k |

![Throughput of rueidis, go-redis, go-redis with auto-pipelining and GLIDE: SET with 64-byte values on 1,024 keys](https://raw.githubusercontent.com/mnalawade-10/valkey-go-gcp/f41f7192f6839dd1d8bce2e41156afc6a187dd35/charts/throughput.png)

**p99 latency at a fixed request rate:** single server, 80% GET and 20% SET with 100-byte values.

| Requests per second | rueidis | go-redis | go-redis auto-pipelining | GLIDE |
| :--- | ---: | ---: | ---: | ---: |
| 2,000 | 0.38 ms | 0.37 ms | 2.64 ms | 0.52 ms |
| 10,000 | 0.35 ms | 0.47 ms | 2.59 ms | 0.40 ms |
| 20,000 | 0.22 ms | 0.28 ms | 2.79 ms | 0.56 ms |

![p99 latency of rueidis, go-redis, go-redis with auto-pipelining and GLIDE at 2,000, 10,000 and 20,000 requests per second](https://raw.githubusercontent.com/mnalawade-10/valkey-go-gcp/f41f7192f6839dd1d8bce2e41156afc6a187dd35/charts/latency.png)

How it was measured: on Nov 23, 2026, on a 24-vCPU VM (AMD EPYC 7B12) with Valkey 9.0.8 in Docker (host networking), the server and the benchmark pinned to separate CPU cores, Go 1.27.3, medians of 10 runs. Clients: rueidis v1.0.80, go-redis v9.23.0 (out of the box, and separately with auto-pipelining) and GLIDE for Go v2.6.1. They use their default settings, except that in the throughput test GLIDE's request timeout is 5 seconds, so slow replies don't count as errors. Absolute numbers depend on the machine: go-redis without auto-pipelining sends one command per round trip on each connection, so here it stays near the server's limit of about 52,000 such commands per second.

Benchmark source code and raw results: https://github.com/mnalawade-10/valkey-go-gcp/tree/go-client-benchmark

A benchmark result performed on two GCP n2-highcpu-2 machines also shows that rueidis can achieve higher throughput with lower latencies: https://github.com/redis/rueidis/pull/93

### Disable Auto Pipelining

While auto pipelining maximizes throughput, it relies on additional goroutines to process requests and responses and may add some latencies due to goroutine scheduling and head of line blocking.

You can avoid this by setting `DisableAutoPipelining` to true, then it will switch to connection pooling approach and serve each request with dedicated connection on the same goroutine.

When `DisableAutoPipelining` is set to true, you can still send commands for auto pipelining with `ToPipe()`:

```golang
cmd := client.B().Get().Key("key").Build().ToPipe()
client.Do(ctx, cmd)
```

This allows you to use connection pooling approach by default but opt-in auto pipelining for a subset of requests.

### Manual Pipelining

Besides auto pipelining, you can also pipeline commands manually with `DoMulti()`:

```golang
cmds := make(rueidis.Commands, 0, 10)
for i := 0; i < 10; i++ {
    cmds = append(cmds, client.B().Set().Key("key").Value("value").Build())
}
for _, resp := range client.DoMulti(ctx, cmds...) {
    if err := resp.Error(); err != nil {
        panic(err)
    }
}
```

When using `DoMulti()` to send multiple commands, the original commands are recycled after execution by default.
If you need to reference them afterward (e.g. to retrieve the key), use the `Pin()` method to prevent recycling.

```golang
// Create pinned commands to preserve them from being recycled
cmds := make(rueidis.Commands, 0, 10)
for i := 0; i < 10; i++ {
  cmds = append(cmds, client.B().Get().Key(strconv.Itoa(i)).Build().Pin())
}

// Execute commands and process responses
for i, resp := range client.DoMulti(context.Background(), cmds...) {
  fmt.Println(resp.ToString()) // this is the result
  fmt.Println(cmds[i].Commands()[1]) // this is the corresponding key
}
```

Alternatively, you can use the `MGet` and `MGetCache` helper functions to easily map keys to their corresponding responses.

```golang
val, err := rueidis.MGet(client, ctx, []string{"k1", "k2"})
k1 := val["k1"]
fmt.Println(k1.ToString()) // this is the k1 value
```

## [Server-Assisted Client-Side Caching](https://redis.io/docs/latest/develop/clients/client-side-caching/)

The opt-in mode of [server-assisted client-side caching](https://redis.io/docs/latest/develop/clients/client-side-caching/) is enabled by default and can be used by calling `DoCache()` or `DoMultiCache()` with client-side TTLs specified.

```golang
client.DoCache(ctx, client.B().Hmget().Key("mk").Field("1", "2").Cache(), time.Minute).ToArray()
client.DoMultiCache(ctx,
    rueidis.CT(client.B().Get().Key("k1").Cache(), 1*time.Minute),
    rueidis.CT(client.B().Get().Key("k2").Cache(), 2*time.Minute))
```

Cached responses, including Redis Nils, will be invalidated either when being notified by redis servers or when their client-side TTLs are reached. See https://github.com/redis/rueidis/issues/534 for more details.

### Benchmark

Server-assisted client-side caching can dramatically boost latencies and throughput just like **having a redis replica right inside your application**.

**Reads through each client's cache:** 100 hot keys on a single server, each updated every 100 ms by a writer, and 8 goroutines reading random keys through each client's cache for 10 seconds, with a 60-second cache TTL. A read is stale if it returns a version older than one whose write was already acknowledged when the read started.

| Client | Reads per second | Read p99 | Stale reads | Longest stale read |
| :--- | ---: | ---: | ---: | ---: |
| rueidis `DoCache` | 7.2M | 1.6 µs | 0.02% | 1 ms |
| go-redis client-side cache (experimental) | 4.5M | 3.4 µs | 2.29% | 11 ms |
| GLIDE cache, server-assisted (opt-in) | 92k | 264 µs | 0.09% | 1 ms |
| GLIDE cache, time-based (default) | 94k | 224 µs | 99.50% | 10 s, the whole test |
| rueidis without a cache | 64k | 236 µs | 0% | none |

![Reads per second and stale reads through the client-side caches of rueidis, go-redis and GLIDE](https://raw.githubusercontent.com/mnalawade-10/valkey-go-gcp/f41f7192f6839dd1d8bce2e41156afc6a187dd35/charts/cache_clients.png)

**`DoCache` against `Do` at fixed hit rates:** reads of 100-byte values on a single server, with a set share of them going to 1,000 hot keys and the rest to keys that don't exist. Before each run, the server was emptied with `FLUSHALL` and the keys were loaded again.

| Hits | In flight | `Do`: requests per second | `DoCache`: requests per second | `Do`: p99 | `DoCache`: p99 |
| :--- | ---: | ---: | ---: | ---: | ---: |
| 50% | 1 | 15k | 15k | 0.14 ms | 0.31 ms |
| 50% | 10 | 72k | 107k | 0.28 ms | 0.35 ms |
| 50% | 100 | 329k | 310k | 0.61 ms | 1.22 ms |
| 90% | 1 | 15k | 68k | 0.14 ms | 0.20 ms |
| 90% | 10 | 72k | 481k | 0.28 ms | 0.26 ms |
| 90% | 100 | 333k | 1,201k | 0.60 ms | 1.32 ms |
| 99% | 1 | 15k | 342k | 0.15 ms | 0.09 ms |
| 99% | 10 | 71k | 2,163k | 0.29 ms | 0.12 ms |
| 99% | 100 | 331k | 3,315k | 0.60 ms | 0.45 ms |

![Requests per second of rueidis's DoCache against Do at 50%, 90% and 99% cache hits](https://raw.githubusercontent.com/mnalawade-10/valkey-go-gcp/450569e1885c40205ffa04b41c7f504767f46fda/charts/cache_hit_rates.png)

At 90% and 99% hits, `DoCache` served 3.6 to 30 times the requests of `Do`. At 50% hits, it served about as many with 1 request in flight, 49% more with 10 and 6% fewer with 100, and its p99 was higher. A miss costs more than a plain read: rueidis sends it as `CLIENT CACHING YES`, `MULTI`, `PTTL`, `GET` and `EXEC`, and the server starts tracking the key.

The server tracks up to 1,000,000 keys by default (`tracking-table-max-keys`). Past that, it evicts tracked keys and sends invalidations for them, which makes each miss cost more: without the `FLUSHALL`, the misses filled the table during the first `DoCache` run, and at 50% hits with 100 in flight, `DoCache` served 175k requests per second instead of 310k.

The hit-rate rows were measured on Dec 11, 2026, on the same machine and with the same client versions; the rest was measured in the same run as the benchmark comparison above. go-redis's client-side cache is experimental in v9.23.0. Benchmark source code and raw results: https://github.com/mnalawade-10/valkey-go-gcp/tree/go-client-benchmark

### Client-Side Caching Helpers

Use `CacheTTL()` to check the remaining client-side TTL in seconds:

```golang
client.DoCache(ctx, client.B().Get().Key("k1").Cache(), time.Minute).CacheTTL() == 60
```

Use `IsCacheHit()` to verify if the response came from the client-side memory:

```golang
client.DoCache(ctx, client.B().Get().Key("k1").Cache(), time.Minute).IsCacheHit() == true
```

If the OpenTelemetry is enabled by the `rueidisotel.NewClient(option)`, then there are also two metrics instrumented:

- rueidis_do_cache_miss
- rueidis_do_cache_hits

In that case, `rueidis_command_duration_seconds` samples from `DoCache`/`DoMultiCache` are tagged with a `db.cache.source` attribute (`local` or `remote`) so you can tell which operations were executed against valkey and which were served from the client-side memory.

### MGET/JSON.MGET Client-Side Caching Helpers

`rueidis.MGetCache` and `rueidis.JsonMGetCache` are handy helpers fetching multiple keys across different slots through the client-side caching.
They will first group keys by slot to build `MGET` or `JSON.MGET` commands respectively and then send requests with only cache missed keys to redis nodes.

### Broadcast Mode Client-Side Caching

Although the default is opt-in mode, you can use broadcast mode by specifying your prefixes in `ClientOption.ClientTrackingOptions`:

```go
client, err := rueidis.NewClient(rueidis.ClientOption{
  InitAddress:           []string{"127.0.0.1:6379"},
  ClientTrackingOptions: []string{"PREFIX", "prefix1:", "PREFIX", "prefix2:", "BCAST"},
})
if err != nil {
  panic(err)
}
client.DoCache(ctx, client.B().Get().Key("prefix1:1").Cache(), time.Minute).IsCacheHit() == false
client.DoCache(ctx, client.B().Get().Key("prefix1:1").Cache(), time.Minute).IsCacheHit() == true
```

Please make sure that commands passed to `DoCache()` and `DoMultiCache()` are covered by your prefixes.
Otherwise, their client-side cache will not be invalidated by redis.

### Client-Side Caching with Cache Aside Pattern

Cache-Aside is a widely used caching strategy.
[rueidisaside](https://github.com/redis/rueidis/blob/main/rueidisaside/README.md) can help you cache data into your client-side cache backed by Redis. For example:

```go
client, err := rueidisaside.NewClient(rueidisaside.ClientOption{
    ClientOption: rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}},
})
if err != nil {
    panic(err)
}
val, err := client.Get(context.Background(), time.Minute, "mykey", func(ctx context.Context, key string) (val string, err error) {
    if err = db.QueryRowContext(ctx, "SELECT val FROM mytab WHERE id = ?", key).Scan(&val); err == sql.ErrNoRows {
        val = "_nil_" // cache nil to avoid penetration.
        err = nil     // clear err in case of sql.ErrNoRows.
    }
    return
})
// ...
```

Please refer to the full example at [rueidisaside](https://github.com/redis/rueidis/blob/main/rueidisaside/README.md).

### Disable Client-Side Caching

You can disable client-side caching by setting `ClientOption.DisableCache` to `true`.
This will also fall back `client.DoCache()` and `client.DoMultiCache()` to `client.Do()` and `client.DoMulti()`.

## Context Cancellation

`client.Do()`, `client.DoMulti()`, `client.DoCache()`, and `client.DoMultiCache()` can return early if the context deadline is reached.

```golang
ctx, cancel := context.WithTimeout(context.Background(), time.Second)
defer cancel()
client.Do(ctx, client.B().Set().Key("key").Value("val").Nx().Build()).Error() == context.DeadlineExceeded
```

Please note that though operations can return early, the command is likely sent already.

### Canceling a Context Before Its Deadline

Manually canceling a context is only work in pipeline mode, as it requires an additional goroutine to monitor the context.
Pipeline mode will be started automatically when there are concurrent requests on the same connection, but you can start it in advance with `ClientOption.AlwaysPipelining`
to make sure manually cancellation is respected, especially for blocking requests which are sent with a dedicated connection where pipeline mode isn't started.

### Disable Auto Retry

All read-only commands are automatically retried on failures by default before their context deadlines exceeded.
You can disable this by setting `DisableRetry` or adjust the number of retries and durations between retries using `RetryDelay` function.

### Retryable Commands

Write commands can set Retryable to automatically retried on failures like read-only commands. Make sure you only use this feature with idempotent operations.

```golang
client.Do(ctx, client.B().Set().Key("key").Value("val").Build().ToRetryable())
client.DoMulti(ctx, client.B().Set().Key("key").Value("val").Build().ToRetryable())
```

## Pub/Sub

To receive messages from channels, `client.Receive()` should be used. It supports `SUBSCRIBE`, `PSUBSCRIBE`, and Redis 7.0's `SSUBSCRIBE`:

```golang
err = client.Receive(context.Background(), client.B().Subscribe().Channel("ch1", "ch2").Build(), func(msg rueidis.PubSubMessage) {
    // Handle the message. If you need to perform heavy processing or issue
    // additional commands, do that in a separate goroutine to avoid
    // blocking the pipeline, e.g.:
    //   go func() {
    //       // long work or client.Do(...)
    //   }()
})
```

The provided handler will be called with the received message.

It is important to note that `client.Receive()` will keep blocking until returning a value in the following cases:

1. return `nil` when receiving any unsubscribe/punsubscribe message related to the provided `subscribe` command, including `sunsubscribe` messages caused by slot migrations.
2. return `rueidis.ErrClosing` when the client is closed manually.
3. return `ctx.Err()` when the `ctx` is done.
4. return non-nil `err` when the provided `subscribe` command fails.

While the `client.Receive()` call is blocking, the `Client` is still able to accept other concurrent requests,
and they are sharing the same TCP connection. If your message handler may take some time to complete, it is recommended
to use the `client.Receive()` inside a `client.Dedicated()` for not blocking other concurrent requests.

#### Subscription confirmations

Use `rueidis.WithOnSubscriptionHook` when you need to observe subscribe / unsubscribe confirmations that the server sends during the lifetime of a `client.Receive()`.

The hook can be triggered multiple times because the `client.Receive()` may automatically reconnect and resubscribe.

```go
ctx := rueidis.WithOnSubscriptionHook(context.Background(), func(s rueidis.PubSubSubscription) {
    // This hook runs in the pipeline goroutine. If you need to perform
    // heavy work or invoke additional commands, do it in another
    // goroutine to avoid blocking the pipeline, for example:
    //   go func() {
    //       // long work or client.Do(...)
    //   }()
    fmt.Printf("%s %s (count %d)\n", s.Kind, s.Channel, s.Count)
})

err := client.Receive(ctx, client.B().Subscribe().Channel("news").Build(), func(m rueidis.PubSubMessage) {
    // ...
})
```

#### Cleanup on Receive return

Note that `client.Receive()` doesn't unsubscribe channels automatically when it is about to return. Use `rueidis.WithOnReceiveReturnHook` if you need to execute cleanup commands (e.g., `UNSUBSCRIBE`) on the underlying connection.

```go
ctx, cancel := context.WithCancel(context.Background())

ctx = rueidis.WithOnReceiveReturnHook(ctx, func(err error, client rueidis.CommandClient) error {
  if errors.Is(err, context.Canceled) {
    // Send UNSUBSCRIBE command to the connection
    return client.Do(context.Background(), client.B().Unsubscribe().Channel("news").Build()).Error()
  }
  return err
})

err := client.Receive(ctx, client.B().Subscribe().Channel("news").Build(), func(m rueidis.PubSubMessage) {
  // Handle message
  cancel() // trigger context cancellation to return from Receive
})
```

### Alternative PubSub Hooks

The `client.Receive()` requires users to provide a subscription command in advance.
There is an alternative `Dedicatedclient.SetPubSubHooks()` that allows users to subscribe/unsubscribe channels later.

```golang
c, cancel := client.Dedicate()
defer cancel()

wait := c.SetPubSubHooks(rueidis.PubSubHooks{
  OnMessage: func(m rueidis.PubSubMessage) {
    // Handle the message. If you need to perform heavy processing or issue
    // additional commands, do that in a separate goroutine to avoid
    // blocking the pipeline, e.g.:
    //   go func() {
    //       // long work or client.Do(...)
    //   }()
  },
})
c.Do(ctx, c.B().Subscribe().Channel("ch").Build())
err := <-wait // disconnected with err
```

If the hooks are not nil, the above `wait` channel is guaranteed to be closed when the hooks will not be called anymore,
and produce at most one error describing the reason. Users can use this channel to detect disconnection.

## CAS Transaction

To do a [CAS Transaction](https://redis.io/docs/interact/transactions/#optimistic-locking-using-check-and-set) (`WATCH` + `MULTI` + `EXEC`), a dedicated connection should be used because there should be no
unintentional write commands between `WATCH` and `EXEC`. Otherwise, the `EXEC` may not fail as expected.

```golang
client.Dedicated(func(c rueidis.DedicatedClient) error {
    // watch keys first
    c.Do(ctx, c.B().Watch().Key("k1", "k2").Build())
    // perform read here
    c.Do(ctx, c.B().Mget().Key("k1", "k2").Build())
    // perform write with MULTI EXEC
    c.DoMulti(
        ctx,
        c.B().Multi().Build(),
        c.B().Set().Key("k1").Value("1").Build(),
        c.B().Set().Key("k2").Value("2").Build(),
        c.B().Exec().Build(),
    )
    return nil
})

```

Or use `Dedicate()` and invoke `cancel()` when finished to put the connection back to the pool.

```golang
c, cancel := client.Dedicate()
defer cancel()

c.Do(ctx, c.B().Watch().Key("k1", "k2").Build())
// do the rest CAS operations with the `client` who occupies a connection
```

However, occupying a connection is not good in terms of throughput. It is better to use [Lua script](#lua-script) to perform
optimistic locking instead.

## Lua Script

The `NewLuaScript` or `NewLuaScriptReadOnly` will create a script which is safe for concurrent usage.

When calling the `script.Exec`, it will try sending `EVALSHA` first and fall back to `EVAL` if the server returns `NOSCRIPT`.

```golang
script := rueidis.NewLuaScript("return {KEYS[1],KEYS[2],ARGV[1],ARGV[2]}")
// the script.Exec is safe for concurrent call
list, err := script.Exec(ctx, client, []string{"k1", "k2"}, []string{"a1", "a2"}).ToArray()
```

## Streaming Read

`client.DoStream()` and `client.DoMultiStream()` can be used to send large redis responses to an `io.Writer`
directly without allocating them to the memory. They work by first sending commands to a dedicated connection acquired from a pool,
then directly copying the response values to the given `io.Writer`, and finally recycling the connection.

```go
type drainingWriter struct {
    io.Writer
    err error
}

func (w *drainingWriter) Write(p []byte) (int, error) {
    if w.err == nil {
        n, err := w.Writer.Write(p)
        if err == nil && n != len(p) {
            err = io.ErrShortWrite
        }
        w.err = err
    }
    return len(p), nil // Keep consuming Redis replies after a write failure.
}

func streamValues(ctx context.Context, client rueidis.Client, a, b string, dst io.Writer) error {
    s := client.DoMultiStream(ctx, client.B().Get().Key(a).Build(), client.B().Get().Key(b).Build())
    if err := s.Error(); err != nil {
        return err
    }
    w := &drainingWriter{Writer: dst}
    for s.HasNext() {
        if _, err := s.WriteTo(w); err != nil && !rueidis.IsRedisNil(err) && w.err == nil {
            w.err = err
        }
    }
    return w.err
}
```

Use keys in the same cluster slot, for example `a{slot1}` and `b{slot1}`. The example skips missing keys and returns the first other error. Drain replies while `HasNext()` is true to release the pooled connection; a network or protocol error may close it instead.

Also note that these two methods only work with `string`, `integer`, and `float` redis responses. And `DoMultiStream` currently
does not support pipelining keys across multiple slots when connecting to a redis cluster.

## Memory Consumption Consideration

Each underlying connection in rueidis allocates a ring buffer for pipelining.
Its size is controlled by the `ClientOption.RingScaleEachConn` and the default value is 10 which results into each ring of size 2^10.

If you have many rueidis connections, you may find that they occupy quite an amount of memory.
In that case, you may consider reducing `ClientOption.RingScaleEachConn` to 8 or 9 at the cost of potential throughput degradation.

You may also consider setting the value of `ClientOption.PipelineMultiplex` to `-1`, which will let rueidis use only 1 connection for pipelining to each redis node.

In addition, each connection also allocates read and write buffers to reduce system calls during high concurrency
or large pipelines. These buffers are controlled by:

- `ClientOption.ReadBufferEachConn` (default: 0.5 MiB)
- `ClientOption.WriteBufferEachConn` (default: 0.5 MiB)

You can adjust these values in memory-sensitive environments to lower memory usage, at the cost of potential throughput.

## Instantiating a new Redis Client

You can create a new redis client using `NewClient` and provide several options.

```golang
// Connect to a single redis node:
client, err := rueidis.NewClient(rueidis.ClientOption{
    InitAddress: []string{"127.0.0.1:6379"},
})

// Connect to a standalone redis with replicas
client, err := rueidis.NewClient(rueidis.ClientOption{
    InitAddress: []string{"127.0.0.1:6379"},
    Standalone: rueidis.StandaloneOption{
        // Note that these addresses must be online and cannot be promoted.
        // An example use case is the reader endpoint provided by cloud vendors.
        ReplicaAddress: []string{"reader_endpoint:port"},
    },
    SendToReplicas: func(cmd rueidis.Completed) bool {
        return cmd.IsReadOnly()
    },
})

// Connect to a redis cluster
client, err := rueidis.NewClient(rueidis.ClientOption{
    InitAddress: []string{"127.0.0.1:7001", "127.0.0.1:7002", "127.0.0.1:7003"},
    ShuffleInit: true,
})

// Connect to a redis cluster and use replicas for read operations
client, err := rueidis.NewClient(rueidis.ClientOption{
    InitAddress: []string{"127.0.0.1:7001", "127.0.0.1:7002", "127.0.0.1:7003"},
    SendToReplicas: func(cmd rueidis.Completed) bool {
        return cmd.IsReadOnly()
    },
    ClusterOption: rueidis.ClusterOption{
        // Set this to periodically refresh the cluster topology.
        // Without it, newly added or removed replicas won't be picked up,
        // because the topology is otherwise only refreshed after MOVED replies, errors or closed connections.
        ShardsRefreshInterval: 10 * time.Second,
    },
})
```

Note that scaling the number of replicas on an existing shard (e.g. via ElastiCache modify-replication-group)
neither moves slots nor closes existing connections, so without `ShardsRefreshInterval`
the client never discovers the new replicas and continues reading the old shard.

Requests for a slot whose shard has an online replica but no online primary wait for a primary
until the request context is done or the client closes. `DisableRetry` returns `ErrNoSlot` instead.

When the client follows a `MOVED` redirect from the node that the slot is routed to, it also routes the slot to the
node that the redirect names until the next topology refresh, so that the following commands for the slot go there
directly. With `ReplicaOnly`, where the slot map holds replicas, a `MOVED` reply that names a node the client is
already connected to leaves the route to the refresh. A refresh that is periodic or scheduled after a `MOVED` reply, an
error or a closed connection starts after a random delay that spreads the refreshes of many clients: up to 1s, growing
to 30s in clusters of 1000 nodes, or up to `ShardsRefreshInterval` when that is set and shorter.

```golang
// Connect to sentinels
client, err := rueidis.NewClient(rueidis.ClientOption{
    InitAddress: []string{"127.0.0.1:26379", "127.0.0.1:26380", "127.0.0.1:26381"},
    Sentinel: rueidis.SentinelOption{
        MasterSet: "my_master",
    },
})
// connect to redis node through unix socket
client, err := rueidis.NewClient(rueidis.ClientOption{
    InitAddress: []string{"/run/valkey.sock"},
    DialCtxFn: func(ctx context.Context, s string, d *net.Dialer, c *tls.Config) (conn net.Conn, err error) {
        return d.DialContext(ctx, "unix", s)
    },
})
```

### Redis URL

You can use `ParseURL` or `MustParseURL` to construct a `ClientOption`.

The provided URL must be started with either `redis://`, `rediss://` or `unix://`.

Currently supported url parameters are `db`, `dial_timeout`, `write_timeout`, `addr`, `protocol`, `client_cache`, `client_name`, `max_retries`, and `master_set`.

```go
// connect to a redis cluster
client, err = rueidis.NewClient(rueidis.MustParseURL("redis://127.0.0.1:7001?addr=127.0.0.1:7002&addr=127.0.0.1:7003"))
// connect to a redis node
client, err = rueidis.NewClient(rueidis.MustParseURL("redis://127.0.0.1:6379/0"))
// connect to a redis sentinel
client, err = rueidis.NewClient(rueidis.MustParseURL("redis://127.0.0.1:26379/0?master_set=my_master"))
// connecting to redis node using unix socket
client, err = rueidis.NewClient(rueidis.MustParseURL("unix:///run/redis.conf?db=0"))
```

### Availability Zone Affinity Routing

Starting from Valkey 8.1, Valkey server provides the `availability-zone` information for clients to know where the server is located.
For using this information to route requests to the replica located in the same availability zone,
set the `EnableReplicaAZInfo` option and your `ReadNodeSelector` function with helpers:

- **PreferReplicaNodeSelector**: Prioritizes reading from any replica. Fallback to primary if no replicas are available.
- **AZAffinityNodeSelector**: Prioritizes reading from replicas in the same availability zone, then any replica. Fallback to primary.
- **AZAffinityReplicasAndPrimaryNodeSelector**: Prioritizes reading from replicas in the same availability zone, then primary in the same availability zone, then any replica. Fallback to primary.

For example:
```go
client, err := rueidis.NewClient(rueidis.ClientOption{
  InitAddress:         []string{"address.example.com:6379"},
  EnableReplicaAZInfo: true,
  SendToReplicas: func(cmd rueidis.Completed) bool {
    return cmd.IsReadOnly() && !cmd.NoReply()
  },
  ReadNodeSelector: rueidis.AZAffinityNodeSelector("us-east-1a"),
})
```
You can also implement a custom selector to fit your specific needs:
```go
client, err := rueidis.NewClient(rueidis.ClientOption{
  InitAddress:         []string{"address.example.com:6379"},
  EnableReplicaAZInfo: true,
  SendToReplicas: func(cmd rueidis.Completed) bool {
    return cmd.IsReadOnly() && !cmd.NoReply()
  },
  ReadNodeSelector: func(slot uint16, nodes []rueidis.NodeInfo) int {
    for i, node := range nodes {
      if node.AZ == "us-east-1a" {
        return i // return the index of the replica.
      }
    }
    return -1 // send to the primary.
  },
})
```

On Google Cloud, the `WithZoneAwareReads` option of [rueidisgcp](./rueidisgcp) detects the zone of the caller and sets these options for you.

For deployments that only provide the availability zone via the INFO command (e.g. AWS ElastiCache for Valkey 7.2+), set the `AZFromInfo`
 option as well as `EnableReplicaAZInfo`.

### Google Cloud Memorystore Integration for rueidis

The [rueidisgcp](./rueidisgcp) sub-module connects to [Google Cloud Memorystore for Valkey](https://cloud.google.com/memorystore/docs/valkey/product-overview) with native IAM authentication: OAuth2 access tokens from Application Default Credentials, GKE Workload Identity or a service account key, rotated on live connections. Its Google Cloud dependencies stay inside the sub-module, so `rueidis` itself gains none.

`rueidisgcp.NewClient` takes the same `rueidis.ClientOption` as `rueidis.NewClient`:

```golang
client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
    InitAddress: []string{"10.0.0.15:6379"}, // discovery endpoint
}, rueidisgcp.WithDefaultIAM())
```

See the [rueidisgcp README](./rueidisgcp/README.md) for custom IAM options, the defaults it fills in and the required IAM role.

## Arbitrary Command

If you want to construct commands that are absent from the command builder, you can use `client.B().Arbitrary()`:

```golang
// This will result in [ANY CMD k1 k2 a1 a2]
client.B().Arbitrary("ANY", "CMD").Keys("k1", "k2").Args("a1", "a2").Build()
```

## Working with JSON, Raw `[]byte`, and Vector Similarity Search

The command builder treats all the parameters as Redis strings, which are binary safe. This means that users can store `[]byte`
directly into Redis without conversion. And the `rueidis.BinaryString` helper can convert `[]byte` to `string` without copying. For example:

```golang
client.B().Set().Key("b").Value(rueidis.BinaryString([]byte{...})).Build()
```

Treating all the parameters as Redis strings also means that the command builder doesn't do any quoting, conversion automatically for users.

When working with RedisJSON, users frequently need to prepare JSON strings in Redis strings. And `rueidis.JSON` can help:

```golang
client.B().JsonSet().Key("j").Path("$.myStrField").Value(rueidis.JSON("str")).Build()
// equivalent to
client.B().JsonSet().Key("j").Path("$.myStrField").Value(`"str"`).Build()
```

When working with vector similarity search, users can use `rueidis.VectorString32` and `rueidis.VectorString64` to build queries:

```golang
cmd := client.B().FtSearch().Index("idx").Query("*=>[KNN 5 @vec $V]").
    Params().Nargs(2).NameValue().NameValue("V", rueidis.VectorString64([]float64{...})).
    Dialect(2).Build()
n, resp, err := client.Do(ctx, cmd).AsFtSearch()
```

## Command Response Cheatsheet

While the command builder is developer-friendly, the response parser is a little unfriendly. Developers must know what type of Redis response will be returned from the server beforehand and which parser they should use.

Error Handling:
If an incorrect parser function is chosen, an errParse will be returned. Here's an example using ToArray which demonstrates this scenario:

```golang
// Attempt to parse the response. If a parsing error occurs, check if the error is a parse error and handle it.
// Normally, you should fix the code by choosing the correct parser function.
// For instance, use ToString() if the expected response is a string, or ToArray() if the expected response is an array as follows:
if _, err := client.Do(ctx, client.B().Get().Key("k").Build()).ToArray(); rueidis.IsParseErr(err) {
    fmt.Println("Parsing error:", err)
}
```

It is hard to remember what type of message will be returned and which parsing to use. So, here are some common examples:

```golang
// GET
client.Do(ctx, client.B().Get().Key("k").Build()).ToString()
client.Do(ctx, client.B().Get().Key("k").Build()).AsInt64()
// MGET
client.Do(ctx, client.B().Mget().Key("k1", "k2").Build()).ToArray()
// SET
client.Do(ctx, client.B().Set().Key("k").Value("v").Build()).Error()
// INCR
client.Do(ctx, client.B().Incr().Key("k").Build()).AsInt64()
// HGET
client.Do(ctx, client.B().Hget().Key("k").Field("f").Build()).ToString()
// HMGET
client.Do(ctx, client.B().Hmget().Key("h").Field("a", "b").Build()).ToArray()
// HGETALL
client.Do(ctx, client.B().Hgetall().Key("h").Build()).AsStrMap()
// EXPIRE
client.Do(ctx, client.B().Expire().Key("k").Seconds(1).Build()).AsInt64()
// HEXPIRE
client.Do(ctx, client.B().Hexpire().Key("h").Seconds(1).Fields().Numfields(2).Field("f1", "f2").Build()).AsIntSlice()
// ZRANGE
client.Do(ctx, client.B().Zrange().Key("k").Min("1").Max("2").Build()).AsStrSlice()
// ZRANK
client.Do(ctx, client.B().Zrank().Key("k").Member("m").Build()).AsInt64()
// ZSCORE
client.Do(ctx, client.B().Zscore().Key("k").Member("m").Build()).AsFloat64()
// ZRANGE
client.Do(ctx, client.B().Zrange().Key("k").Min("0").Max("-1").Build()).AsStrSlice()
client.Do(ctx, client.B().Zrange().Key("k").Min("0").Max("-1").Withscores().Build()).AsZScores()
// ZPOPMIN
client.Do(ctx, client.B().Zpopmin().Key("k").Build()).AsZScore()
client.Do(ctx, client.B().Zpopmin().Key("myzset").Count(2).Build()).AsZScores()
// SCARD
client.Do(ctx, client.B().Scard().Key("k").Build()).AsInt64()
// SMEMBERS
client.Do(ctx, client.B().Smembers().Key("k").Build()).AsStrSlice()
// LINDEX
client.Do(ctx, client.B().Lindex().Key("k").Index(0).Build()).ToString()
// LPOP
client.Do(ctx, client.B().Lpop().Key("k").Build()).ToString()
client.Do(ctx, client.B().Lpop().Key("k").Count(2).Build()).AsStrSlice()
// SCAN
client.Do(ctx, client.B().Scan().Cursor(0).Build()).AsScanEntry()
// FT.SEARCH
client.Do(ctx, client.B().FtSearch().Index("idx").Query("@f:v").Build()).AsFtSearch()
// GEOSEARCH
client.Do(ctx, client.B().Geosearch().Key("k").Fromlonlat(1, 1).Bybox(1).Height(1).Km().Build()).AsGeosearch()
```

## Use DecodeSliceOfJSON to Scan Array Result

DecodeSliceOfJSON is useful when you would like to scan the results of an array into a slice of a specific struct.

```golang
type User struct {
  Name string `json:"name"`
}

// Set some values
if err = client.Do(ctx, client.B().Set().Key("user1").Value(`{"name": "name1"}`).Build()).Error(); err != nil {
  return err
}
if err = client.Do(ctx, client.B().Set().Key("user2").Value(`{"name": "name2"}`).Build()).Error(); err != nil {
  return err
}

// Scan MGET results into []*User
var users []*User // or []User is also scannable
if err := rueidis.DecodeSliceOfJSON(client.Do(ctx, client.B().Mget().Key("user1", "user2").Build()), &users); err != nil {
  return err
}

for _, user := range users {
  fmt.Printf("%+v\n", user)
}
/*
&{name:name1}
&{name:name2}
*/
```

### !!!!!! DO NOT DO THIS !!!!!!

Please make sure that all values in the result have the same JSON structures.

```golang
// Set a pure string value
if err = client.Do(ctx, client.B().Set().Key("user1").Value("userName1").Build()).Error(); err != nil {
  return err
}

// Bad
users := make([]*User, 0)
if err := rueidis.DecodeSliceOfJSON(client.Do(ctx, client.B().Mget().Key("user1").Build()), &users); err != nil {
  return err
}
// -> Error: invalid character 'u' looking for the beginning of the value
// in this case, use client.Do(ctx, client.B().Mget().Key("user1").Build()).AsStrSlice()
```

---

## Contributing

Contributions are welcome, including [issues](https://github.com/redis/rueidis/issues), [pull requests](https://github.com/redis/rueidis/pulls), and [discussions](https://github.com/redis/rueidis/discussions).
Contributions mean a lot to us and help us improve this library and the community!

Thanks to all the people who already contributed!

<a href="https://github.com/redis/rueidis/graphs/contributors">
  <img src="https://contributors-img.web.app/image?repo=redis/rueidis" />
</a>

### Generate Command Builders

Command builders are generated based on the definitions in [./hack/cmds](./hack/cmds) by running:

```sh
go generate
```

### Testing

Please use the [./dockertest.sh](./dockertest.sh) script for running test cases locally.
And please try your best to have 100% test coverage on code changes.
