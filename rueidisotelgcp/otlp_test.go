package rueidisotelgcp

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	colmetricpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"golang.org/x/oauth2/google"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
)

// The exporter constructors as the package defines them, before tests replace them.
var realMetricExporter, realSpanExporter = newMetricExporter, newSpanExporter

// otlpRequest is what one OTLP export request carried.
type otlpRequest struct {
	service       string // "metrics" or "traces"
	authorization string
	quotaProjects []string // every x-goog-user-project value, to catch duplicates
	points        int      // metric data points
	spans         int
}

// otlpServer is a local OTLP/gRPC receiver over TLS, standing in for the Telemetry API.
type otlpServer struct {
	addr string

	mu       sync.Mutex
	requests []otlpRequest
}

func (s *otlpServer) record(ctx context.Context, r otlpRequest) {
	md, _ := metadata.FromIncomingContext(ctx)
	if v := md.Get("authorization"); len(v) > 0 {
		r.authorization = v[0]
	}
	r.quotaProjects = md.Get("x-goog-user-project")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r)
}

// received returns the requests of one service.
func (s *otlpServer) received(service string) []otlpRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []otlpRequest
	for _, r := range s.requests {
		if r.service == service {
			out = append(out, r)
		}
	}
	return out
}

type metricsReceiver struct {
	colmetricpb.UnimplementedMetricsServiceServer
	s *otlpServer
}

func (r metricsReceiver) Export(ctx context.Context, req *colmetricpb.ExportMetricsServiceRequest) (*colmetricpb.ExportMetricsServiceResponse, error) {
	points := 0
	for _, rm := range req.GetResourceMetrics() {
		for _, sm := range rm.GetScopeMetrics() {
			for _, m := range sm.GetMetrics() {
				points += len(m.GetSum().GetDataPoints()) + len(m.GetGauge().GetDataPoints()) +
					len(m.GetHistogram().GetDataPoints()) + len(m.GetExponentialHistogram().GetDataPoints()) +
					len(m.GetSummary().GetDataPoints())
			}
		}
	}
	r.s.record(ctx, otlpRequest{service: "metrics", points: points})
	return &colmetricpb.ExportMetricsServiceResponse{}, nil
}

type traceReceiver struct {
	coltracepb.UnimplementedTraceServiceServer
	s *otlpServer
}

func (r traceReceiver) Export(ctx context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	spans := 0
	for _, rs := range req.GetResourceSpans() {
		for _, ss := range rs.GetScopeSpans() {
			spans += len(ss.GetSpans())
		}
	}
	r.s.record(ctx, otlpRequest{service: "traces", spans: spans})
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

// sendToLocalServer starts a local OTLP server over TLS and points the real exporters at it:
// the URL, TLS and token of newMetricExporter and newSpanExporter, but the local address in
// place of the Google endpoint that Setup chose. OTEL_EXPORTER_OTLP_CERTIFICATE makes them
// trust the server's self-signed certificate, as Google's is trusted in production.
func sendToLocalServer(t *testing.T) *otlpServer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(pemFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", pemFile)

	s := &otlpServer{}
	srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion:   tls.VersionTLS12,
	})))
	colmetricpb.RegisterMetricsServiceServer(srv, metricsReceiver{s: s})
	coltracepb.RegisterTraceServiceServer(srv, traceReceiver{s: s})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.addr = lis.Addr().String()
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	newMetricExporter = func(ctx context.Context, _ string, creds *google.Credentials) (sdkmetric.Exporter, error) {
		return realMetricExporter(ctx, s.addr, creds)
	}
	newSpanExporter = func(ctx context.Context, _ string, creds *google.Credentials) (sdktrace.SpanExporter, error) {
		return realSpanExporter(ctx, s.addr, creds)
	}
	return s
}

// shutdownWithin shuts tel down within 10 seconds, which sends what it recorded. A broken
// connection fails within that time instead of retrying for a minute.
func shutdownWithin(t *testing.T, tel *Telemetry) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := tel.Shutdown(ctx); err != nil {
		t.Errorf("Shutdown: %v", err)
	}
}

// TestOTLP_TokenOverTLS sends through the real exporters: over TLS, with the credentials'
// access token and the quota project of OTEL_EXPORTER_OTLP_HEADERS, once. The URL set in code
// wins over the OTEL_EXPORTER_OTLP endpoint and insecure variables, global and per-signal, and
// the protocol variables don't apply: Setup always sends OTLP over gRPC.
func TestOTLP_TokenOverTLS(t *testing.T) {
	fakeGoogleCloud(t)
	withRegion(t)
	srv := sendToLocalServer(t)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "x-goog-user-project=quota-project")
	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_METRICS_", "OTEL_EXPORTER_OTLP_TRACES_"} {
		t.Setenv(prefix+"ENDPOINT", "http://127.0.0.1:1")
		t.Setenv(prefix+"INSECURE", "true")
		t.Setenv(prefix+"PROTOCOL", "http/protobuf")
	}
	tel := setup(t, Options{TraceSampleRatio: 1})
	recordOne(t, tel)
	_, span := tel.TracerProvider().Tracer("test").Start(context.Background(), "GET")
	span.End()
	shutdownWithin(t, tel)
	for _, service := range []string{"metrics", "traces"} {
		reqs := srv.received(service)
		if len(reqs) == 0 {
			t.Errorf("no %s request arrived", service)
		}
		for _, r := range reqs {
			if r.authorization != "Bearer test-token" || !slices.Equal(r.quotaProjects, []string{"quota-project"}) {
				t.Errorf("%s request: authorization %q, quota project %q; want the token and quota-project once", service, r.authorization, r.quotaProjects)
			}
		}
	}
}

// TestOTLP_SplitsLargeExports checks the Telemetry API's 200-point limit through the real
// metric exporter: Setup's reader sends 250 points in requests of at most 200. It checks the
// limit, not how OpenTelemetry divides the points.
func TestOTLP_SplitsLargeExports(t *testing.T) {
	fakeGoogleCloud(t)
	withRegion(t)
	srv := sendToLocalServer(t)
	tel := setup(t, Options{TraceSampleRatio: -1})
	counter, err := tel.MeterProvider().Meter("test").Int64Counter("test_series")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 250 { // 250 time series, so 250 points
		counter.Add(context.Background(), 1, metric.WithAttributes(attribute.Int("n", i)))
	}
	shutdownWithin(t, tel)
	total := 0
	for _, r := range srv.received("metrics") {
		if r.points > 200 {
			t.Errorf("a request carried %d points, want at most 200", r.points)
		}
		total += r.points
	}
	if total != 250 {
		t.Errorf("%d points arrived, want 250", total)
	}
}
