package registry

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

const instrumentationName = "github.com/kumi-blocks/libs/kumi-tenancy/go/registry"

// freshness tracks the last good sign from the feed: a matching heartbeat or a good file read. A stale feed only warns:
// the product keeps serving the last known state (ADR 09 section 4.5).
type freshness struct {
	clock      clock.Clock
	staleAfter time.Duration
	logger     *slog.Logger
	mu         sync.Mutex
	last       time.Time
	stale      bool
	mismatches atomic.Int64
}

func newFreshness(c clock.Clock, staleAfter time.Duration, logger *slog.Logger) *freshness {
	return &freshness{clock: c, staleAfter: staleAfter, logger: logger, last: c.Now()}
}

func (f *freshness) markFresh() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = f.clock.Now()
	if f.stale {
		f.stale = false
		f.logger.Info("tenant feed is fresh again")
	}
}

func (f *freshness) readAge() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock.Now().Sub(f.last)
}

func (f *freshness) checkStale() {
	f.mu.Lock()
	defer f.mu.Unlock()
	age := f.clock.Now().Sub(f.last)
	if age > f.staleAfter && !f.stale {
		f.stale = true
		f.logger.Warn("tenant feed is stale, serving the last known state", "age", age.Round(time.Second).String())
	}
}

func (f *freshness) watch(ctx context.Context) {
	ticker := time.NewTicker(max(f.staleAfter/3, 10*time.Millisecond))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			f.checkStale()
		}
	}
}

func registerMetrics(registry *Registry, fresh *freshness) (metric.Registration, error) {
	meter := otel.Meter(instrumentationName)
	age, err := meter.Float64ObservableGauge("kumi.tenancy.feed_age_seconds",
		metric.WithDescription("seconds since the last heartbeat or good read of the tenant feed"), metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	tenants, err := meter.Int64ObservableGauge("kumi.tenancy.tenants",
		metric.WithDescription("tenants in the registry"))
	if err != nil {
		return nil, err
	}
	mismatch, err := meter.Int64ObservableCounter("kumi.tenancy.digest_mismatch",
		metric.WithDescription("heartbeats that still did not match after a full reload"))
	if err != nil {
		return nil, err
	}
	return meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		count, _ := registry.ReadDigest()
		o.ObserveFloat64(age, fresh.readAge().Seconds())
		o.ObserveInt64(tenants, int64(count))
		o.ObserveInt64(mismatch, fresh.mismatches.Load())
		return nil
	}, age, tenants, mismatch)
}
