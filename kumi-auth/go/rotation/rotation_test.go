package rotation

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/twmb/franz-go/pkg/kgo"
)

type countingKeys struct{ calls atomic.Int32 }

func (c *countingKeys) Refresh(context.Context) error {
	c.calls.Add(1)
	return nil
}

var quiet = slog.New(slog.DiscardHandler)

func TestIsKeyRotated(t *testing.T) {
	for eventType, want := range map[string]bool{
		"kagi.key.rotated":     false,
		"kagi.key.rotated.v1":  true,
		"kagi.key.rotated.v2":  true,
		"kagi.key.rotated.v12": true,
		"kagi.key.created.v1":  false,
		"kagi.key.rotatedx":    false,
		"kura.hold.created.v1": false,
		"":                     false,
	} {
		if got := IsKeyRotated(eventType); got != want {
			t.Errorf("%q = %v", eventType, got)
		}
	}
}

func TestEventTypeIsANameTheKagiRelayPublishes(t *testing.T) {
	if err := cloudevent.ValidateNames(cloudevent.BuildSource("kagi"), EventType); err != nil {
		t.Fatal(err)
	}
}

func TestHandlerRefreshesOnlyOnRotation(t *testing.T) {
	keys := &countingKeys{}
	handle := NewHandler(keys, quiet)
	for _, eventType := range []string{"kagi.key.created.v1", "kagi.key.rotated", EventType} {
		if err := handle(context.Background(), cloudevent.Event{ID: ids.NewV7(), Type: eventType}); err != nil {
			t.Fatal(err)
		}
	}
	if keys.calls.Load() != 1 {
		t.Fatalf("refreshes = %d", keys.calls.Load())
	}
}

func TestNewWatcherNeedsBrokersAndKeys(t *testing.T) {
	if _, err := NewWatcher(WatcherConfig{}, &countingKeys{}); err == nil {
		t.Fatal("want error without brokers")
	}
	if _, err := NewWatcher(WatcherConfig{Brokers: []string{"localhost:1"}}, nil); err == nil {
		t.Fatal("want error without keys")
	}
}

func TestWatcherSkipsInvalidRecords(t *testing.T) {
	keys := &countingKeys{}
	w, err := NewWatcher(WatcherConfig{Brokers: []string{"localhost:1"}, Logger: quiet}, keys)
	if err != nil {
		t.Fatal(err)
	}
	defer w.client.Close()
	if w.Name() != watcherName {
		t.Fatalf("name = %s", w.Name())
	}
	w.handleRecord(context.Background(), &kgo.Record{Topic: DefaultTopic})
	w.handleRecord(context.Background(), BuildRecord(DefaultTopic, ids.NewV7(), ids.NewV7(), EventType))
	if keys.calls.Load() != 1 {
		t.Fatalf("refreshes = %d", keys.calls.Load())
	}
}

func TestRunStopsWithTheContext(t *testing.T) {
	w, err := NewWatcher(WatcherConfig{Brokers: []string{"localhost:1"}, Logger: quiet}, &countingKeys{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.Run(ctx); err != nil {
		t.Fatal(err)
	}
}
