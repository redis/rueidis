package rueidisotel

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/redis/rueidis"
)

func TestNewClient(t *testing.T) {
	t.Run("client option only (no ctx)", func(t *testing.T) {
		c, err := NewClient(rueidis.ClientOption{
			InitAddress: []string{"127.0.0.1:6379"},
			DialFn: func(dst string, dialer *net.Dialer, _ *tls.Config) (conn net.Conn, err error) {
				return dialer.Dial("tcp", dst)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	})

	t.Run("client option only", func(t *testing.T) {
		c, err := NewClient(rueidis.ClientOption{
			InitAddress: []string{"127.0.0.1:6379"},
			DialCtxFn: func(ctx context.Context, dst string, dialer *net.Dialer, _ *tls.Config) (conn net.Conn, err error) {
				return dialer.DialContext(ctx, "tcp", dst)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	})

	t.Run("meter provider", func(t *testing.T) {
		mr := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mr))
		c, err := NewClient(
			rueidis.ClientOption{
				InitAddress: []string{"127.0.0.1:6379"},
				DialCtxFn: func(ctx context.Context, dst string, dialer *net.Dialer, _ *tls.Config) (conn net.Conn, err error) {
					return dialer.DialContext(ctx, "tcp", dst)
				},
			},
			WithMeterProvider(meterProvider),
		)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	})

	t.Run("dial latency histogram option", func(t *testing.T) {
		c, err := NewClient(
			rueidis.ClientOption{
				InitAddress: []string{"127.0.0.1:6379"},
				DialCtxFn: func(ctx context.Context, dst string, dialer *net.Dialer, _ *tls.Config) (conn net.Conn, err error) {
					return dialer.DialContext(ctx, "tcp", dst)
				},
			},
			WithHistogramOption(HistogramOption{
				Buckets: []float64{1, 2, 3},
			}),
		)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	})

	t.Run("DialFn by default", func(t *testing.T) {
		_, err := NewClient(rueidis.ClientOption{
			InitAddress: []string{"127.0.0.1:6379"},
		})
		if err != nil {
			t.Error(err)
		}
	})
}

func TestNewClientError(t *testing.T) {
	t.Run("invalid client option", func(t *testing.T) {
		_, err := NewClient(rueidis.ClientOption{
			InitAddress: []string{""},
			DialCtxFn: func(ctx context.Context, dst string, dialer *net.Dialer, _ *tls.Config) (conn net.Conn, err error) {
				return dialer.DialContext(ctx, "tcp", dst)
			},
		})
		if err == nil {
			t.Error(err)
		}
	})
}

func TestNewClientMeterError(t *testing.T) {
	tests := []struct {
		name string
	}{
		{"rueidis_dial_attempt"},
		{"rueidis_dial_success"},
		{"rueidis_do_cache_miss"},
		{"rueidis_do_cache_hits"},
		{"rueidis_dial_conns"},
		{"rueidis_dial_latency"},
		{"rueidis_command_duration_seconds"},
		{"rueidis_command_errors"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			meterProvider := &MockMeterProvider{testName: tt.name}
			_, err := NewClient(
				rueidis.ClientOption{
					InitAddress: []string{"127.0.0.1:6379"},
				},
				WithMeterProvider(meterProvider),
			)
			if !errors.Is(err, errMocked) || !strings.Contains(err.Error(), tt.name) {
				t.Errorf("mocked error: got %s, want %s", err, errMocked)
			}
		})
	}
}

func TestTrackDialing(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		mr := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mr))
		c, err := NewClient(
			rueidis.ClientOption{
				InitAddress: []string{"127.0.0.1:6379"},
				DialCtxFn: func(ctx context.Context, dst string, dialer *net.Dialer, _ *tls.Config) (conn net.Conn, err error) {
					return dialer.DialContext(ctx, "tcp", dst)
				},
			},
			WithMeterProvider(meterProvider),
		)
		if err != nil {
			t.Fatal(err)
		}

		metrics := metricdata.ResourceMetrics{}
		if err := mr.Collect(context.Background(), &metrics); err != nil {
			t.Fatal(err)
		}
		attempt := int64CountMetric(metrics, "rueidis_dial_attempt")
		if attempt != 1 {
			t.Errorf("attempt: got %d, want 1", attempt)
		}
		success := int64CountMetric(metrics, "rueidis_dial_success")
		if success != 1 {
			t.Errorf("success: got %d, want 1", success)
		}
		conns := int64CountMetric(metrics, "rueidis_dial_conns")
		if conns != 1 {
			t.Errorf("conns: got %d, want 1", conns)
		}
		dialLatency := float64HistogramMetric(metrics, "rueidis_dial_latency")
		if dialLatency == 0 {
			t.Error("dial latency: got 0, want > 0")
		}

		c.Close()

		metrics = metricdata.ResourceMetrics{}
		if err := mr.Collect(context.Background(), &metrics); err != nil {
			t.Fatal(err)
		}
		conns = int64CountMetric(metrics, "rueidis_dial_conns")
		if conns != 0 {
			t.Errorf("conns: got %d, want 0", conns)
		}
	})

	t.Run("deduplicated closed connection conns metric", func(t *testing.T) {
		mr := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mr))
		c, err := NewClient(
			rueidis.ClientOption{
				InitAddress: []string{"127.0.0.1:6379"},
				DialCtxFn: func(ctx context.Context, dst string, dialer *net.Dialer, _ *tls.Config) (conn net.Conn, err error) {
					return dialer.DialContext(ctx, "tcp", dst)
				},
			},
			WithMeterProvider(meterProvider),
		)
		if err != nil {
			t.Fatal(err)
		}

		c.Close()
		c.Close()

		metrics := metricdata.ResourceMetrics{}
		if err := mr.Collect(context.Background(), &metrics); err != nil {
			t.Fatal(err)
		}
		conns := int64CountMetric(metrics, "rueidis_dial_conns")
		if conns != 0 {
			t.Errorf("conns: got %d, want 0", conns)
		}
	})

	t.Run("failed to dial", func(t *testing.T) {
		mr := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mr))
		_, err := NewClient(
			rueidis.ClientOption{
				InitAddress: []string{""},
				DialCtxFn: func(ctx context.Context, dst string, dialer *net.Dialer, _ *tls.Config) (conn net.Conn, err error) {
					return dialer.DialContext(ctx, "tcp", dst)
				},
			},
			WithMeterProvider(meterProvider),
		)
		if err == nil {
			t.Fatal(err)
		}

		metrics := metricdata.ResourceMetrics{}
		if err := mr.Collect(context.Background(), &metrics); err != nil {
			t.Fatal(err)
		}
		attempt := int64CountMetric(metrics, "rueidis_dial_attempt")
		if attempt != 1 {
			t.Errorf("attempt: got %d, want 1", attempt)
		}
		success := int64CountMetric(metrics, "rueidis_dial_success")
		if success != 0 {
			t.Errorf("success: got %d, want 0", success)
		}
		conns := int64CountMetric(metrics, "rueidis_dial_conns")
		if conns != 0 {
			t.Errorf("conns: got %d, want 0", conns)
		}
		dialLatency := float64HistogramMetric(metrics, "rueidis_dial_latency")
		if dialLatency != 0 {
			t.Error("dial latency: got 0, want 0")
		}
	})
}

