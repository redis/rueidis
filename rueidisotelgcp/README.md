# rueidisotelgcp: rueidis telemetry in Google Cloud

Package `rueidisotelgcp` sends [`rueidisotel`](../rueidisotel)'s metrics to **Cloud Monitoring** and its traces to **Cloud Trace**, with defaults that suit Memorystore for Valkey. One call at startup wires it up.

It uses the standard OpenTelemetry OTLP exporters and Google Cloud's OTLP endpoint, the [Telemetry API](https://cloud.google.com/stackdriver/docs/reference/telemetry/overview) (`telemetry.googleapis.com`), over TLS and with Application Default Credentials. Google's older Go exporters for Cloud Monitoring and Cloud Trace are deprecated.

It is a module of its own, so applications that use only `rueidisotel` don't get its dependencies, such as gRPC and the exporters.

## Quickstart

```go
import "github.com/redis/rueidis/rueidisotelgcp"

tel, err := rueidisotelgcp.Setup(ctx, rueidisotelgcp.Options{
	ServiceName:         "checkout",    // the application: the job label, and the service in Cloud Trace
	MemorystoreInstance: "my-instance", // optional: the redis.instance label on every metric and span
})
if err != nil {
	return err
}
defer tel.Shutdown(context.Background()) // sends the last metrics and spans

client, err := tel.NewClient(rueidis.ClientOption{InitAddress: []string{"10.0.0.15:6379"}})
```

On Compute Engine, GKE and Cloud Run, that's all: the project comes from Application Default Credentials, and the environment, including the location, is detected. The identity needs permission to write metrics and traces; see [Required setup](#required-setup).

`tel.NewClient` is `rueidisotel.NewClient` with `tel.ClientOptions()`; options passed to it win. To build the `rueidis.ClientOption` another way (for example with IAM or Token Auth), pass the result to `tel.NewClient`, or pass `tel.ClientOptions()` to `rueidisotel.NewClient`. Call `Setup` once per process and share `tel` between clients.

## Settings

For each setting, a value in `Options` wins, then the standard OpenTelemetry environment variable, then the default.

