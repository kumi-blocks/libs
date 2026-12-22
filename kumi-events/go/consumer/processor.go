package consumer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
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

const (
	DeadLetterSuffix = ".dlq"
	RetrySuffix      = ".retry"

	HeaderDeadLetterReason    = "kumi_dlq_reason"
	HeaderDeadLetterAttempts  = "kumi_dlq_attempts"
	HeaderDeadLetterConsumer  = "kumi_dlq_consumer"
	HeaderDeadLetterTopic     = "kumi_dlq_topic"
	HeaderDeadLetterPartition = "kumi_dlq_partition"
	HeaderDeadLetterOffset    = "kumi_dlq_offset"
	HeaderDeadLetterTime      = "kumi_dlq_time"

	HeaderOriginTopic     = "kumi_origin_topic"
	HeaderOriginPartition = "kumi_origin_partition"
	HeaderOriginOffset    = "kumi_origin_offset"
	HeaderReplayCount     = "kumi_replay_count"

	deadLetterPrefix    = "kumi_dlq_"
	maxReasonBytes      = 2048
	instrumentationName = "github.com/kumi-blocks/libs/kumi-events/go/consumer"
)

type Handler func(ctx context.Context, event cloudevent.Event) error

// BuildDeadLetterTopic names the dead letter topic of a consumer group: failures stay with the group that had them.
func BuildDeadLetterTopic(group string) string {
	return group + DeadLetterSuffix
}

// BuildRetryTopic names the topic the group also reads, where replays from its dead letter topic land.
func BuildRetryTopic(group string) string {
	return group + RetrySuffix
}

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

type deadLetterProducer interface {
	ProduceSync(ctx context.Context, records ...*kgo.Record) kgo.ProduceResults
}

type processor struct {
	cfg      Config
	deduper  Deduper
	handler  Handler
	producer deadLetterProducer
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
		return p.sendToDeadLetter(spanCtx, record, err, 0)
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
	return p.sendToDeadLetter(spanCtx, record, err, attempts)
}

func (p *processor) processWithRetry(ctx context.Context, event cloudevent.Event) (int, error) {
	for attempt := 1; ; attempt++ {
		err := p.processEvent(ctx, event)
		if err == nil {
			return attempt, nil
		}
		var permanent permanentError
		if errors.As(err, &permanent) || attempt >= p.cfg.MaxAttempts || ctx.Err() != nil {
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

func (p *processor) computeBackoff(attempt int) time.Duration {
	delay := p.cfg.InitialBackoff
	for i := 1; i < attempt && delay < p.cfg.MaxBackoff; i++ {
		delay *= 2
	}
	return min(delay, p.cfg.MaxBackoff)
}

func (p *processor) sendToDeadLetter(ctx context.Context, record *kgo.Record, cause error, attempts int) error {
	dead := p.buildDeadLetter(ctx, record, cause, attempts)
	for attempt := 1; ; attempt++ {
		err := p.producer.ProduceSync(ctx, dead).FirstErr()
		if err == nil {
			p.cfg.Logger.ErrorContext(ctx, "event sent to dead letter topic", "topic", dead.Topic, "partition", record.Partition, "offset", record.Offset, "attempts", attempts, "error", cause)
			return nil
		}
		p.cfg.Logger.ErrorContext(ctx, "dead letter publish failed", "topic", dead.Topic, "attempt", attempt, "error", err)
		if waitErr := wait(ctx, p.computeBackoff(attempt)); waitErr != nil {
			return waitErr
		}
	}
}

func (p *processor) buildDeadLetter(ctx context.Context, record *kgo.Record, cause error, attempts int) *kgo.Record {
	origin := readOrigin(record)
	headers := slices.DeleteFunc(slices.Clone(record.Headers), func(h kgo.RecordHeader) bool {
		return strings.HasPrefix(h.Key, deadLetterPrefix) || isOriginHeader(h.Key)
	})
	reason := cause.Error()
	reason = strings.ToValidUTF8(reason[:min(len(reason), maxReasonBytes)], "")
	for _, h := range [][2]string{
		{HeaderDeadLetterReason, reason},
		{HeaderDeadLetterAttempts, strconv.Itoa(attempts)},
		{HeaderDeadLetterConsumer, p.cfg.Name},
		{HeaderDeadLetterTopic, origin.topic},
		{HeaderDeadLetterPartition, origin.partition},
		{HeaderDeadLetterOffset, origin.offset},
		{HeaderDeadLetterTime, time.Now().UTC().Format(time.RFC3339Nano)},
	} {
		headers = append(headers, kgo.RecordHeader{Key: h[0], Value: []byte(h[1])})
	}
	dead := &kgo.Record{Topic: BuildDeadLetterTopic(p.cfg.Name), Key: record.Key, Value: record.Value, Headers: headers}
	cloudevent.InjectTrace(ctx, dead)
	return dead
}

type origin struct {
	topic     string
	partition string
	offset    string
}

// readOrigin returns where the event was first consumed, even when this record is a replay on the retry topic.
func readOrigin(record *kgo.Record) origin {
	found := origin{topic: record.Topic, partition: strconv.Itoa(int(record.Partition)), offset: strconv.FormatInt(record.Offset, 10)}
	for _, h := range record.Headers {
		switch h.Key {
		case HeaderOriginTopic:
			found.topic = string(h.Value)
		case HeaderOriginPartition:
			found.partition = string(h.Value)
		case HeaderOriginOffset:
			found.offset = string(h.Value)
		}
	}
	return found
}

func isOriginHeader(key string) bool {
	return key == HeaderOriginTopic || key == HeaderOriginPartition || key == HeaderOriginOffset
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
