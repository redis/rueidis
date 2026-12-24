# Benchmarking

rueidis has two kinds of benchmarks: the built-in benchmarks that CI runs on pull requests and on `main`, and a client comparison against go-redis and GLIDE behind the README's benchmark section. This guide shows how to run both and how to compare results.

## Built-in benchmarks

The benchmarks are in `bench_e2e_test.go`: `BenchmarkClient_Do`, `BenchmarkClient_Do_Parallelism` and `BenchmarkClient_DoMulti`. They run against a Redis server on `127.0.0.1:6379`. CI runs them through `.github/scripts/bench.sh`, which keeps the benchmark list, the server startup and the report format in one place:

| Workflow | When | What it does |
|---|---|---|
| `.github/workflows/benchmark-pr.yml` | Pull requests that change Go code or the benchmark tooling | Runs the base and the head of the PR in alternating rounds and writes a [benchstat](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat) comparison to the job summary. Slowdowns above 10% are flagged |
| `.github/workflows/benchmark-main.yml` | Pushes to `main` that change Go code or the benchmark tooling. Skipped when the `DISABLE_BENCHMARKS` repository variable is `true` or the `gh-pages` branch doesn't exist | Records the results on the `gh-pages` branch, which feeds the benchmark dashboard |

### Run them locally

You need Docker (for the server) and benchstat, at the version the workflows pin:

```sh
go install golang.org/x/perf/cmd/benchstat@v0.0.0-20260908200009-22c9c6c9d4da
export PATH="$(go env GOPATH)/bin:$PATH"
```

From the root of a rueidis checkout:

```sh
.github/scripts/bench.sh start-redis             # docker compose up -d redis, then waits for PONG
.github/scripts/bench.sh run main /tmp/bench.txt  # 10 samples of each benchmark
docker compose rm -sfv redis                     # stop and remove only the benchmark server
```

If the Compose `redis` service was already running, `start-redis` uses it as it is, and `docker compose rm` (here and below) removes it; leave that command out to keep it.

`run main` runs `go test -bench` with `-benchmem` and `-count 10`. `BENCH_SAMPLES` changes the number of samples and `BENCH_TIMEOUT` the time limit (30m by default).

### Compare two versions

To see whether a change makes rueidis faster or slower, check out both versions side by side and let `bench.sh` run them the way the PR workflow does. `run pr` needs GNU `timeout`, which macOS doesn't include: install coreutils (for example `brew install coreutils`) and run `export PATH="$(brew --prefix)/opt/coreutils/libexec/gnubin:$PATH"` first.

```sh
git worktree add --detach /tmp/base origin/main   # the version to compare against
.github/scripts/bench.sh start-redis
.github/scripts/bench.sh run pr /tmp/base . /tmp/bench-cmp
.github/scripts/bench.sh report pr /tmp/bench-cmp
docker compose rm -sfv redis
git worktree remove /tmp/base
```

`run pr` builds both test binaries with the same copy of `bench_e2e_test.go` and alternates between them, so a busy machine affects both sides alike. If the base doesn't build with the head's copy, `run pr` falls back to the base's own copy (or none) and the report says so in a note; benchmarks that differ between the two copies aren't compared like for like. `report pr` prints the benchstat table; `REGRESSION_THRESHOLD` changes the 10% limit for flagging a slowdown.

## Client comparison with go-redis and GLIDE

The comparison in the README ("Benchmark Comparison with go-redis and GLIDE") was measured on one machine with the scripts in the [go-client-benchmark](https://github.com/mnalawade-10/valkey-go-gcp/tree/go-client-benchmark) branch. That branch also has the raw results, the tables and the charts, with checksums. The throughput numbers come from the [rueidis-benchmark](https://github.com/rueian/rueidis-benchmark) harness, updated to today's clients; latency and client-side caching come from the scripts in that branch.

### One-time setup

```sh
docker pull valkey/valkey:9.0-alpine
docker pull redislabs/memtier_benchmark:2.6.1
# The benchstat version used for the recorded results, kept apart from the one CI pins
GOBIN=$HOME/tools/benchstat-20261117 go install golang.org/x/perf/cmd/benchstat@v0.0.0-20261117185222-4febdb082b2c
export BENCHSTAT=$HOME/tools/benchstat-20261117/benchstat
```

### Run it

```sh
git clone --single-branch --branch go-client-benchmark https://github.com/mnalawade-10/valkey-go-gcp.git go-client-benchmark
cd go-client-benchmark/scripts
export TAG=official-$(date -u +%Y%m%d)   # names the results; the summary below reuses it
IMAGE=valkey/valkey@sha256:139d21c97b1a956e42e29b1e4ede4752a6ff52d1a0db9ef0ff4954a570f23976 GOTOOLCHAIN=go1.27.3 ./run_all.sh
python3 summarize_official.py "$TAG" > summary.md
./servers.sh down   # stop the Valkey servers the run started
```

The whole run takes about 6 hours. `PARTS="l1 rates stale" ./run_all.sh` runs only the parts behind the README's tables: throughput (`l1`), latency at fixed request rates (`rates`) and reads through each client's cache (`stale`). The `DoCache` hit-rate table comes from a separate run with a `FLUSHALL` before each run; the branch's README has the command. It also lists every part, from the server's own capacity to cluster, TLS and failover runs.

### Get comparable numbers

- **Use a 24-vCPU machine where CPUs n and n+12 are the two threads of one core** (`cat /sys/devices/system/cpu/cpu0/topology/thread_siblings_list` must print `0,12`). The scripts pin the server and the clients to separate cores with that layout.
- **Pin the server image and the Go version,** as in the run command above, and keep the machine otherwise idle.
- **Compare with benchstat, file by file,** against the recorded results. Lines marked `~` show no statistically significant difference.

You should get the same picture, not the same numbers: which client is faster where stays the same, but absolute throughput and latency depend on the machine. On the same kind of machine, expect most results within about 5–10%.

## Tips for any benchmark

- **Take at least 10 samples** (`-count 10`) and compare them with benchstat instead of comparing single runs.
- **Compare like with like:** the same machine, Go version, server version and settings on both sides.
- **Start each run from the same server state.** Earlier runs can leave state that slows later ones. For example, `DoCache` runs fill the server's client-tracking table (up to `tracking-table-max-keys`), so run `FLUSHALL` on the benchmark server before each client-side caching run. `FLUSHALL` deletes every key, so never run it on a server that holds other data.
- **Check the server isn't the limit.** With many goroutines, a single Redis server can become the bottleneck, and every client then looks the same.
