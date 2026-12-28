# Rueidis with Otter

This standalone example replaces Rueidis' default per-connection LRU cache with
an [Otter](https://github.com/maypok86/otter) cache. The dependency is isolated
in this module; applications opt in by supplying `NewCacheStoreFn`:

```go
NewCacheStoreFn: func(rueidis.CacheStoreOption) rueidis.CacheStore {
	return newOtterStore(&otter.Options[string, rueidis.RedisMessage]{MaximumSize: 100_000})
},
```

Run the integration tests and hit-rate comparison against a standalone Redis:

```sh
REDIS_ADDR=127.0.0.1:6379 go test -race -v ./...
```

`TestHitRate` compares the default LRU and Otter at a capacity matched by
probing how many equal-sized responses fit in the LRU's byte budget. Both
caches receive the same workload: repeated hot-key accesses interleaved with
disjoint scans. The comparison reports cache hits, not latency or throughput.
Otter's `MaximumSize` counts stored values. The comparison matches entry
capacity for this workload. Rueidis keeps a separate invalidation index in
`NewSimpleCacheAdapter`. That index can grow as new keys are read and is
outside Otter's entry limit.
