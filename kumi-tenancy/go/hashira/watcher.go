package hashira

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"github.com/twmb/franz-go/pkg/kgo"
)

const (
	EventTypePrefix = "hashira.tenant."
	watcherName     = "hashira-tenant-watcher"
)

type Cache interface {
	ApplyTenant(t tenantsrest.Tenant)
	Invalidate(id ids.UUID)
	InvalidateAll()
}

func IsTenantEvent(eventType string) bool {
	return strings.HasPrefix(eventType, EventTypePrefix)
}

func NewHandler(cache Cache, logger *slog.Logger) consumer.Handler {
	return func(ctx context.Context, event cloudevent.Event) error {
		if !IsTenantEvent(event.Type) {
			return nil
		}
		id, ok := parseSubject(event.Subject)
		if !ok {
			cache.InvalidateAll()
			logger.WarnContext(ctx, "tenant event without a tenant subject, cache dropped", "event_id", event.ID.String(), "event_type", event.Type)
			return nil
		}
		var t tenantsrest.Tenant
		if err := json.Unmarshal(event.Data, &t); err == nil && ids.UUID(t.Id) == id {
			cache.ApplyTenant(t)
		} else {
			cache.Invalidate(id)
		}
		logger.InfoContext(ctx, "tenant cache updated", "event_id", event.ID.String(), "event_type", event.Type, "tenant_id", id.String())
		return nil
	}
}

func parseSubject(subject string) (ids.UUID, bool) {
	id, err := ids.Parse(subject)
	return id, err == nil && !id.IsNil()
}

type WatcherConfig struct {
	Brokers       []string
	Topic         string
	Logger        *slog.Logger
	ClientOptions []kgo.Opt
}

// Watcher reads without a consumer group so that every replica sees every tenant event and updates its own cache.
type Watcher struct {
	client *kgo.Client
	handle consumer.Handler
	logger *slog.Logger
}

func NewWatcher(cfg WatcherConfig, cache Cache) (*Watcher, error) {
	if len(cfg.Brokers) == 0 || cache == nil {
		return nil, errors.New("hashira: brokers and cache are required")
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
	return &Watcher{client: client, handle: NewHandler(cache, logger), logger: logger}, nil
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
		w.logger.WarnContext(ctx, "invalid tenant event record skipped", "topic", record.Topic, "offset", record.Offset, "error", err)
		return
	}
	if err := w.handle(ctx, event); err != nil {
		w.logger.ErrorContext(ctx, "tenant event handling failed", "event_id", event.ID.String(), "error", err)
	}
}
