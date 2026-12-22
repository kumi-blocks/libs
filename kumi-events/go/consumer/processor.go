package consumer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

const instrumentationName = "github.com/kumi-blocks/libs/kumi-events/go/consumer"

type Handler func(ctx context.Context, event cloudevent.Event) error

type permanentError struct {
	cause error
}

func (e permanentError) Error() string { return e.cause.Error() }

func (e permanentError) Unwrap() error { return e.cause }

// MarkPermanent sends the event to the dead letter topic without further retries.
func MarkPermanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{cause: err}
}

type processor struct {
	cfg         Config
	deduper     Deduper
	handler     Handler
	deadLetters *DeadLetterWriter
}

// processRecord returns an error only when the offset of the record must not be committed.
func (p *processor) processRecord(ctx context.Context, record *kgo.Record) error {
	if p.cfg.Admit != nil && !p.cfg.Admit(record) {
		CountRefused(ctx, p.cfg.Extension)
		return nil
	}
	parent := cloudevent.ExtractTrace(ctx, record)
	spanCtx, span := otel.Tracer(instrumentationName).Start(parent, "process "+record.Topic,
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithLinks(trace.LinkFromContext(parent)),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", record.Topic),
			attribute.String("messaging.consumer.group.name", p.cfg.Name),
		),
	)
	defer span.End()

	event, err := cloudevent.ParseRecord(record)
	if err != nil {
		return p.deadLetters.Write(spanCtx, record, err, 0)
	}
	span.SetAttributes(
		attribute.String("messaging.message.id", event.ID.String()),
		attribute.String("kumi.tenant_id", event.TenantID.String()),
	)

	attempts, err := p.processWithRetry(spanCtx, event)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, "sent to dead letter topic")
	return p.deadLetters.Write(spanCtx, record, err, attempts)
}

func (p *processor) processWithRetry(ctx context.Context, event cloudevent.Event) (int, error) {
	for attempt := 1; ; attempt++ {
		err := p.processEvent(ctx, event)
		if err == nil {
			return attempt, nil
		}
		if ctx.Err() != nil {
			return attempt, err
		}
		CountFailure(ctx, p.cfg.Name)
		var permanent permanentError
		if errors.As(err, &permanent) || attempt >= p.cfg.MaxAttempts {
			return attempt, err
		}
		p.cfg.Logger.WarnContext(ctx, "event processing failed, retrying", "event_id", event.ID.String(), "event_type", event.Type, "attempt", attempt, "error", err)
		if waitErr := wait(ctx, p.computeBackoff(attempt)); waitErr != nil {
			return attempt, waitErr
		}
	}
}

func (p *processor) processEvent(ctx context.Context, event cloudevent.Event) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("consumer: handler panic: %v", recovered)
		}
	}()
	tenantCtx, err := tenancy.RestoreEventContext(ctx, p.cfg.Tenants, map[string]any{tenancy.EventTenantExtension: event.TenantID.String()})
	if errs.HasCode(err, errs.TenantNotResolved) {
		return MarkPermanent(err)
	}
	if err != nil {
		return err
	}
	duplicate, err := p.deduper.ProcessOnce(tenantCtx, p.cfg.Name, event.ID, func(ctx context.Context) error {
		return p.handler(ctx, event)
	})
	if duplicate {
		p.cfg.Logger.DebugContext(ctx, "duplicate event skipped", "event_id", event.ID.String())
	}
	return err
}

func (p *processor) newDeadLetterWriter(producer DeadLetterProducer) *DeadLetterWriter {
	w := NewDeadLetterWriter(p.cfg.Name, producer, p.cfg.Logger)
	w.initialBackoff, w.maxBackoff = p.cfg.InitialBackoff, p.cfg.MaxBackoff
	return w
}

func (p *processor) computeBackoff(attempt int) time.Duration {
	return computeBackoff(p.cfg.InitialBackoff, p.cfg.MaxBackoff, attempt)
}

func computeBackoff(initial, ceiling time.Duration, attempt int) time.Duration {
	delay := initial
	for i := 1; i < attempt && delay < ceiling; i++ {
		delay *= 2
	}
	return min(delay, ceiling)
}

func wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
