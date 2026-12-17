package consumer

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/internal/tracetesting"
)

var tenantID = ids.NewV7()

type fakeResolver struct{}

func (fakeResolver) Resolve(_ context.Context, id ids.UUID) (tenancy.Tenant, error) {
	if id != tenantID {
		return tenancy.Tenant{}, errs.New(errs.TenantNotResolved, "unknown tenant")
	}
	return tenancy.Tenant{ID: id, Resources: tenancy.Resources{Schema: "t_one"}}, nil
}

type fakeProducer struct {
	records  []*kgo.Record
	failures int
}

func (p *fakeProducer) ProduceSync(_ context.Context, records ...*kgo.Record) kgo.ProduceResults {
	var err error
	if p.failures > 0 {
		p.failures--
		err = errors.New("broker unavailable")
	} else {
		p.records = append(p.records, records...)
	}
	return kgo.ProduceResults{{Record: records[0], Err: err}}
}

func buildRecord(t *testing.T, tenant ids.UUID) *kgo.Record {
	t.Helper()
	record, err := cloudevent.BuildRecord("/kura", outbox.Message{
		ID:               ids.NewV7(),
		TenantID:         tenant,
		AggregateType:    "account",
		AggregateID:      "acc-1",
		AggregateVersion: 1,
		EventType:        "kura.account.created.v1",
		Topic:            "kura.accounts",
		Payload:          []byte(`{}`),
		CreatedAt:        time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	record.Partition, record.Offset = 3, 42
	return record
}

func buildProcessor(t *testing.T, producer *fakeProducer, handler Handler) *processor {
	t.Helper()
	cfg := Config{
		Name:           "projector",
		Brokers:        []string{"localhost:1"},
		Topics:         []string{"kura.accounts"},
		Tenants:        fakeResolver{},
		MaxAttempts:    3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
		Logger:         slog.New(slog.DiscardHandler),
	}
	if err := cfg.normalize(); err != nil {
		t.Fatal(err)
	}
	return &processor{cfg: cfg, deduper: NewMemoryDeduper(), handler: handler, producer: producer}
}

func readHeader(record *kgo.Record, key string) string {
	for _, h := range record.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func TestRedeliveredEventRunsTheEffectOnce(t *testing.T) {
	effects := 0
	p := buildProcessor(t, &fakeProducer{}, func(ctx context.Context, e cloudevent.Event) error {
		tenant, err := tenancy.Require(ctx)
		if err != nil || tenant.ID != e.TenantID || tenant.Resources.Schema != "t_one" {
			t.Errorf("tenant = %+v, err = %v", tenant, err)
		}
		effects++
		return nil
	})
	record := buildRecord(t, tenantID)

	for range 3 {
		if err := p.processRecord(context.Background(), record); err != nil {
			t.Fatal(err)
		}
	}

	if effects != 1 {
		t.Fatalf("effects = %d", effects)
	}
}

func TestTransientFailureIsRetriedUntilItSucceeds(t *testing.T) {
	attempts := 0
	producer := &fakeProducer{}
	p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error {
		if attempts++; attempts < 3 {
			return errors.New("database busy")
		}
		return nil
	})

	if err := p.processRecord(context.Background(), buildRecord(t, tenantID)); err != nil {
		t.Fatal(err)
	}

	if attempts != 3 || len(producer.records) != 0 {
		t.Fatalf("attempts = %d, dlq = %d", attempts, len(producer.records))
	}
}

func TestPersistentFailureGoesToTheDeadLetterTopic(t *testing.T) {
	attempts := 0
	producer := &fakeProducer{}
	p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error {
		attempts++
		return errors.New("projection rejected")
	})
	record := buildRecord(t, tenantID)

	if err := p.processRecord(context.Background(), record); err != nil {
		t.Fatal(err)
	}

	if attempts != 3 || len(producer.records) != 1 {
		t.Fatalf("attempts = %d, dlq = %d", attempts, len(producer.records))
	}
	dead := producer.records[0]
	if dead.Topic != "projector.dlq" || string(dead.Key) != string(record.Key) || string(dead.Value) != string(record.Value) {
		t.Errorf("dead record = %s %s %s", dead.Topic, dead.Key, dead.Value)
	}
	for key, want := range map[string]string{
		"kumi_dlq_reason":    "projection rejected",
		"kumi_dlq_attempts":  "3",
		"kumi_dlq_consumer":  "projector",
		"kumi_dlq_topic":     "kura.accounts",
		"kumi_dlq_partition": "3",
		"kumi_dlq_offset":    "42",
		"ce_id":              readHeader(record, "ce_id"),
	} {
		if got := readHeader(dead, key); got != want {
			t.Errorf("header %s = %q, want %q", key, got, want)
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, readHeader(dead, "kumi_dlq_time")); err != nil {
		t.Errorf("dlq time: %v", err)
	}
}

func TestPermanentFailureSkipsRetries(t *testing.T) {
	attempts := 0
	producer := &fakeProducer{}
	cause := errors.New("unknown event type")
	p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error {
		attempts++
		return MarkPermanent(cause)
	})

	if err := p.processRecord(context.Background(), buildRecord(t, tenantID)); err != nil {
		t.Fatal(err)
	}

	if attempts != 1 || len(producer.records) != 1 || readHeader(producer.records[0], "kumi_dlq_reason") != cause.Error() {
		t.Fatalf("attempts = %d, dlq = %v", attempts, producer.records)
	}
	if MarkPermanent(nil) != nil || !errors.Is(MarkPermanent(cause), cause) {
		t.Error("MarkPermanent must keep nil and the cause")
	}
}

func TestPanicInTheHandlerEndsInTheDeadLetterTopic(t *testing.T) {
	producer := &fakeProducer{}
	p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error { panic("nil map") })

	if err := p.processRecord(context.Background(), buildRecord(t, tenantID)); err != nil {
		t.Fatal(err)
	}

	if len(producer.records) != 1 || !strings.Contains(readHeader(producer.records[0], "kumi_dlq_reason"), "nil map") {
		t.Fatalf("dlq = %v", producer.records)
	}
}

