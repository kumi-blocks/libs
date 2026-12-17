package cloudevent_test

import (
	"context"
	"errors"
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

func readHeaders(r *kgo.Record) map[string]string {
	headers := map[string]string{}
	for _, h := range r.Headers {
		headers[h.Key] = string(h.Value)
	}
	return headers
}

func TestMessageBecomesBinaryModeRecord(t *testing.T) {
	m := buildMessage()

	record, err := cloudevent.BuildRecord("kumi/core-kura", m)
	if err != nil {
		t.Fatal(err)
	}

	if record.Topic != "kura.accounts" {
		t.Errorf("topic = %q", record.Topic)
	}
	if want := m.TenantID.String() + ":acc-1"; string(record.Key) != want {
		t.Errorf("key = %q, want %q", record.Key, want)
	}
	if string(record.Value) != `{"id":"acc-1"}` {
		t.Errorf("value = %q", record.Value)
	}
	headers := readHeaders(record)
	for key, want := range map[string]string{
		"ce_specversion":      "1.0",
		"ce_id":               m.ID.String(),
		"ce_source":           "kumi/core-kura",
		"ce_type":             "kura.account.created.v1",
		"ce_time":             "2026-12-13T10:30:00.123Z",
		"ce_subject":          "acc-1",
		"ce_tenantid":         m.TenantID.String(),
		"ce_aggregatetype":    "account",
		"ce_aggregateversion": "7",
		"content-type":        "application/json",
	} {
		if headers[key] != want {
			t.Errorf("header %s = %q, want %q", key, headers[key], want)
		}
	}
}

func TestMessageHeadersAreCopiedButCannotOverrideAttributes(t *testing.T) {
	m := buildMessage()
	m.Headers = map[string]string{"content-type": "application/protobuf", "x-request-id": "r-1", "ce_id": "forged", "ce_tenantid": "forged"}

	record, err := cloudevent.BuildRecord("kumi/core-kura", m)
	if err != nil {
		t.Fatal(err)
	}

	headers := readHeaders(record)
	if headers["content-type"] != "application/protobuf" || headers["x-request-id"] != "r-1" {
		t.Errorf("headers = %v", headers)
	}
	if headers["ce_id"] != m.ID.String() || headers["ce_tenantid"] != m.TenantID.String() {
		t.Errorf("reserved headers overridden: %v", headers)
	}
	if len(record.Headers) != len(headers) {
		t.Errorf("duplicated header keys: %v", record.Headers)
	}
}

func TestIncompleteMessageIsRejected(t *testing.T) {
	for name, mutate := range map[string]func(*outbox.Message){
		"id":           func(m *outbox.Message) { m.ID = ids.Nil },
		"tenant id":    func(m *outbox.Message) { m.TenantID = ids.Nil },
		"aggregate id": func(m *outbox.Message) { m.AggregateID = "" },
		"event type":   func(m *outbox.Message) { m.EventType = "" },
		"topic":        func(m *outbox.Message) { m.Topic = "" },
	} {
		t.Run(name, func(t *testing.T) {
			m := buildMessage()
			mutate(&m)
			if _, err := cloudevent.BuildRecord("kumi/core-kura", m); !errors.Is(err, cloudevent.ErrInvalidEvent) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestRecordIsParsedBackIntoEvent(t *testing.T) {
	m := buildMessage()
	record, err := cloudevent.BuildRecord("kumi/core-kura", m)
	if err != nil {
		t.Fatal(err)
	}

	event, err := cloudevent.ParseRecord(record)
	if err != nil {
		t.Fatal(err)
	}

	if event.ID != m.ID || event.TenantID != m.TenantID || event.Type != m.EventType || event.Source != "kumi/core-kura" {
		t.Errorf("event = %+v", event)
	}
	if event.Subject != "acc-1" || event.AggregateType != "account" || event.AggregateVersion != 7 {
		t.Errorf("event = %+v", event)
	}
	if !event.Time.Equal(m.CreatedAt) || event.DataContentType != "application/json" || string(event.Data) != `{"id":"acc-1"}` {
		t.Errorf("event = %+v", event)
	}
}

func TestRecordWithoutRequiredAttributesFailsToParse(t *testing.T) {
	for _, missing := range []string{"ce_specversion", "ce_id", "ce_source", "ce_type", "ce_tenantid"} {
		t.Run(missing, func(t *testing.T) {
			record, err := cloudevent.BuildRecord("kumi/core-kura", buildMessage())
			if err != nil {
				t.Fatal(err)
			}
			kept := record.Headers[:0]
			for _, h := range record.Headers {
				if h.Key != missing {
					kept = append(kept, h)
				}
			}
			record.Headers = kept

			if _, err := cloudevent.ParseRecord(record); !errors.Is(err, cloudevent.ErrInvalidEvent) {
				t.Fatalf("err = %v", err)
			}
		})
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
	record, err := cloudevent.BuildRecord("kumi/core-kura", m)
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
