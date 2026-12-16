package revocation

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/twmb/franz-go/pkg/kgo"
)

const watcherName = "access-revocation-watcher"

type WatcherConfig struct {
	Brokers       []string
	Topic         string
	Lookback      time.Duration
	Logger        *slog.Logger
	ClientOptions []kgo.Opt
}

// Watcher reads without a consumer group, from now minus the lookback, so that every replica rebuilds every
// revocation a still valid token may hit, also right after it starts.
type Watcher struct {
	client *kgo.Client
	handle consumer.Handler
	logger *slog.Logger
}

func NewWatcher(cfg WatcherConfig, revocations Recorder) (*Watcher, error) {
	if len(cfg.Brokers) == 0 || revocations == nil {
		return nil, errors.New("revocation: brokers and revocations are required")
	}
	if cfg.Topic == "" {
		cfg.Topic = DefaultTopic
	}
	if cfg.Lookback <= 0 {
		cfg.Lookback = DefaultLookback
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	since := time.Now().Add(-cfg.Lookback).UnixMilli()
	opts := []kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumeTopics(cfg.Topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AfterMilli(since)),
	}
	client, err := kgo.NewClient(append(opts, cfg.ClientOptions...)...)
	if err != nil {
		return nil, err
	}
	logger := cfg.Logger.With("component", watcherName)
	return &Watcher{client: client, handle: NewHandler(revocations, logger), logger: logger}, nil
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
		w.logger.WarnContext(ctx, "invalid access revocation record skipped", "topic", record.Topic, "offset", record.Offset, "error", err)
		return
	}
	if err := w.handle(ctx, event); err != nil {
		w.logger.ErrorContext(ctx, "access revocation handling failed", "event_id", event.ID.String(), "error", err)
	}
}