func findMetric(metrics metricdata.ResourceMetrics, name string) metricdata.Aggregation {
	for _, sm := range metrics.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == name {
				return m.Data
			}
		}
	}
	return nil
}

func int64CountMetric(metrics metricdata.ResourceMetrics, name string) int64 {
	m := findMetric(metrics, name)
	if data, ok := m.(metricdata.Sum[int64]); ok {
		return data.DataPoints[0].Value
	}
	return 0
}

func float64HistogramMetric(metrics metricdata.ResourceMetrics, name string) float64 {
	m := findMetric(metrics, name)
	if data, ok := m.(metricdata.Histogram[float64]); ok {
		return data.DataPoints[0].Sum
	}
	return 0
}

func int64CountMetricWithAttrs(metrics metricdata.ResourceMetrics, name string, attrKey string, attrValue string) int64 {
	m := findMetric(metrics, name)
	if data, ok := m.(metricdata.Sum[int64]); ok {
		for _, dp := range data.DataPoints {
			for _, attr := range dp.Attributes.ToSlice() {
				if string(attr.Key) == attrKey && attr.Value.AsString() == attrValue {
					return dp.Value
				}
			}
		}
	}
	return 0
}

func TestLabeler(t *testing.T) {
	t.Run("labeler basic operations", func(t *testing.T) {
		ctx := context.Background()

		// Test ContextWithLabeler
		labeler := &Labeler{}
		labeler.Add(attribute.String("key_pattern", "book"))
		ctxWithLabeler := ContextWithLabeler(ctx, labeler)

		retrieved, ok := LabelerFromContext(ctxWithLabeler)
		if !ok {
			t.Error("LabelerFromContext: labeler not found in context, want found")
		}
		attrs := retrieved.Get()
		if len(attrs) != 1 {
			t.Errorf("labeler attributes length: got %d, want 1", len(attrs))
		}
		if attrs[0].Key != "key_pattern" || attrs[0].Value.AsString() != "book" {
			t.Errorf("labeler attribute: got %v, want key_pattern=book", attrs[0])
		}

		// Test LabelerFromContext without labeler
		emptyLabeler, ok := LabelerFromContext(ctx)
		if ok {
			t.Error("LabelerFromContext without labeler: got found, want not found")
		}
		if len(emptyLabeler.Get()) != 0 {
			t.Errorf("empty labeler should have 0 attributes, got %d", len(emptyLabeler.Get()))
		}

		// Test Add with multiple attributes
		labeler2 := &Labeler{}
		labeler2.Add(
			attribute.String("key_pattern", "author"),
			attribute.String("tenant", "acme"),
		)
		if len(labeler2.Get()) != 2 {
			t.Errorf("labeler with 2 attributes: got %d, want 2", len(labeler2.Get()))
		}
	})

	t.Run("cache metrics with labeler attributes", func(t *testing.T) {
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
		if err != nil {
			t.Fatal(err)
		}

		mxp := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mxp))

		oclient := WithClient(client, WithMeterProvider(meterProvider))
		defer oclient.Close()

		ctx := context.Background()

		// Set up some test data
		oclient.Do(ctx, oclient.B().Set().Key("book:1").Value("Book One").Build())
		oclient.Do(ctx, oclient.B().Set().Key("author:1").Value("Author One").Build())

		// DoCache with "book" labeler - cache miss
		bookLabeler := &Labeler{}
		bookLabeler.Add(attribute.String("key_pattern", "book"))
		ctxBook := ContextWithLabeler(ctx, bookLabeler)
		oclient.DoCache(ctxBook, oclient.B().Get().Key("book:1").Cache(), time.Minute)

		// DoCache with "book" labeler again - cache hit
		oclient.DoCache(ctxBook, oclient.B().Get().Key("book:1").Cache(), time.Minute)

		// DoCache with "author" labeler and multiple attributes - cache miss
		authorLabeler := &Labeler{}
		authorLabeler.Add(
			attribute.String("key_pattern", "author"),
			attribute.String("tenant", "test"),
		)
		ctxAuthor := ContextWithLabeler(ctx, authorLabeler)
		oclient.DoCache(ctxAuthor, oclient.B().Get().Key("author:1").Cache(), time.Minute)

		// DoCache with "author" labeler again - cache hit
		oclient.DoCache(ctxAuthor, oclient.B().Get().Key("author:1").Cache(), time.Minute)

		// DoCache without labeler - cache miss
		oclient.DoCache(ctx, oclient.B().Get().Key("other:1").Cache(), time.Minute)

		// Collect metrics
		metrics := metricdata.ResourceMetrics{}
		if err := mxp.Collect(ctx, &metrics); err != nil {
			t.Fatal(err)
		}

		// Validate "book" metrics
		bookMiss := int64CountMetricWithAttrs(metrics, "rueidis_do_cache_miss", "key_pattern", "book")
		if bookMiss != 1 {
			t.Errorf("book cache miss: got %d, want 1", bookMiss)
		}

		bookHits := int64CountMetricWithAttrs(metrics, "rueidis_do_cache_hits", "key_pattern", "book")
		if bookHits != 1 {
			t.Errorf("book cache hits: got %d, want 1", bookHits)
		}

		// Validate "author" metrics (should have both key_pattern and tenant attributes)
		authorMiss := int64CountMetricWithAttrs(metrics, "rueidis_do_cache_miss", "key_pattern", "author")
		if authorMiss != 1 {
			t.Errorf("author cache miss: got %d, want 1", authorMiss)
		}

		authorHits := int64CountMetricWithAttrs(metrics, "rueidis_do_cache_hits", "key_pattern", "author")
		if authorHits != 1 {
			t.Errorf("author cache hits: got %d, want 1", authorHits)
		}
	})

	t.Run("command metrics with labeler attributes", func(t *testing.T) {
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
		if err != nil {
			t.Fatal(err)
		}

		mxp := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mxp))

		oclient := WithClient(client, WithMeterProvider(meterProvider))
		defer oclient.Close()

		ctx := context.Background()

		// Execute command with labeler
		labeler := &Labeler{}
		labeler.Add(attribute.String("service", "api"))
		ctxWithLabeler := ContextWithLabeler(ctx, labeler)
		oclient.Do(ctxWithLabeler, oclient.B().Set().Key("test:1").Value("value").Build())

		// Collect metrics
		metrics := metricdata.ResourceMetrics{}
		if err := mxp.Collect(ctx, &metrics); err != nil {
			t.Fatal(err)
		}

		// Verify command duration has the label
		m := findMetric(metrics, "rueidis_command_duration_seconds")
		if m == nil {
			t.Fatal("rueidis_command_duration_seconds metric not found")
		}

		data, ok := m.(metricdata.Histogram[float64])
		if !ok {
			t.Fatalf("unexpected metric type: %T", m)
		}

		found := false
		for _, dp := range data.DataPoints {
			for _, attr := range dp.Attributes.ToSlice() {
				if string(attr.Key) == "service" && attr.Value.AsString() == "api" {
					found = true
					break
				}
			}
		}

		if !found {
			t.Error("command duration metric should have service=api attribute")
		}
	})

	t.Run("command metrics with operation attr and labeler", func(t *testing.T) {
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
		if err != nil {
			t.Fatal(err)
		}

		mxp := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mxp))

		// Enable operation metric attribute
		oclient := WithClient(client, WithMeterProvider(meterProvider), WithOperationMetricAttr())
		defer oclient.Close()

		ctx := context.Background()

		// Execute command with labeler and operation attr enabled
		labeler := &Labeler{}
		labeler.Add(attribute.String("tenant", "test-tenant"))
		ctxWithLabeler := ContextWithLabeler(ctx, labeler)
		oclient.Do(ctxWithLabeler, oclient.B().Set().Key("test:op:1").Value("value").Build())

		// Collect metrics
		metrics := metricdata.ResourceMetrics{}
		if err := mxp.Collect(ctx, &metrics); err != nil {
			t.Fatal(err)
		}

		// Verify command duration has both operation and labeler attributes
		m := findMetric(metrics, "rueidis_command_duration_seconds")
		if m == nil {
			t.Fatal("rueidis_command_duration_seconds metric not found")
		}

		data, ok := m.(metricdata.Histogram[float64])
		if !ok {
			t.Fatalf("unexpected metric type: %T", m)
		}

		foundTenant := false
		foundOperation := false
		for _, dp := range data.DataPoints {
			attrs := dp.Attributes.ToSlice()
			for _, attr := range attrs {
				if string(attr.Key) == "tenant" && attr.Value.AsString() == "test-tenant" {
					foundTenant = true
				}
				if string(attr.Key) == "operation" && attr.Value.AsString() == "SET" {
					foundOperation = true
				}
			}
		}

		if !foundTenant {
			t.Error("command duration metric should have tenant=test-tenant attribute")
		}
		if !foundOperation {
			t.Error("command duration metric should have operation=SET attribute")
		}
	})

	t.Run("command error metrics with operation attr and labeler", func(t *testing.T) {
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
		if err != nil {
			t.Fatal(err)
		}

		mxp := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mxp))

		// Enable operation metric attribute
		oclient := WithClient(client, WithMeterProvider(meterProvider), WithOperationMetricAttr())
		defer oclient.Close()

		ctx := context.Background()

		labeler := &Labeler{}
		labeler.Add(attribute.String("service", "error-test"))
		ctxWithLabeler := ContextWithLabeler(ctx, labeler)

		oclient.Do(ctx, oclient.B().Set().Key("test:error:1").Value("not-a-list").Build())
		oclient.Do(ctxWithLabeler, oclient.B().Lpop().Key("test:error:1").Build())

		metrics := metricdata.ResourceMetrics{}
		if err := mxp.Collect(ctx, &metrics); err != nil {
			t.Fatal(err)
		}

		m := findMetric(metrics, "rueidis_command_errors")
		if m == nil {
			t.Fatal("rueidis_command_errors metric not found")
		}

		data, ok := m.(metricdata.Sum[int64])
		if !ok {
			t.Fatalf("unexpected metric type: %T", m)
		}

		foundService := false
		foundOperation := false
		for _, dp := range data.DataPoints {
			attrs := dp.Attributes.ToSlice()
			for _, attr := range attrs {
				if string(attr.Key) == "service" && attr.Value.AsString() == "error-test" {
					foundService = true
				}
				if string(attr.Key) == "operation" && attr.Value.AsString() == "LPOP" {
					foundOperation = true
				}
			}
		}

		if !foundService {
			t.Error("command error metric should have service=error-test attribute")
		}
		if !foundOperation {
			t.Error("command error metric should have operation=LPOP attribute")
		}
	})

	t.Run("command error metrics with labeler only", func(t *testing.T) {
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
		if err != nil {
			t.Fatal(err)
		}

		mxp := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mxp))

		oclient := WithClient(client, WithMeterProvider(meterProvider))
		defer oclient.Close()

		ctx := context.Background()

		labeler := &Labeler{}
		labeler.Add(attribute.String("app", "test-app"))
		ctxWithLabeler := ContextWithLabeler(ctx, labeler)

		oclient.Do(ctx, oclient.B().Set().Key("test:error:2").Value("not-a-list").Build())
		oclient.Do(ctxWithLabeler, oclient.B().Lpop().Key("test:error:2").Build())

		metrics := metricdata.ResourceMetrics{}
		if err := mxp.Collect(ctx, &metrics); err != nil {
			t.Fatal(err)
		}

		m := findMetric(metrics, "rueidis_command_errors")
		if m == nil {
			t.Fatal("rueidis_command_errors metric not found")
		}

		data, ok := m.(metricdata.Sum[int64])
		if !ok {
			t.Fatalf("unexpected metric type: %T", m)
		}

		foundApp := false
		for _, dp := range data.DataPoints {
			attrs := dp.Attributes.ToSlice()
			for _, attr := range attrs {
				if string(attr.Key) == "app" && attr.Value.AsString() == "test-app" {
					foundApp = true
					break
				}
			}
		}

		if !foundApp {
			t.Error("command error metric should have app=test-app attribute")
		}
	})

	t.Run("command error metrics with operation attr only", func(t *testing.T) {
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
		if err != nil {
			t.Fatal(err)
		}

		mxp := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mxp))

		oclient := WithClient(client, WithMeterProvider(meterProvider), WithOperationMetricAttr())
		defer oclient.Close()

		ctx := context.Background()

		oclient.Do(ctx, oclient.B().Set().Key("test:error:3").Value("not-a-list").Build())
		oclient.Do(ctx, oclient.B().Lpop().Key("test:error:3").Build())

		metrics := metricdata.ResourceMetrics{}
		if err := mxp.Collect(ctx, &metrics); err != nil {
			t.Fatal(err)
		}

		m := findMetric(metrics, "rueidis_command_errors")
		if m == nil {
			t.Fatal("rueidis_command_errors metric not found")
		}

		data, ok := m.(metricdata.Sum[int64])
		if !ok {
			t.Fatalf("unexpected metric type: %T", m)
		}

		foundOperation := false
		for _, dp := range data.DataPoints {
			attrs := dp.Attributes.ToSlice()
			for _, attr := range attrs {
				if string(attr.Key) == "operation" && attr.Value.AsString() == "LPOP" {
					foundOperation = true
					break
				}
			}
		}

		if !foundOperation {
			t.Error("command error metric should have operation=LPOP attribute")
		}
	})
}

