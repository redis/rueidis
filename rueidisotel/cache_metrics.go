package rueidisotel

import (
	"context"

	"github.com/redis/rueidis"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// WithCacheMetrics records approximate usage, capacity, and the highest current
// per-connection utilization of the built-in client-side caches created by NewClient.
func WithCacheMetrics() Option {
	return func(o *otelclient) { o.cacheMetrics = true }
}

func (o *otelclient) registerCacheMetrics(stats *rueidis.CacheStats) (metric.Registration, error) {
	usage, err := o.meter.Int64ObservableGauge("rueidis_client_cache_usage_bytes", metric.WithUnit("By"))
	if err != nil {
		return nil, err
	}
	capacity, err := o.meter.Int64ObservableGauge("rueidis_client_cache_capacity_bytes", metric.WithUnit("By"))
	if err != nil {
		return nil, err
	}
	utilization, err := o.meter.Float64ObservableGauge("rueidis_client_cache_max_utilization_ratio", metric.WithUnit("1"))
	if err != nil {
		return nil, err
	}
	attrs := metric.WithAttributeSet(attribute.NewSet(o.metricAttrs...))
	return o.meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		used, limit, maxUtilization := stats.Snapshot()
		if limit > 0 {
			observer.ObserveInt64(usage, used, attrs)
			observer.ObserveInt64(capacity, limit, attrs)
			observer.ObserveFloat64(utilization, maxUtilization, attrs)
		}
		return nil
	}, usage, capacity, utilization)
}
