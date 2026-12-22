package revocation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

const (
	watcherName      = "access-revocation-watcher"
	catchUpPollEvery = time.Second
)

var ErrNotCaughtUp = errors.New("revocation: still reading the revocations of the lookback")

type WatcherConfig struct {
	Brokers       []string
	Topic         string
	Lookback      time.Duration
	Logger        *slog.Logger
	ClientOptions []kgo.Opt
}

// Watcher reads without a consumer group, from now minus the lookback, so that every replica rebuilds every
// revocation a still valid token may hit, also right after it starts. Ready fails until the watcher has read the
// topic up to where it ended when Run started, so a new replica takes no traffic before it knows the revocations.
type Watcher struct {
	client  *kgo.Client
	admin   *kadm.Client
	topic   string
	since   int64
	handle  consumer.Handler
	logger  *slog.Logger
	ready   atomic.Bool
	pending map[int32]int64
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
	return &Watcher{client: client, admin: kadm.NewClient(client), topic: cfg.Topic, since: since, handle: NewHandler(revocations, logger), logger: logger}, nil
}

// Ready is an app.ReadinessCheck.
func (w *Watcher) Ready(context.Context) error {
	if !w.ready.Load() {
		return fmt.Errorf("%w from %s", ErrNotCaughtUp, w.topic)
	}
	return nil
}

func (w *Watcher) Name() string { return watcherName }

func (w *Watcher) Run(ctx context.Context) error {
	defer w.client.Close()
	for {
		if w.pending == nil {
			w.loadPending(ctx)
		}
		fetches := w.poll(ctx)
		if ctx.Err() != nil || fetches.IsClientClosed() {
			return nil
		}
		fetches.EachError(func(topic string, partition int32, err error) {
			if !errors.Is(err, context.DeadlineExceeded) {
				w.logger.WarnContext(ctx, "fetch failed", "topic", topic, "partition", partition, "error", err)
			}
		})
		fetches.EachRecord(func(record *kgo.Record) {
			w.handleRecord(ctx, record)
			w.markRead(ctx, record)
		})
	}
}

func (w *Watcher) poll(ctx context.Context) kgo.Fetches {
	if w.ready.Load() {
		return w.client.PollFetches(ctx)
	}
	pollCtx, cancel := context.WithTimeout(ctx, catchUpPollEvery)
	defer cancel()
	return w.client.PollFetches(pollCtx)
}

func (w *Watcher) loadPending(ctx context.Context) {
	starts, err := w.admin.ListOffsetsAfterMilli(ctx, w.since, w.topic)
	if err == nil {
		err = starts.Error()
	}
	ends, endErr := w.admin.ListEndOffsets(ctx, w.topic)
	if endErr == nil {
		endErr = ends.Error()
	}
	if err = errors.Join(err, endErr); err != nil {
		w.logger.WarnContext(ctx, "the service is not ready until it reads the access revocations, and their topic did not answer", "topic", w.topic, "error", err)
		return
	}
	pending := map[int32]int64{}
	ends.Each(func(end kadm.ListedOffset) {
		if start, ok := starts.Lookup(end.Topic, end.Partition); !ok || start.Offset < end.Offset {
			pending[end.Partition] = end.Offset
		}
	})
	w.pending = pending
	w.markReadyIfCaughtUp(ctx)
}

func (w *Watcher) markRead(ctx context.Context, record *kgo.Record) {
	if end, ok := w.pending[record.Partition]; ok && record.Offset+1 >= end {
		delete(w.pending, record.Partition)
		w.markReadyIfCaughtUp(ctx)
	}
}

func (w *Watcher) markReadyIfCaughtUp(ctx context.Context) {
	if w.pending != nil && len(w.pending) == 0 && !w.ready.Swap(true) {
		w.logger.InfoContext(ctx, "access revocations caught up", "topic", w.topic)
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
