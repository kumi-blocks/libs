package rotation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/twmb/franz-go/pkg/kgo"
)

// EventType is the type Kagi writes in its outbox (ADR 08, ADR 25); the watcher takes any major of its family.
const (
	EventType    = "kagi.key.rotated.v1"
	DefaultTopic = "kagi.key.v1"
	watcherName  = "jwks-rotation-watcher"
)

// Refresher fetches the JWKS again and swaps the cache only when the fetch succeeds, so verification keeps the
// current keys while the issuer is slow. auth.RemoteKeySet implements it.
type Refresher interface {
	Refresh(ctx context.Context) error
}

func IsKeyRotated(eventType string) bool {
	return cloudevent.IsSameFamily(eventType, EventType)
}

func NewHandler(keys Refresher, logger *slog.Logger) consumer.Handler {
	return func(ctx context.Context, event cloudevent.Event) error {
		if !IsKeyRotated(event.Type) {
			return nil
		}
		if err := keys.Refresh(ctx); err != nil {
			return fmt.Errorf("rotation: refresh jwks: %w", err)
		}
		logger.InfoContext(ctx, "jwks refreshed after key rotation", "event_id", event.ID.String(), "source", event.Source)
		return nil
	}
}

type WatcherConfig struct {
	Brokers       []string
	Topic         string
	Logger        *slog.Logger
	ClientOptions []kgo.Opt
}

// Watcher reads without a consumer group so that every replica sees every rotation and refreshes its own cache.
type Watcher struct {
	client *kgo.Client
	handle consumer.Handler
	logger *slog.Logger
}

func NewWatcher(cfg WatcherConfig, keys Refresher) (*Watcher, error) {
	if len(cfg.Brokers) == 0 || keys == nil {
		return nil, errors.New("rotation: brokers and keys are required")
	}
	if cfg.Topic == "" {
		cfg.Topic = DefaultTopic
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	opts := []kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumeTopics(cfg.Topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtEnd()),
	}
	client, err := kgo.NewClient(append(opts, cfg.ClientOptions...)...)
	if err != nil {
		return nil, err
	}
	logger := cfg.Logger.With("component", watcherName)
	return &Watcher{client: client, handle: NewHandler(keys, logger), logger: logger}, nil
}

func (w *Watcher) Name() string { return watcherName }

func (w *Watcher) Run(ctx context.Context) error {
	defer w.client.Close()
	for {
		fetches := w.client.PollFetches(ctx)
		if ctx.Err() != nil || fetches.IsClientClosed() {
			return nil
		}
		fetches.EachError(func(topic string, partition int32, err error) {
			w.logger.WarnContext(ctx, "fetch failed", "topic", topic, "partition", partition, "error", err)
		})
		fetches.EachRecord(func(record *kgo.Record) {
			w.handleRecord(ctx, record)
		})
	}
}

func (w *Watcher) handleRecord(ctx context.Context, record *kgo.Record) {
	event, err := cloudevent.ParseRecord(record)
	if err != nil {
		w.logger.WarnContext(ctx, "invalid key rotation record skipped", "topic", record.Topic, "offset", record.Offset, "error", err)
		return
	}
	if err := w.handle(ctx, event); err != nil {
		w.logger.ErrorContext(ctx, "key rotation handling failed", "event_id", event.ID.String(), "error", err)
	}
}