| Setting | `Options` field | Environment variable | Default |
|---|---|---|---|
| Project that receives the data | `ProjectID` | `gcp.project_id` in `OTEL_RESOURCE_ATTRIBUTES`, then `GOOGLE_CLOUD_PROJECT` | The project of Application Default Credentials |
| Endpoint | `Endpoint` | — | `telemetry.googleapis.com:443`; see [Endpoints and credentials](#endpoints-and-credentials) |
| Service name (`job` label) | `ServiceName` | `OTEL_SERVICE_NAME`, or `service.name` in `OTEL_RESOURCE_ATTRIBUTES` | `unknown_service:<executable>` |
| ID of this running copy (`instance` label) | `ServiceInstanceID` | `service.instance.id` in `OTEL_RESOURCE_ATTRIBUTES` | A random UUID per process; see [One ID per running copy](#one-id-per-running-copy) |
| Other resource attributes | `ResourceAttributes` | `OTEL_RESOURCE_ATTRIBUTES` | The detected environment |
| Memorystore instance label | `MemorystoreInstance` | — | None |
| Extra labels on rueidis metrics and spans | `MetricAttributes`, `TraceAttributes` | — | None |
| How often metrics are sent | `MetricInterval` | `OTEL_METRIC_EXPORT_INTERVAL` (milliseconds) | 60 s; at least 5 s |
| Share of new traces sampled | `TraceSampleRatio` (negative turns tracing off) | `OTEL_TRACES_SAMPLER` and `OTEL_TRACES_SAMPLER_ARG` | 1%, and always when the parent span is sampled |
| Latency buckets | `LatencyBuckets` | — | 100 µs to 10 s (`DefaultLatencyBuckets()`) |
| The application's own providers | `MeterProvider`, `TracerProvider` | — | Setup creates its own |
| Also install as OpenTelemetry's global providers | `SetGlobal` | — | Off |
| Turn metrics or traces off | — | `OTEL_METRICS_EXPORTER=none`, `OTEL_TRACES_EXPORTER=none` | — |
| Turn everything off | — | `OTEL_SDK_DISABLED=true` | — |

- `ResourceAttributes` win over `OTEL_RESOURCE_ATTRIBUTES`, and `ServiceName`, `ServiceInstanceID` and `ProjectID` win over the same attributes in `ResourceAttributes`.
- `MetricAttributes` and `TraceAttributes` are added next to `redis.instance`, which wins over one with the same key. Keep them few and fixed: each distinct set of values is its own time series. Don't pass `rueidisotel.MetricAttrs` or `rueidisotel.TraceAttrs` to `tel.NewClient`: they replace the attributes that came before them, `redis.instance` included.
- An invalid `OTEL_*` variable counts as unset, except for `OTEL_METRICS_EXPORTER` and `OTEL_TRACES_EXPORTER` (see below). For example, an unknown `OTEL_TRACES_SAMPLER` gets the 1% default, rather than OpenTelemetry's fallback, which samples every trace.
- Command latency gets `LatencyBuckets` only from a `rueidisotel` that includes the `WithHistogramOption` fix for command latency, which ships in the same release as the first `rueidisotelgcp`. With `rueidisotel` v1.0.81 or older, only dial latency gets them, and command latency keeps rueidisotel's default buckets.
- The exporters read the other `OTEL_EXPORTER_OTLP_*` variables as usual: headers (see the quota project below), timeout, compression, and `OTEL_EXPORTER_OTLP_METRICS_DEFAULT_HISTOGRAM_AGGREGATION=base2_exponential_bucket_histogram` for exponential latency histograms instead of fixed buckets. The endpoint, insecure and protocol variables don't apply: Setup always sends OTLP over gRPC and TLS to `Options.Endpoint`.
- `OTEL_METRICS_EXPORTER` and `OTEL_TRACES_EXPORTER` can be `otlp`, the same as unset, or `none`, which turns that signal off. Any other value is an error rather than being ignored. They don't apply to providers passed in `Options`.

**Why every 60 seconds:** it's OpenTelemetry's default. Nothing is sampled: every command is counted and timed in memory, and the interval only says how often the totals are sent. Cloud Monitoring charts work at the minute level, and every send costs one sample or more per time series. Use a shorter interval for tests.

## Endpoints and credentials

Setup sends only to Google, over TLS, with the access token of Application Default Credentials on every request. `Options.Endpoint` chooses the Telemetry API endpoint, as `host` or `host:port`:

| Endpoint | Notes |
|---|---|
| `telemetry.googleapis.com:443` | The default |
| `telemetry.REGION.rep.googleapis.com:443` | A regional endpoint. It stores only the metric points whose location is in its region |
| `telemetry-ENDPOINT.p.googleapis.com:443` | Private Service Connect |

Any other host is an error, so a Google token never goes to a host that isn't Google's. To send to an OpenTelemetry Collector, or to Private Service Connect behind a custom DNS name, create the providers and their exporters yourself and pass them in `Options`; see [Applications that already use OpenTelemetry](#applications-that-already-use-opentelemetry).

**Project and quota project.** Service accounts, as on Compute Engine, GKE and Cloud Run, need nothing more. User credentials (`gcloud auth application-default login`), for example on a laptop, name no project: set `GOOGLE_CLOUD_PROJECT` (or `Options.ProjectID`). They also need a quota project, which the exporters send from `OTEL_EXPORTER_OTLP_HEADERS`:

```bash
export OTEL_EXPORTER_OTLP_HEADERS=x-goog-user-project=PROJECT_ID
```

## One ID per running copy

Google Cloud labels each time series with `instance`, taken from `service.instance.id`. Copies of an application that share an ID write to the same time series, so their points collide. Google refuses some of them with `One or more points were written more frequently than the maximum sampling period configured for the metric`, and what's left mixes the copies' values. A common cause is a fixed `service.instance.id` in the environment of a Kubernetes Deployment, which all its pods share. Setup uses the first one found:

1. `Options.ServiceInstanceID`.
2. `service.instance.id` in `Options.ResourceAttributes` or `OTEL_RESOURCE_ATTRIBUTES`.
3. A random UUID, generated once per process.

The UUID is unique per process, even for processes that share a host and a PID, as containers running as PID 1 do. It stays the same while the process runs, and a restarted process gets a new one. For `instance` values that are readable, or stable across container restarts, set 1 or 2. On GKE, for example, the pod name works. Kubernetes expands `$(POD_NAME)` because `POD_NAME` is defined first, from the downward API:

```yaml
env:
  - name: POD_NAME
    valueFrom:
      fieldRef:
        fieldPath: metadata.name
  - name: OTEL_RESOURCE_ATTRIBUTES
    value: service.instance.id=$(POD_NAME)
```

`rueidisotelgcp.NewResource` uses the same ID as Setup in one process, so metrics and spans agree when the application builds one of the providers itself. For the same reason, a second `Setup` in one process that sends the same metrics, with the same service name, needs its own `ServiceInstanceID`. `tel.ServiceInstanceID()` returns the ID, so it can be logged.

## Applications that already use OpenTelemetry

- Setup changes nothing global: no global providers and no propagator. With `SetGlobal: true`, it installs the providers it created, and never the application's own.
- To use the application's own providers, pass them in `Options`. Setup then creates no exporters, and `tel.Shutdown` leaves those providers running. rueidis's metrics still get the latency buckets and the command and instance labels.
- The application is then responsible for its providers' resource: Google Cloud needs `service.instance.id` and the location. `rueidisotelgcp.NewResource` returns the resource that Setup would use, so that's one line:

```go
res := rueidisotelgcp.NewResource(ctx, rueidisotelgcp.Options{ServiceName: "checkout"})
mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res), sdkmetric.WithReader(reader))
tp := sdktrace.NewTracerProvider(sdktrace.WithResource(res), sdktrace.WithBatcher(exporter))

tel, err := rueidisotelgcp.Setup(ctx, rueidisotelgcp.Options{MeterProvider: mp, TracerProvider: tp, MemorystoreInstance: "my-instance"})
```

`NewResource` and `Setup` generate the same `service.instance.id` in one process, so the providers the application builds and the ones Setup creates agree.

## Platform notes

- **Cloud Run:** telemetry is sent in the background. Cloud Monitoring refuses a point that comes less than 5 seconds after the previous point of its time series, so keep the sends of one process at least 5 seconds apart, the last one included:
  - **Instance-based billing** (CPU always allocated): the periodic sends, every `MetricInterval` (60 seconds by default), go out on time, and nothing else is needed until the instance stops.
  - **Request-based billing:** the CPU is throttled between requests, so periodic sends can be late or lost. Calling `tel.Flush(ctx)` at the end of a request sends what's recorded so far while the CPU is allocated, at the cost of that time on the request. Skip it when the last flush was less than 5 seconds ago. This is best effort: each flush restarts the timer of the periodic sends, so while requests come more often than every `MetricInterval` there are none, but after a longer gap a periodic send can land just before the next flush. That flush's points are then refused, and `Flush` returns the error, which the application should log rather than fail the request on. With the default cumulative metrics, the next send carries the totals, so no counts are lost.
  - **Stopping:** Cloud Run sends `SIGTERM` 10 seconds before it stops an instance. No send follows the last one, so if it's refused, the counts since the previous send are lost. To space it too, on `SIGTERM` stop calling `tel.Flush` from requests and let running flushes finish, then call it once, wait 5 seconds, and call `tel.Shutdown` with the time that's left. The flush restarts the periodic timer, so with a `MetricInterval` above 5 seconds nothing is sent in between. With the default cumulative metrics, the final send also carries the totals when that flush was refused; with delta metrics, a refused flush loses its interval. `Shutdown` is safe to call more than once, so the `defer tel.Shutdown(...)` from the quickstart can stay.
  - For a strict guarantee, pass a meter provider whose reader the application controls (see [Applications that already use OpenTelemetry](#applications-that-already-use-opentelemetry)), and keep all its collections, the final one included, at least 5 seconds apart.
- **GKE:** the `namespace` label stays empty unless the pod sets `k8s.namespace.name` in `OTEL_RESOURCE_ATTRIBUTES`, for example from the Kubernetes downward API.
- **Outside Google Cloud** (a laptop, CI or another cloud): set the location (see below) and, with user credentials, the project and the quota project (see [Endpoints and credentials](#endpoints-and-credentials)).

## Making sure the data arrives

- **Location.** Google Cloud rejects metric points without one. On Google Cloud it's detected; elsewhere, set it, for example `OTEL_RESOURCE_ATTRIBUTES=cloud.region=us-east1`. Setup logs a warning when it sends metrics without a location.
- **200 data points per request.** That's the Telemetry API's limit. Setup's periodic reader splits larger collections into several requests (OpenTelemetry's `WithMaxExportBatchSize`).
- **One point every 5 seconds.** That's the most Cloud Monitoring accepts per time series, so Setup refuses a shorter interval.
- **No reserved labels.** `location`, `cluster`, `namespace`, `job`, `instance` and `project_id` belong to `prometheus_target`, so the instance label is `redis.instance`.
- **Errors.** A failed send, for example because of a missing role, never affects rueidis's commands. Temporary errors are retried within the exporter's timeout, 10 seconds by default (`OTEL_EXPORTER_OTLP_TIMEOUT`); after that, the send is dropped. The metrics are cumulative by default, so the next send still carries the full totals, and no counts are lost; with `OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE=delta`, a dropped send loses that interval's counts. Errors go to OpenTelemetry's error handler, which logs them; `otel.SetErrorHandler` sends them elsewhere.
- **The first write to a project.** Cloud Monitoring creates each metric's definition the first time it receives the metric. Copies that start at the same moment can then get `Too many concurrent edits to the metric` once. Google returns it as `InvalidArgument`, so it isn't retried: that copy loses one interval, and its next send goes through. It doesn't happen again once the definitions exist.

## Metrics in Cloud Monitoring

The Telemetry API stores OTLP metrics in Google Cloud Managed Service for Prometheus, as `prometheus.googleapis.com/<name>/<kind>`, under the `prometheus_target` resource (labels `project_id`, `location`, `cluster`, `namespace`, `job` and `instance`). Query them with PromQL.

| Metric | Kind | Unit | Labels | Meaning |
|---|---|---|---|---|
| `rueidis_command_duration_seconds` | Histogram | s | `operation`, `redis.instance` | Command latency |
| `rueidis_command_errors` | Counter | | `operation`, `redis.instance` | Command errors; a nil reply isn't an error |
| `rueidis_do_cache_hits`, `rueidis_do_cache_miss` | Counter | | `redis.instance` | Client-side cache hits and misses (`DoCache`) |
| `rueidis_dial_attempt`, `rueidis_dial_success` | Counter | | `redis.instance` | Connection attempts and successes |
| `rueidis_dial_conns` | Up-down counter | | `redis.instance` | Open connections |
| `rueidis_dial_latency` | Histogram | s | `redis.instance` | Time to open a connection |

- `operation` is the command name, such as `GET`. Pipelines (`DoMulti`) are labelled with up to five command names, such as `SET GET`.
- `redis.instance` is there only with `MemorystoreInstance`. In PromQL, a label name with a dot is quoted: `{"redis.instance"="my-instance"}`.
- The resource attributes that aren't labels, such as `cloud.platform`, go to the `target_info` metric.

## Dashboard

[`dashboards`](dashboards) holds a ready-made Cloud Monitoring dashboard for rueidis and Memorystore: 12 charts in 5 rows, with two drop-downs to choose the service and the Memorystore instance.

| Row | Charts |
|---|---|
| 1 | Server cache hit ratio (Memorystore's keyspace hits); client-side cache hit ratio (`DoCache`), per service |
| 2 | Command latency p50, p95 and p99; command latency p99, per command |
| 3 | Commands per second and command errors per second, per command |
| 4 | Open connections, per running copy; new connections per second; connection time p99 |
| 5 | Memorystore CPU utilization, memory utilization and connected clients |

- **Service** filters on `job`, the service name.
- **Memorystore instance** filters Memorystore's own metrics by instance ID, and rueidis's metrics by `redis.instance`. Set `MemorystoreInstance` to the instance ID, so rueidis's charts follow the same choice. Applications that don't set it show up only while no instance is selected.
- The client-side cache chart stays empty unless the application uses `DoCache`.
- Memorystore's own metrics arrive about five minutes later than rueidis's.

`rueidis-client.json` is the dashboard, and `main.tf` installs the same file with Terraform. Install it in one of three ways:

- **Console:** create a dashboard, open its JSON editor, and paste the file.
- **gcloud:**

  ```bash
  gcloud monitoring dashboards create --config-from-file=dashboards/rueidis-client.json --project=PROJECT_ID
  ```

- **Terraform,** from the `dashboards` directory:

  ```bash
  terraform init
  terraform apply -var project_id=PROJECT_ID
  ```

Installing it needs `roles/monitoring.dashboardEditor`; viewing it needs `roles/monitoring.viewer`.

## Logs and traces

The package sends no logs. To show an application's logs with its traces in Cloud Logging, write structured JSON logs with these fields, taking the IDs from `trace.SpanContextFromContext(ctx)`:

- `logging.googleapis.com/trace`: `projects/PROJECT_ID/traces/TRACE_ID`;
- `logging.googleapis.com/spanId`: the span ID;
- `logging.googleapis.com/trace_sampled`: whether the span is sampled.

## Required setup

- The Telemetry API enabled in the project, with the Cloud Monitoring API for metrics and the Cloud Trace API for traces (Google discards trace data while the Cloud Trace API is off): `gcloud services enable telemetry.googleapis.com monitoring.googleapis.com cloudtrace.googleapis.com --project=PROJECT_ID`. A project that sends only metrics can leave out `cloudtrace.googleapis.com`.
- For the identity of Application Default Credentials, for example the VM's service account, permission to write metrics and traces in the project, with either:
  - `roles/telemetry.writer` (Cloud Telemetry Writer), which covers metrics, traces and logs; or
  - `roles/monitoring.metricWriter` (Monitoring Metric Writer) for metrics, and `roles/telemetry.tracesWriter` (Cloud Telemetry Traces Writer) for traces.
- Google's documentation also lists `roles/serviceusage.serviceUsageConsumer` (Service Usage Consumer) on the quota project.

```bash
gcloud projects add-iam-policy-binding PROJECT_ID --member=serviceAccount:SA_EMAIL --role=roles/telemetry.writer
```

## Cost

Metrics are billed at Managed Service for Prometheus rates, per sample: a histogram point costs 2 samples, plus 1 per bucket that has data. Spans are billed by Cloud Trace. The defaults keep both low: metrics are sent once a minute, labels are limited to the command name and the instance (never keys), and 1% of new traces are sampled. Each distinct pipeline label is its own time series.

## Testing

From the `rueidisotelgcp` directory:

```bash
go test -race ./...
```

The unit tests replace Google Cloud with in-memory exporters and a local OTLP server. `TestTelemetry_LiveClient` also needs a local Redis without a password at `127.0.0.1:6379`, and is skipped without one; with `RUEIDISOTEL_GCP_TEST_ADDR` set, it uses that address instead, and fails if it can't connect.

`otel_e2e` sends traffic to a real instance, so the metrics and traces show up in the Console; its package comment lists the settings. It lives in `examples`, a separate Go module, so it isn't part of the `rueidisotelgcp` module: run it from that directory with `go run ./otel_e2e`. To check the per-copy ID, run two copies on the same machine: both must appear, with different `instance` values. As a control, start both with `OTEL_RESOURCE_ATTRIBUTES=service.instance.id=same`: their points collide.
