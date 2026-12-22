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