func TestHistogramOptionBuckets(t *testing.T) {
	bounds := func(t *testing.T, metrics metricdata.ResourceMetrics, name string) []float64 {
		t.Helper()
		h, ok := findMetric(metrics, name).(metricdata.Histogram[float64])
		if !ok || len(h.DataPoints) == 0 {
			t.Fatalf("%s: no histogram points", name)
		}
		return h.DataPoints[0].Bounds
	}
	run := func(t *testing.T, opts ...Option) metricdata.ResourceMetrics {
		t.Helper()
		mr := metric.NewManualReader()
		c, err := NewClient(
			rueidis.ClientOption{
				InitAddress: []string{"127.0.0.1:6379"},
				DialCtxFn: func(ctx context.Context, dst string, dialer *net.Dialer, _ *tls.Config) (conn net.Conn, err error) {
					return dialer.DialContext(ctx, "tcp", dst)
				},
			},
			append([]Option{WithMeterProvider(metric.NewMeterProvider(metric.WithReader(mr)))}, opts...)...,
		)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.Do(context.Background(), c.B().Ping().Build()).Error(); err != nil {
			t.Fatal(err)
		}
		metrics := metricdata.ResourceMetrics{}
		if err := mr.Collect(context.Background(), &metrics); err != nil {
			t.Fatal(err)
		}
		return metrics
	}

	t.Run("applies to command and dial latency", func(t *testing.T) {
		buckets := []float64{.0001, .001, .01}
		metrics := run(t, WithHistogramOption(HistogramOption{Buckets: buckets}))
		for _, name := range []string{"rueidis_command_duration_seconds", "rueidis_dial_latency"} {
			if got := bounds(t, metrics, name); !slices.Equal(got, buckets) {
				t.Errorf("%s buckets = %v, want %v", name, got, buckets)
			}
		}
	})

	t.Run("defaults without the option", func(t *testing.T) {
		metrics := run(t)
		for _, name := range []string{"rueidis_command_duration_seconds", "rueidis_dial_latency"} {
			if got := bounds(t, metrics, name); !slices.Equal(got, defaultHistogramBuckets) {
				t.Errorf("%s buckets = %v, want the defaults %v", name, got, defaultHistogramBuckets)
			}
		}
	})
}

