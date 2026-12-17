package relay_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/internal/tracetesting"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

func buildRelay(t *testing.T, source relay.Source, producer relay.Producer, batchSize int) *relay.Relay {
	t.Helper()
	r, err := relay.New(source, producer, relay.Config{
		Source:    "kumi/core-kura",
		BatchSize: batchSize,
		Logger:    slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func countPublished(messages []outbox.Message) int {
	published := 0
	for _, m := range messages {
		if m.PublishedAt != nil {
			published++
		}
	}
	return published
}

func TestPendingMessagesArePublishedAndMarked(t *testing.T) {
	source := &memorySource{messages: []outbox.Message{buildMessage("a", 1), buildMessage("b", 1)}}
	producer := &fakeProducer{}

	if err := buildRelay(t, source, producer, 10).RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(producer.listValues(), []string{"a@1", "b@1"}) {
		t.Errorf("published = %v", producer.listValues())
	}
	if want := tenantID.String() + ":a"; string(producer.records[0].Key) != want {
		t.Errorf("key = %q, want %q", producer.records[0].Key, want)
	}
	if countPublished(source.messages) != 2 {
		t.Errorf("messages = %+v", source.messages)
	}
}

func TestBacklogLargerThanBatchIsDrained(t *testing.T) {
	source := &memorySource{}
	for version := range int64(7) {
		source.messages = append(source.messages, buildMessage("a", version))
	}
	producer := &fakeProducer{}

	if err := buildRelay(t, source, producer, 3).RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}

	if countPublished(source.messages) != 7 {
		t.Errorf("published = %v", producer.listValues())
	}
}

func TestFailureHoldsBackLaterMessagesOfTheSameKeyOnly(t *testing.T) {
	source := &memorySource{messages: []outbox.Message{
		buildMessage("a", 1), buildMessage("a", 2), buildMessage("b", 1), buildMessage("a", 3), buildMessage("b", 2),
	}}
	producer := &fakeProducer{rejected: map[string]bool{"a@2": true}}
	r := buildRelay(t, source, producer, 10)

	err := r.RelayPending(context.Background())

	if !errors.Is(err, errBrokerRejected) {
		t.Fatalf("err = %v", err)
	}
	if got := producer.listValues(); !slices.Equal(got, []string{"a@1", "b@1", "b@2"}) {
		t.Errorf("published = %v", got)
	}
	if source.messages[1].Attempts != 1 || source.messages[1].LastError == "" || source.messages[3].Attempts != 0 {
		t.Errorf("messages = %+v", source.messages)
	}

	producer.rejected = nil
	producer.records = nil
	if err := r.RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := producer.listValues(); !slices.Equal(got, []string{"a@2", "a@3"}) {
		t.Errorf("published on retry = %v", got)
	}
}

func TestSameKeyIsPublishedInAggregateVersionOrder(t *testing.T) {
	source := &memorySource{messages: []outbox.Message{buildMessage("a", 2), buildMessage("a", 1)}}
	producer := &fakeProducer{}

	if err := buildRelay(t, source, producer, 10).RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}

	if got := producer.listValues(); !slices.Equal(got, []string{"a@1", "a@2"}) {
		t.Errorf("published = %v", got)
	}
}

func TestInvalidMessageIsMarkedFailedAndBlocksItsKey(t *testing.T) {
	broken := buildMessage("a", 1)
	broken.Topic = ""
	source := &memorySource{messages: []outbox.Message{broken, buildMessage("a", 2), buildMessage("b", 1)}}
	producer := &fakeProducer{}

	err := buildRelay(t, source, producer, 10).RelayPending(context.Background())

	if !errors.Is(err, cloudevent.ErrInvalidEvent) {
		t.Fatalf("err = %v", err)
	}
	if got := producer.listValues(); !slices.Equal(got, []string{"b@1"}) {
		t.Errorf("published = %v", got)
	}
	if !strings.Contains(source.messages[0].LastError, "empty topic") {
		t.Errorf("last error = %q", source.messages[0].LastError)
	}
}

func TestMarkingFailureKeepsMessagesPendingForRepublish(t *testing.T) {
	markErr := errors.New("connection lost")
	source := &memorySource{messages: []outbox.Message{buildMessage("a", 1)}, markErr: markErr}
	producer := &fakeProducer{}
	r := buildRelay(t, source, producer, 10)

	if err := r.RelayPending(context.Background()); !errors.Is(err, markErr) {
		t.Fatalf("err = %v", err)
	}
	source.markErr = nil
	if err := r.RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(producer.records) != 2 || countPublished(source.messages) != 1 {
		t.Errorf("published = %v", producer.listValues())
	}
}

func TestFetchFailureIsReturned(t *testing.T) {
	fetchErr := errors.New("database down")
	source := &memorySource{fetchErr: fetchErr}

	err := buildRelay(t, source, &fakeProducer{}, 10).RelayPending(context.Background())

	if !errors.Is(err, fetchErr) {
		t.Fatalf("err = %v", err)
	}
}

func TestPublishSpanContinuesTheTraceStoredInTheMessage(t *testing.T) {
	recorder := tracetesting.RecordSpans(t)
	commandCtx, commandSpan := otel.Tracer("test").Start(context.Background(), "command")
	m := buildMessage("a", 1)
	m.Headers = cloudevent.BuildTraceHeaders(commandCtx)
	commandSpan.End()
	producer := &fakeProducer{}

	if err := buildRelay(t, &memorySource{messages: []outbox.Message{m}}, producer, 10).RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}

	spans := recorder.Ended()
	publish := spans[len(spans)-1]
	if publish.Name() != "publish kura.accounts" || publish.SpanKind() != trace.SpanKindProducer {
		t.Fatalf("span = %s %s", publish.Name(), publish.SpanKind())
	}
	if publish.Parent().SpanID() != commandSpan.SpanContext().SpanID() {
		t.Errorf("parent = %s", publish.Parent().SpanID())
	}
	sent := trace.SpanContextFromContext(cloudevent.ExtractTrace(context.Background(), producer.records[0]))
	if sent.SpanID() != publish.SpanContext().SpanID() {
		t.Errorf("record carries span %s, want %s", sent.SpanID(), publish.SpanContext().SpanID())
	}
}

