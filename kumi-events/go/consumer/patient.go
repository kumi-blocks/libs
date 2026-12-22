package consumer

import (
	"context"
	"log/slog"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	initialPatience = 200 * time.Millisecond
	maxPatience     = 10 * time.Second
)

// PatientDeduper tries again, until ctx ends, an effect that failed for a passing reason: a database that is down holds
// the consumer, spends no attempt and sends nothing to the dead letter topic. Any other error goes back to the consumer,
// which tries a few times.
//
// While it waits the group cannot rebalance. If another member joins, the broker evicts this one after the rebalance
// timeout and gives its partitions away; this one then finishes the records it holds, its commit is refused and it joins
// again. inner must therefore apply an event once even when two members process it.
type PatientDeduper struct {
	inner     Deduper
	isPassing func(error) bool
	logger    *slog.Logger
}

var _ Deduper = (*PatientDeduper)(nil)

// NewPatientDeduper takes in isPassing what tells an outage from a bad event, such as inbox.IsPassing for Postgres.
func NewPatientDeduper(inner Deduper, isPassing func(error) bool, logger *slog.Logger) *PatientDeduper {
	return &PatientDeduper{inner: inner, isPassing: isPassing, logger: logger}
}

func (d *PatientDeduper) ProcessOnce(ctx context.Context, name string, eventID ids.UUID, effect func(context.Context) error) (bool, error) {
	duplicate, err := d.inner.ProcessOnce(ctx, name, eventID, effect)
	if err == nil || !d.isPassing(err) {
		return duplicate, err
	}
	addWaiting(ctx, name, 1)
	defer addWaiting(context.WithoutCancel(ctx), name, -1)
	for attempt := 1; err != nil && d.isPassing(err); attempt++ {
		d.logger.WarnContext(ctx, "database unavailable, the event waits", "consumer", name, "event_id", eventID.String(), "attempt", attempt, "error", err)
		if waitErr := wait(ctx, computeBackoff(initialPatience, maxPatience, attempt)); waitErr != nil {
			return false, waitErr
		}
		duplicate, err = d.inner.ProcessOnce(ctx, name, eventID, effect)
	}
	return duplicate, err
}