func TestCacheSourceMetricAttr(t *testing.T) {
	t.Run("DoCache and DoMultiCache duration sources", func(t *testing.T) {
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
		if err != nil {
			t.Fatal(err)
		}

		mxp := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mxp))

		oclient := WithClient(client, WithMeterProvider(meterProvider))
		defer oclient.Close()

		ctx := context.Background()

		// DoCache miss, then hit
		oclient.DoCache(ctx, oclient.B().Get().Key("src:1").Cache(), time.Minute)
		oclient.DoCache(ctx, oclient.B().Get().Key("src:1").Cache(), time.Minute)

		// DoMultiCache all miss, then all hit
		oclient.DoMultiCache(
			ctx,
			rueidis.CT(oclient.B().Get().Key("src:2").Cache(), time.Minute),
			rueidis.CT(oclient.B().Get().Key("src:3").Cache(), time.Minute),
		)
		oclient.DoMultiCache(
			ctx,
			rueidis.CT(oclient.B().Get().Key("src:2").Cache(), time.Minute),
			rueidis.CT(oclient.B().Get().Key("src:3").Cache(), time.Minute),
		)

		// DoMultiCache partly cached: src:2 is cached, src:4 is not; the call
		// still waits for the server, so it is tagged as remote
		oclient.DoMultiCache(
			ctx,
			rueidis.CT(oclient.B().Get().Key("src:2").Cache(), time.Minute),
			rueidis.CT(oclient.B().Get().Key("src:4").Cache(), time.Minute),
		)

		metrics := metricdata.ResourceMetrics{}
		if err := mxp.Collect(ctx, &metrics); err != nil {
			t.Fatal(err)
		}

		if n := histogramSampleCountWithCacheSource(metrics, "rueidis_command_duration_seconds", "remote"); n != 3 {
			t.Errorf("db.cache.source=remote samples: got %d, want 3", n)
		}
		if n := histogramSampleCountWithCacheSource(metrics, "rueidis_command_duration_seconds", "local"); n != 2 {
			t.Errorf("db.cache.source=local samples: got %d, want 2", n)
		}
	})

	t.Run("DoCache non-Redis error counts as remote", func(t *testing.T) {
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
		if err != nil {
			t.Fatal(err)
		}

		mxp := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mxp))

		oclient := WithClient(client, WithMeterProvider(meterProvider))
		defer oclient.Close()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		oclient.DoCache(ctx, oclient.B().Get().Key("src:err:1").Cache(), time.Minute)

		metrics := metricdata.ResourceMetrics{}
		if err := mxp.Collect(context.Background(), &metrics); err != nil {
			t.Fatal(err)
		}

		if n := histogramSampleCountWithCacheSource(metrics, "rueidis_command_duration_seconds", "remote"); n != 1 {
			t.Errorf("db.cache.source=remote samples: got %d, want 1", n)
		}
	})

	t.Run("DoCache duration source with operation attr", func(t *testing.T) {
		client, err := rueidis.NewClient(rueidis.ClientOption{InitAddress: []string{"127.0.0.1:6379"}})
		if err != nil {
			t.Fatal(err)
		}

		mxp := metric.NewManualReader()
		meterProvider := metric.NewMeterProvider(metric.WithReader(mxp))

		oclient := WithClient(client, WithMeterProvider(meterProvider), WithOperationMetricAttr())
		defer oclient.Close()

		ctx := context.Background()

		oclient.DoCache(ctx, oclient.B().Get().Key("src:op:1").Cache(), time.Minute)
		oclient.DoCache(ctx, oclient.B().Get().Key("src:op:1").Cache(), time.Minute)

		metrics := metricdata.ResourceMetrics{}
		if err := mxp.Collect(ctx, &metrics); err != nil {
			t.Fatal(err)
		}

		if !histogramHasAttrPair(metrics, "rueidis_command_duration_seconds", "operation", "GET", "db.cache.source", "remote") {
			t.Error("command duration metric should have a data point with operation=GET and db.cache.source=remote")
		}
		if !histogramHasAttrPair(metrics, "rueidis_command_duration_seconds", "operation", "GET", "db.cache.source", "local") {
			t.Error("command duration metric should have a data point with operation=GET and db.cache.source=local")
		}
	})
}

