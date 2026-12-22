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

// freshness tracks when the registry was last known to be right: when Kanri published the last heartbeat that matched,
// or the last good file read. It counts from the publication, not from the read, so a consumer that lags looks old
// (ADR 41 section 3). A stale feed keeps serving the last known state (ADR 09 section 4.5), but Registry.Admits no
// longer refuses by it.
type freshness struct {
	clock      clock.Clock
	staleAfter time.Duration
	logger     *slog.Logger
	mu         sync.Mutex
	last       time.Time
	confirmed  bool
	stale      bool
	mismatches atomic.Int64
}

func newFreshness(c clock.Clock, staleAfter time.Duration, logger *slog.Logger) *freshness {
	return &freshness{clock: c, staleAfter: staleAfter, logger: logger, last: c.Now()}
}

// markFresh records that the registry held the right state at the given instant.
func (f *freshness) markFresh(at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.confirmed || at.After(f.last) {
		f.last = at
	}
	f.confirmed = true
	if f.stale && f.readAgeLocked() <= f.staleAfter {
		f.stale = false
		f.logger.Info("tenant feed is fresh again")
	}
}

// isStale is true until the first good sign: a registry nobody confirmed is not known to be up to date.
func (f *freshness) isStale() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.confirmed || f.readAgeLocked() > f.staleAfter
}

func (f *freshness) readAge() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readAgeLocked()
}

func (f *freshness) readAgeLocked() time.Duration { return f.clock.Now().Sub(f.last) }

func (f *freshness) checkStale() {
	f.mu.Lock()
	defer f.mu.Unlock()
	age := f.readAgeLocked()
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
		metric.WithDescription("seconds since Kanri published the last matching heartbeat, or since the last good read of the tenants file"), metric.WithUnit("s"))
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
