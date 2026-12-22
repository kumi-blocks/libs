package consumer

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var loadRefusedCounter = sync.OnceValue(func() metric.Int64Counter {
	counter, _ := otel.Meter(instrumentationName).Int64Counter("kumi.events.refused",
		metric.WithDescription("records skipped by their headers because the tenant has the extension off"))
	return counter
})

// CountRefused adds one record to kumi.events.refused. A Consumer with Admit counts by itself; it is exported for the
// consumers of topics that do not carry CloudEvents.
func CountRefused(ctx context.Context, extension string) {
	if counter := loadRefusedCounter(); counter != nil {
		counter.Add(ctx, 1, metric.WithAttributes(attribute.String("kumi.extension", extension)))
	}
}

var loadDeadLetterCounter = sync.OnceValue(func() metric.Int64Counter {
	counter, _ := otel.Meter(instrumentationName).Int64Counter("kumi.events.dead_letters",
		metric.WithDescription("records the consumer group sent to its dead letter topic"))
	return counter
})

func countDeadLetter(ctx context.Context, group string) {
	if counter := loadDeadLetterCounter(); counter != nil {
		counter.Add(ctx, 1, metric.WithAttributes(attribute.String("messaging.consumer.group.name", group)))
	}
}

var loadFailureCounter = sync.OnceValue(func() metric.Int64Counter {
	counter, _ := otel.Meter(instrumentationName).Int64Counter("kumi.events.failures",
		metric.WithDescription("failed attempts at a record, which end in the dead letter topic when they run out"))
	return counter
})

// CountFailure adds one failed attempt to kumi.events.failures. A Consumer counts by itself; it is exported for the
// consumers of topics that do not carry CloudEvents.
func CountFailure(ctx context.Context, group string) {
	if counter := loadFailureCounter(); counter != nil {
		counter.Add(ctx, 1, metric.WithAttributes(attribute.String("messaging.consumer.group.name", group)))
	}
}

var loadWaitingCounter = sync.OnceValue(func() metric.Int64UpDownCounter {
	counter, _ := otel.Meter(instrumentationName).Int64UpDownCounter("kumi.events.waiting",
		metric.WithDescription("records held now because the database is unavailable; they spend no attempt"))
	return counter
})

func addWaiting(ctx context.Context, group string, delta int64) {
	if counter := loadWaitingCounter(); counter != nil {
		counter.Add(ctx, delta, metric.WithAttributes(attribute.String("messaging.consumer.group.name", group)))
	}
}
