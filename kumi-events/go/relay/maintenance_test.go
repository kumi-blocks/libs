package relay_test

import (
	"context"
	"errors"
	"log/slog"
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

func TestFailedCleanupKeepsThePublishedMarksAndWaitsForTheNextInterval(t *testing.T) {
	old := time.Now().Add(-8 * 24 * time.Hour)
	expired := buildMessage("a", 1)
	expired.PublishedAt = &old
	source := &memorySource{messages: []outbox.Message{expired, buildMessage("b", 1)}, deleteErr: errors.New("statement timeout")}
	producer, logs := &fakeProducer{}, &logBuffer{}
	now := time.Now()
	r := buildMaintainedRelay(t, source, producer, logs, func() time.Time { return now })

	if err := r.RelayPending(context.Background()); err != nil {
		t.Fatalf("a failed cleanup stopped the relay: %v", err)
	}
	if countPublished(source.messages) != 2 || !strings.Contains(logs.readText(), "statement timeout") {
		t.Fatalf("messages = %+v, logs = %s", source.messages, logs.readText())
	}

	source.deleteErr = nil
	if err := r.RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(source.messages) != 2 {
		t.Fatal("cleanup ran again inside the interval")
	}
	now = now.Add(relay.DefaultCleanupInterval)
	if err := r.RelayPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(source.messages) != 1 || len(producer.records) != 1 {
		t.Fatalf("messages = %d, published = %v", len(source.messages), producer.listValues())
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