func TestUnreadableRecordAndUnknownTenantGoStraightToTheDeadLetterTopic(t *testing.T) {
	cases := map[string]struct {
		record *kgo.Record
		reason string
	}{
		"not a cloudevent": {record: &kgo.Record{Topic: "kura.accounts", Value: []byte("x")}, reason: "invalid event"},
		"unknown tenant":   {record: buildRecord(t, ids.NewV7()), reason: "unknown tenant"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			producer := &fakeProducer{}
			p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error {
				t.Error("handler must not run")
				return nil
			})

			if err := p.processRecord(context.Background(), tc.record); err != nil {
				t.Fatal(err)
			}

			if len(producer.records) != 1 || !strings.Contains(readHeader(producer.records[0], "kumi_dlq_reason"), tc.reason) {
				t.Fatalf("dlq = %v", producer.records)
			}
		})
	}
}

func TestDeadLetterPublishIsRetriedBeforeTheOffsetIsReleased(t *testing.T) {
	producer := &fakeProducer{failures: 4}
	p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error { return errors.New("boom") })

	if err := p.processRecord(context.Background(), buildRecord(t, tenantID)); err != nil {
		t.Fatal(err)
	}

	if len(producer.records) != 1 {
		t.Fatalf("dlq = %d", len(producer.records))
	}
}

func TestCancellationDuringRetryKeepsTheOffsetUncommitted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	producer := &fakeProducer{}
	p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error {
		cancel()
		return errors.New("interrupted")
	})

	err := p.processRecord(ctx, buildRecord(t, tenantID))

	if !errors.Is(err, context.Canceled) || len(producer.records) != 0 {
		t.Fatalf("err = %v, dlq = %d", err, len(producer.records))
	}
}

