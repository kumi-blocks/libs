package relay

import (
	"context"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

// staleAfter drops the backlog of a relay that stopped reporting, such as the relay of a removed tenant.
const staleAfter = 10 * time.Minute

type backlogSample struct {
	backlog outbox.Backlog
	at      time.Time
}

var (
	backlogsMu sync.Mutex
	backlogs   = map[*Relay]backlogSample{}

	instrumentsOnce   sync.Once
	publishDuration   metric.Float64Histogram
	quarantinedEvents metric.Int64Counter
)

func loadInstruments() {
	instrumentsOnce.Do(func() {
		meter := otel.Meter(instrumentationName)
		publishDuration, _ = meter.Float64Histogram("kumi.outbox.publish.duration",
			metric.WithDescription("time to publish one wave of outbox messages"), metric.WithUnit("s"))
		quarantinedEvents, _ = meter.Int64Counter("kumi.outbox.quarantined.total",
			metric.WithDescription("outbox messages that reached the attempt limit"))
	})
}

func recordPublishDuration(ctx context.Context, d time.Duration) {
	loadInstruments()
	if publishDuration != nil {
		publishDuration.Record(ctx, d.Seconds())
	}
}

func recordQuarantined(ctx context.Context) {
	loadInstruments()
	if quarantinedEvents != nil {
		quarantinedEvents.Add(ctx, 1)
	}
}

func observeBacklog(r *Relay, backlog outbox.Backlog, now time.Time) {
	backlogsMu.Lock()
	defer backlogsMu.Unlock()
	backlogs[r] = backlogSample{backlog: backlog, at: now}
}

type backlogTotals struct {
	pending       int64
	quarantined   int64
	oldestPending time.Duration
}

func sumBacklogs(now time.Time) backlogTotals {
	backlogsMu.Lock()
	defer backlogsMu.Unlock()
	var totals backlogTotals
	for r, sample := range backlogs {
		if now.Sub(sample.at) > staleAfter {
			delete(backlogs, r)
			continue
		}
		totals.pending += sample.backlog.Pending
		totals.quarantined += sample.backlog.Quarantined
		if sample.backlog.OldestPending != nil {
			totals.oldestPending = max(totals.oldestPending, sample.at.Sub(*sample.backlog.OldestPending))
		}
	}
	return totals
}

// RegisterMetrics exposes the backlog of every relay of the process, summed, without the tenant as a label.
func RegisterMetrics() (metric.Registration, error) {
	meter := otel.Meter(instrumentationName)
	pending, err := meter.Int64ObservableGauge("kumi.outbox.pending",
		metric.WithDescription("unpublished outbox messages still retried"))
	if err != nil {
		return nil, err
	}
	quarantined, err := meter.Int64ObservableGauge("kumi.outbox.quarantined",
		metric.WithDescription("unpublished outbox messages in quarantine"))
	if err != nil {
		return nil, err
	}
	oldest, err := meter.Float64ObservableGauge("kumi.outbox.oldest_pending",
		metric.WithDescription("age of the oldest unpublished message still retried"), metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	return meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		totals := sumBacklogs(time.Now())
		o.ObserveInt64(pending, totals.pending)
		o.ObserveInt64(quarantined, totals.quarantined)
		o.ObserveFloat64(oldest, totals.oldestPending.Seconds())
		return nil
	}, pending, quarantined, oldest)
}
