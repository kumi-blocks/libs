package cloudevent_test

import (
	"context"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

func buildMessage() outbox.Message {
	return outbox.Message{
		ID:               ids.NewV7(),
		TenantID:         ids.NewV7(),
		AggregateType:    "account",
		AggregateID:      "acc-1",
		AggregateVersion: 7,
		EventType:        "kura.account.created.v1",
		Topic:            "kura.accounts",
		Payload:          []byte(`{"id":"acc-1"}`),
		CreatedAt:        time.Date(2026, 12, 13, 10, 30, 0, 123_000_000, time.UTC),
	}
}

func TestTraceHeadersRoundTrip(t *testing.T) {
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1, 2, 3},
		SpanID:     trace.SpanID{4, 5, 6},
		TraceFlags: trace.FlagsSampled,
	})

	headers := cloudevent.BuildTraceHeaders(trace.ContextWithSpanContext(context.Background(), sc))
	m := buildMessage()
	m.Headers = headers
	record, err := cloudevent.BuildRecord("/kura", m)
	if err != nil {
		t.Fatal(err)
	}

	got := trace.SpanContextFromContext(cloudevent.ExtractTrace(context.Background(), record))
	if got.TraceID() != sc.TraceID() || got.SpanID() != sc.SpanID() || !got.IsRemote() {
		t.Errorf("span context = %+v", got)
	}
}

func TestInjectedTraceReplacesPreviousTraceparent(t *testing.T) {
	record := &kgo.Record{Headers: []kgo.RecordHeader{{Key: "traceparent", Value: []byte("00-old")}}}
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{9}, SpanID: trace.SpanID{8}})

	cloudevent.InjectTrace(trace.ContextWithSpanContext(context.Background(), sc), record)

	if len(record.Headers) != 1 {
		t.Fatalf("headers = %v", record.Headers)
	}
	if got := trace.SpanContextFromContext(cloudevent.ExtractTrace(context.Background(), record)); got.TraceID() != sc.TraceID() {
		t.Errorf("trace id = %s", got.TraceID())
	}
}