func TestCancellationDuringDeadLetterPublishKeepsTheOffsetUncommitted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	producer := &fakeProducer{failures: 1000}
	p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error { return MarkPermanent(errors.New("boom")) })
	time.AfterFunc(20*time.Millisecond, cancel)

	err := p.processRecord(ctx, buildRecord(t, tenantID))

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestBackoffDoublesUpToTheCeiling(t *testing.T) {
	p := buildProcessor(t, &fakeProducer{}, func(context.Context, cloudevent.Event) error { return nil })
	p.cfg.InitialBackoff, p.cfg.MaxBackoff = 100*time.Millisecond, 500*time.Millisecond

	for attempt, want := range map[int]time.Duration{
		1: 100 * time.Millisecond, 2: 200 * time.Millisecond, 3: 400 * time.Millisecond, 4: 500 * time.Millisecond, 90: 500 * time.Millisecond,
	} {
		if got := p.computeBackoff(attempt); got != want {
			t.Errorf("backoff(%d) = %s, want %s", attempt, got, want)
		}
	}
}

func TestProcessSpanIsChildOfAndLinkedToThePublishSpan(t *testing.T) {
	recorder := tracetesting.RecordSpans(t)
	producerCtx, producerSpan := otel.Tracer("test").Start(context.Background(), "publish")
	record := buildRecord(t, tenantID)
	cloudevent.InjectTrace(producerCtx, record)
	producerSpan.End()
	var handlerTrace trace.SpanContext
	p := buildProcessor(t, &fakeProducer{}, func(ctx context.Context, _ cloudevent.Event) error {
		handlerTrace = trace.SpanContextFromContext(ctx)
		return nil
	})

	if err := p.processRecord(context.Background(), record); err != nil {
		t.Fatal(err)
	}

	spans := recorder.Ended()
	process := spans[len(spans)-1]
	if process.Name() != "process kura.accounts" || process.SpanKind() != trace.SpanKindConsumer {
		t.Fatalf("span = %s %s", process.Name(), process.SpanKind())
	}
	want := producerSpan.SpanContext()
	if process.Parent().SpanID() != want.SpanID() || len(process.Links()) != 1 || process.Links()[0].SpanContext.SpanID() != want.SpanID() {
		t.Errorf("parent = %s, links = %v", process.Parent().SpanID(), process.Links())
	}
	if handlerTrace.SpanID() != process.SpanContext().SpanID() {
		t.Errorf("handler span = %s", handlerTrace.SpanID())
	}
}

func TestFailureOfAReplayKeepsTheOriginalTopicInTheDeadLetter(t *testing.T) {
	producer := &fakeProducer{}
	p := buildProcessor(t, producer, func(context.Context, cloudevent.Event) error { return MarkPermanent(errors.New("still broken")) })
	record := buildRecord(t, ids.NewV7())
	record.Topic, record.Partition, record.Offset = BuildRetryTopic("projector"), 0, 5
	record.Headers = append(record.Headers,
		kgo.RecordHeader{Key: HeaderOriginTopic, Value: []byte("kura.accounts")},
		kgo.RecordHeader{Key: HeaderOriginPartition, Value: []byte("3")},
		kgo.RecordHeader{Key: HeaderOriginOffset, Value: []byte("42")},
		kgo.RecordHeader{Key: HeaderReplayCount, Value: []byte("1")},
	)

	if err := p.processRecord(context.Background(), record); err != nil {
		t.Fatal(err)
	}

	dead := producer.records[0]
	if dead.Topic != "projector.dlq" || readHeader(dead, HeaderDeadLetterTopic) != "kura.accounts" || readHeader(dead, HeaderDeadLetterOffset) != "42" || readHeader(dead, HeaderDeadLetterPartition) != "3" {
		t.Fatalf("dead = %s %v", dead.Topic, dead.Headers)
	}
	if readHeader(dead, HeaderReplayCount) != "1" || readHeader(dead, HeaderOriginTopic) != "" {
		t.Fatalf("replay headers = %v", dead.Headers)
	}
}

func TestGroupTopicsAreNamedAfterTheGroup(t *testing.T) {
	if BuildRetryTopic("kura-projector") != "kura-projector.retry" || BuildDeadLetterTopic("kura-projector") != "kura-projector.dlq" {
		t.Fatal("unexpected group topic names")
	}
}
