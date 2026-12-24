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
	waits      = map[*Relay]time.Time{}

	instrumentsOnce   sync.Once
	publishDuration   metric.Float64Histogram
	slotWait          metric.Float64Histogram
	quarantinedEvents metric.Int64Counter
	failedAttempts    metric.Int64Counter
)

// loadInstruments also exposes the backlog of every relay of the process, summed, without the tenant as a label.
func loadInstruments() {
	instrumentsOnce.Do(func() {
		meter := otel.Meter(instrumentationName)
		publishDuration, _ = meter.Float64Histogram("kumi.outbox.publish.duration",
			metric.WithDescription("time to publish one wave of outbox messages"), metric.WithUnit("s"))
		slotWait, _ = meter.Float64Histogram("kumi.outbox.slot_wait.duration",
			metric.WithDescription("time a relay waited for one of the batches the process may publish at once"), metric.WithUnit("s"))
		quarantinedEvents, _ = meter.Int64Counter("kumi.outbox.quarantined.total",
			metric.WithDescription("outbox messages that reached the attempt limit"))
		failedAttempts, _ = meter.Int64Counter("kumi.outbox.failures",
			metric.WithDescription("attempts spent by outbox messages the broker refused, which end in quarantine when they run out"))
		registerBacklog(meter)
	})
}

func recordPublishDuration(ctx context.Context, d time.Duration) {
	loadInstruments()
	if publishDuration != nil {
		publishDuration.Record(ctx, d.Seconds())
	}
}

func recordSlotWait(ctx context.Context, d time.Duration) {
	loadInstruments()
	if slotWait != nil {
		slotWait.Record(ctx, d.Seconds())
	}
}

func recordQuarantined(ctx context.Context) {
	loadInstruments()
	if quarantinedEvents != nil {
		quarantinedEvents.Add(ctx, 1)
	}
}

func recordFailure(ctx context.Context) {
	loadInstruments()
	if failedAttempts != nil {
		failedAttempts.Add(ctx, 1)
	}
}

func observeWaiting(r *Relay, waiting bool, now time.Time) {
	backlogsMu.Lock()
	defer backlogsMu.Unlock()
	if waiting {
		waits[r] = now
	} else {
		delete(waits, r)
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
	waiting       int64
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
	for r, at := range waits {
		if now.Sub(at) > staleAfter {
			delete(waits, r)
			continue
		}
		totals.waiting++
	}
	return totals
}

func registerBacklog(meter metric.Meter) {
	pending, _ := meter.Int64ObservableGauge("kumi.outbox.pending",
		metric.WithDescription("unpublished outbox messages still retried"))
	quarantined, _ := meter.Int64ObservableGauge("kumi.outbox.quarantined",
		metric.WithDescription("unpublished outbox messages in quarantine"))
	oldest, _ := meter.Float64ObservableGauge("kumi.outbox.oldest_pending",
		metric.WithDescription("age of the oldest unpublished message still retried"), metric.WithUnit("s"))
	waiting, _ := meter.Int64ObservableGauge("kumi.outbox.waiting",
		metric.WithDescription("outboxes with messages held because the broker is unavailable; they spend no attempt"))
	_, _ = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		totals := sumBacklogs(time.Now())
		o.ObserveInt64(pending, totals.pending)
		o.ObserveInt64(quarantined, totals.quarantined)
		o.ObserveFloat64(oldest, totals.oldestPending.Seconds())
		o.ObserveInt64(waiting, totals.waiting)
		return nil
	}, pending, quarantined, oldest, waiting)
}