func histogramSampleCountWithCacheSource(metrics metricdata.ResourceMetrics, name, source string) uint64 {
	m := findMetric(metrics, name)
	if m == nil {
		return 0
	}
	data, ok := m.(metricdata.Histogram[float64])
	if !ok {
		return 0
	}
	var count uint64
	for _, dp := range data.DataPoints {
		if v, ok := dp.Attributes.Value(cacheSource); ok && v == attribute.StringValue(source) {
			count += dp.Count
		}
	}
	return count
}

func histogramHasAttrPair(metrics metricdata.ResourceMetrics, name, k1, v1, k2, v2 string) bool {
	m := findMetric(metrics, name)
	if m == nil {
		return false
	}
	data, ok := m.(metricdata.Histogram[float64])
	if !ok {
		return false
	}
	for _, dp := range data.DataPoints {
		a1, ok1 := dp.Attributes.Value(attribute.Key(k1))
		a2, ok2 := dp.Attributes.Value(attribute.Key(k2))
		if ok1 && a1 == attribute.StringValue(v1) && ok2 && a2 == attribute.StringValue(v2) {
			return true
		}
	}
	return false
}

type cacheStoreStub struct{ rueidis.CacheStore }

func (cacheStoreStub) Close(error) {}

func TestCacheMetrics(t *testing.T) {
	const (
		usage       = "rueidis_client_cache_usage_bytes"
		capacity    = "rueidis_client_cache_capacity_bytes"
		utilization = "rueidis_client_cache_max_utilization_ratio"
		budget      = 4096
	)
	ctx := context.Background()
	attr := attribute.String("client", "cache-metrics")
	newReader := func(t *testing.T) (*metric.ManualReader, Option) {
		t.Helper()
		reader := metric.NewManualReader()
		provider := metric.NewMeterProvider(metric.WithReader(reader))
		t.Cleanup(func() { _ = provider.Shutdown(ctx) })
		return reader, WithMeterProvider(provider)
	}
	collect := func(t *testing.T, reader *metric.ManualReader) map[string]float64 {
		t.Helper()
		var data metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &data); err != nil {
			t.Fatal(err)
		}
		got := make(map[string]float64)
		for _, scope := range data.ScopeMetrics {
			for _, m := range scope.Metrics {
				switch m.Name {
				case usage, capacity:
					points := m.Data.(metricdata.Gauge[int64]).DataPoints
					if len(points) != 1 || points[0].Attributes != attribute.NewSet(attr) || m.Unit != "By" {
						t.Fatalf("unexpected %s metric: %+v", m.Name, m)
					}
					got[m.Name] = float64(points[0].Value)
				case utilization:
					points := m.Data.(metricdata.Gauge[float64]).DataPoints
					if len(points) != 1 || points[0].Attributes != attribute.NewSet(attr) || m.Unit != "1" {
						t.Fatalf("unexpected %s metric: %+v", m.Name, m)
					}
					got[m.Name] = points[0].Value
				}
			}
		}
		return got
	}

	options := rueidis.ClientOption{
		InitAddress:       []string{"127.0.0.1:6379"},
		ForceSingleClient: true,
		PipelineMultiplex: -1,
		CacheSizeEachConn: budget,
	}
	t.Run("usage and close", func(t *testing.T) {
		reader, provider := newReader(t)
		client, err := NewClient(options, provider, WithCacheMetrics(), MetricAttrs(attr))
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		if got := collect(t, reader); len(got) != 3 || got[usage] != 0 || got[capacity] != budget || got[utilization] != 0 {
			t.Fatalf("empty cache: %v", got)
		}

		key := "rueidisotel:cache-metrics"
		if err := client.Do(ctx, client.B().Set().Key(key).Value("v").Ex(time.Minute).Build()).Error(); err != nil {
			t.Fatal(err)
		}
		if val, err := client.DoCache(ctx, client.B().Get().Key(key).Cache(), time.Minute).ToString(); err != nil || val != "v" {
			t.Fatalf("GET = %q, %v", val, err)
		}
		if got := collect(t, reader); len(got) != 3 || got[usage] <= 0 || got[capacity] != budget || got[utilization] != got[usage]/budget {
			t.Fatalf("populated cache: %v", got)
		}

		client.Close()
		if got := collect(t, reader); len(got) != 0 {
			t.Fatalf("closed client still emits cache metrics: %v", got)
		}
	})

	for _, name := range []string{"default", "disabled", "custom", "dial failure"} {
		t.Run(name, func(t *testing.T) {
			reader, provider := newReader(t)
			clientOptions := options
			opts := []Option{provider, MetricAttrs(attr)}
			if name != "default" {
				opts = append(opts, WithCacheMetrics())
			}
			switch name {
			case "disabled":
				clientOptions.DisableCache = true
			case "custom":
				clientOptions.NewCacheStoreFn = func(rueidis.CacheStoreOption) rueidis.CacheStore {
					return cacheStoreStub{}
				}
			case "dial failure":
				clientOptions.DialCtxFn = func(context.Context, string, *net.Dialer, *tls.Config) (net.Conn, error) {
					return nil, errMocked
				}
			}
			client, err := NewClient(clientOptions, opts...)
			if name == "dial failure" {
				if !errors.Is(err, errMocked) {
					t.Fatalf("NewClient error = %v, want %v", err, errMocked)
				}
			} else if err != nil {
				t.Fatal(err)
			} else {
				defer client.Close()
			}
			if got := collect(t, reader); len(got) != 0 {
				t.Fatalf("unexpected cache metrics: %v", got)
			}
		})
	}
}
