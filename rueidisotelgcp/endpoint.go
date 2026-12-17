package rueidisotelgcp

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"golang.org/x/oauth2/google"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/oauth"
)

// TelemetryEndpoint is Google Cloud's OTLP endpoint: the global endpoint of the Telemetry API,
// which feeds Cloud Monitoring and Cloud Trace. It is the default endpoint. The regional
// endpoints, telemetry.REGION.rep.googleapis.com:443, also work; they store only the metric
// points whose location is in their region.
const TelemetryEndpoint = "telemetry.googleapis.com:443"

// maxDataPointsPerRequest is the most data points the Telemetry API accepts in one request.
// The periodic reader splits larger collections into batches of at most that many.
const maxDataPointsPerRequest = 200

// googleEndpoint returns the endpoint that Options.Endpoint names, or TelemetryEndpoint when
// it is empty. It must be the host, or host:port, of a Google API: *.googleapis.com, which
// covers the global and regional endpoints and Private Service Connect names. The exporters
// send a Google access token with every request, so any other host is an error. The error
// doesn't repeat the value.
func googleEndpoint(endpoint string) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return TelemetryEndpoint, nil
	}
	// u.Host differs from endpoint when it has a scheme, a user, a path or a query. An empty
	// port ("host:") is refused too: gRPC would refuse it on every send.
	u, err := url.Parse("https://" + endpoint)
	if err != nil || u.Host != endpoint || strings.HasSuffix(endpoint, ":") ||
		!strings.HasSuffix(strings.ToLower(u.Hostname()), ".googleapis.com") {
		return "", errors.New("rueidisotelgcp: Options.Endpoint must be a Google API host (*.googleapis.com), as host or host:port, such as " + TelemetryEndpoint)
	}
	return endpoint, nil
}

// newMetricExporter creates the OTLP exporter that sends metrics to endpoint, a Google API
// host, over TLS with the access token of creds on every request, as Google's guide for the
// Telemetry API does; gRPC refuses to send the token without TLS. The URL set here wins over
// OTEL_EXPORTER_OTLP_ENDPOINT, OTEL_EXPORTER_OTLP_INSECURE and their per-signal variants; the
// exporter still reads the other OTEL_EXPORTER_OTLP_* variables, such as the headers. It is a
// variable so tests can replace Google Cloud.
var newMetricExporter = func(ctx context.Context, endpoint string, creds *google.Credentials) (sdkmetric.Exporter, error) {
	return otlpmetricgrpc.New(ctx,
		otlpmetricgrpc.WithEndpointURL("https://"+endpoint),
		otlpmetricgrpc.WithDialOption(grpc.WithPerRPCCredentials(oauth.TokenSource{TokenSource: creds.TokenSource})))
}

// newSpanExporter creates the OTLP exporter that sends spans to endpoint, as newMetricExporter
// does for metrics. It is a variable so tests can replace Google Cloud.
var newSpanExporter = func(ctx context.Context, endpoint string, creds *google.Credentials) (sdktrace.SpanExporter, error) {
	return otlptracegrpc.New(ctx,
		otlptracegrpc.WithEndpointURL("https://"+endpoint),
		otlptracegrpc.WithDialOption(grpc.WithPerRPCCredentials(oauth.TokenSource{TokenSource: creds.TokenSource})))
}