func TestConfigWithoutSourceIsRejected(t *testing.T) {
	if _, err := relay.New(&memorySource{}, &fakeProducer{}, relay.Config{}); err == nil {
		t.Fatal("expected error")
	}
	if _, err := relay.New(nil, &fakeProducer{}, relay.Config{Source: "s"}); err == nil {
		t.Fatal("expected error")
	}
}

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) readText() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func buildShutdownRelay(t *testing.T, source relay.Source, producer relay.Producer, drainTimeout time.Duration) (*relay.Relay, *logBuffer) {
	t.Helper()
	logs := &logBuffer{}
	r, err := relay.New(source, producer, relay.Config{
		Source:       "kumi/core-kura",
		BatchSize:    2,
		DrainTimeout: drainTimeout,
		Logger:       slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, logs
}

func TestShutdownMidBatchFinishesAndMarksTheBatchWithoutStartingAnother(t *testing.T) {
	source := &memorySource{messages: []outbox.Message{
		buildMessage("a", 1), buildMessage("a", 2), buildMessage("b", 1), buildMessage("b", 2),
	}}
	ctx, shutdown := context.WithCancel(context.Background())
	defer shutdown()
	producer := &fakeProducer{onProduce: func(context.Context) error {
		shutdown()
		return nil
	}}
	r, logs := buildShutdownRelay(t, source, producer, time.Second)

	if err := r.RelayPending(ctx); err != nil {
		t.Fatalf("err = %v", err)
	}

	if source.batches != 1 {
		t.Errorf("batches = %d, want 1", source.batches)
	}
	if !slices.Equal(producer.listValues(), []string{"a@1", "a@2"}) {
		t.Errorf("published = %v", producer.listValues())
	}
	if countPublished(source.messages) != 2 || source.messages[0].PublishedAt == nil || source.messages[1].PublishedAt == nil {
		t.Errorf("messages = %+v", source.messages)
	}
	if strings.Contains(logs.readText(), "level=ERROR") || strings.Contains(logs.readText(), "level=WARN") {
		t.Errorf("logs = %s", logs.readText())
	}

	producer.onProduce = nil
	if err := r.RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(producer.listValues(), []string{"a@1", "a@2", "b@1", "b@2"}) {
		t.Errorf("published after restart = %v", producer.listValues())
	}
}

func TestDrainTimeoutReturnsTheBatchToPendingWithoutCountingAnAttempt(t *testing.T) {
	source := &memorySource{messages: []outbox.Message{buildMessage("a", 1), buildMessage("b", 1)}}
	ctx, shutdown := context.WithCancel(context.Background())
	defer shutdown()
	producer := &fakeProducer{onProduce: func(publishCtx context.Context) error {
		shutdown()
		<-publishCtx.Done()
		return publishCtx.Err()
	}}
	r, logs := buildShutdownRelay(t, source, producer, 50*time.Millisecond)

	if err := r.RelayPending(ctx); err != nil {
		t.Fatalf("err = %v", err)
	}

	if countPublished(source.messages) != 0 {
		t.Errorf("messages = %+v", source.messages)
	}
	for _, m := range source.messages {
		if m.Attempts != 0 || m.LastError != "" {
			t.Errorf("message %s attempts = %d, last error = %q", m.AggregateID, m.Attempts, m.LastError)
		}
	}
	if !strings.Contains(logs.readText(), "level=WARN") || strings.Contains(logs.readText(), "level=ERROR") {
		t.Errorf("logs = %s", logs.readText())
	}
}
