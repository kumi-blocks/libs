package relay_test

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-store/go/outbox"

	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

func buildMaintainedRelay(t *testing.T, source relay.Source, producer relay.Producer, logs *logBuffer, now func() time.Time) *relay.Relay {
	t.Helper()
	r, err := relay.New(source, producer, relay.Config{
		Source:      "/kura",
		MaxAttempts: 2,
		Logger:      slog.New(slog.NewTextHandler(logs, nil)),
		Now:         now,
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestQuarantinedMessageFreesItsKey(t *testing.T) {
	broken := buildMessage("a", 1)
	broken.EventType = "kura.account.Changed"
	source := &memorySource{messages: []outbox.Message{broken, buildMessage("a", 2)}}
	producer := &fakeProducer{}
	logs := &logBuffer{}
	r := buildMaintainedRelay(t, source, producer, logs, time.Now)

	for range 3 {
		_ = r.RelayPending(context.Background())
	}

	if got := producer.listValues(); !slices.Equal(got, []string{"a@2"}) {
		t.Fatalf("published = %v", got)
	}
	if source.messages[0].Attempts != 2 || source.messages[0].PublishedAt != nil {
		t.Fatalf("broken message = %+v", source.messages[0])
	}
	if !strings.Contains(logs.readText(), "outbox message quarantined") {
		t.Fatalf("logs = %s", logs.readText())
	}
}

func TestPublishedMessagesAreDeletedAfterTheRetention(t *testing.T) {
	old, recent := time.Now().Add(-8*24*time.Hour), time.Now().Add(-time.Hour)
	messages := make([]outbox.Message, 0, 3)
	messages = append(messages, buildMessage("a", 1), buildMessage("b", 1), buildMessage("c", 1))
	messages[0].PublishedAt, messages[1].PublishedAt = &old, &recent
	source := &memorySource{messages: messages}
	now := time.Now()
	r := buildMaintainedRelay(t, source, &fakeProducer{}, &logBuffer{}, func() time.Time { return now })

	if err := r.RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(source.messages) != 2 || source.messages[0].AggregateID != "b" {
		t.Fatalf("messages = %+v", source.messages)
	}
	source.messages[0].PublishedAt = &old
	if err := r.RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(source.messages) != 2 {
		t.Fatalf("cleanup ran again inside the interval: %d messages", len(source.messages))
	}
	now = now.Add(relay.DefaultCleanupInterval)
	if err := r.RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(source.messages) != 1 {
		t.Fatalf("messages after the interval = %d", len(source.messages))
	}
}

func TestBacklogMetricsAreRegistered(t *testing.T) {
	registration, err := relay.RegisterMetrics()
	if err != nil {
		t.Fatal(err)
	}
	if err := registration.Unregister(); err != nil {
		t.Fatal(err)
	}
}

func TestTypeOfAnotherProductIsNotPublished(t *testing.T) {
	foreign := buildMessage("a", 1)
	foreign.EventType = "kagi.access.revoked.v1"
	source := &memorySource{messages: []outbox.Message{foreign}}
	producer := &fakeProducer{}

	err := buildRelay(t, source, producer, 10).RelayPending(context.Background())

	if err == nil || len(producer.records) != 0 || !strings.Contains(source.messages[0].LastError, "does not belong") {
		t.Fatalf("err = %v, published = %d, last error = %q", err, len(producer.records), source.messages[0].LastError)
	}
}
