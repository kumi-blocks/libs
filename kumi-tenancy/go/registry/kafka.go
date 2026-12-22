package registry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
)

const (
	kafkaFeedName         = "tenant-registry-kafka"
	catchUpPollEvery      = time.Second
	topicRetryEvery       = 2 * time.Second
	defaultReloadDeadline = 30 * time.Second
)

var (
	ErrNotLoaded = errors.New("registry: tenant feed not loaded yet")
	// ErrTopicMisconfigured stops the product: a tenant topic with time retention silently drops the tenants that do
	// not change for a while (ADR 09, the weak point).
	ErrTopicMisconfigured = errors.New("registry: tenant topic must be compacted with exactly one partition")
	errTopicMissing       = errors.New("registry: tenant topic does not exist yet")
)

type KafkaConfig struct {
	Brokers        []string
	Topic          string
	StaleAfter     time.Duration
	ReloadDeadline time.Duration
	Logger         *slog.Logger
	Clock          clock.Clock
	ClientOptions  []kgo.Opt
}

// KafkaFeed reads the compacted tenant topic from offset 0 with no consumer group: the topic is the snapshot and what
// follows are the changes. Ready passes once it read up to the end the topic had when it started. A heartbeat that
// does not match the registry makes it read the topic again into a new registry and swap it in.
type KafkaFeed struct {
	cfg      KafkaConfig
	registry *Registry
	client   *kgo.Client
	admin    *kadm.Client
	fresh    *freshness
	logger   *slog.Logger
	ready    atomic.Bool
	loaded   chan struct{}
	end      int64
}

func NewKafkaFeed(cfg KafkaConfig, registry *Registry) (*KafkaFeed, error) {
	if len(cfg.Brokers) == 0 || registry == nil {
		return nil, errors.New("registry: kafka feed needs brokers and a registry")
	}
	if cfg.Topic == "" {
		cfg.Topic = DefaultTopic
	}
	if cfg.StaleAfter <= 0 {
		cfg.StaleAfter = 90 * time.Second
	}
	if cfg.ReloadDeadline <= 0 {
		cfg.ReloadDeadline = defaultReloadDeadline
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.System()
	}
	opts := []kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumeTopics(cfg.Topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
	}
	client, err := kgo.NewClient(append(opts, cfg.ClientOptions...)...)
	if err != nil {
		return nil, err
	}
	logger := cfg.Logger.With("component", kafkaFeedName, "topic", cfg.Topic)
	f := &KafkaFeed{
		cfg: cfg, registry: registry, client: client, admin: kadm.NewClient(client),
		fresh: newFreshness(cfg.Clock, cfg.StaleAfter, logger), logger: logger, loaded: make(chan struct{}), end: -1,
	}
	registry.trackFreshness(f.fresh)
	return f, nil
}

func (f *KafkaFeed) Name() string { return kafkaFeedName }

// Ready is an app.ReadinessCheck.
func (f *KafkaFeed) Ready(context.Context) error {
	if !f.ready.Load() {
		return ErrNotLoaded
	}
	return nil
}

// WaitLoaded blocks until the first load of the topic ends.
func (f *KafkaFeed) WaitLoaded(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.loaded:
		return nil
	}
}

func (f *KafkaFeed) Run(ctx context.Context) error {
	defer f.client.Close()
	registration, err := registerMetrics(f.registry, f.fresh)
	if err != nil {
		return err
	}
	defer func() { _ = registration.Unregister() }()
	go f.fresh.watch(ctx)
	if err := f.waitForTopic(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	for {
		fetches := f.poll(ctx)
		if ctx.Err() != nil || fetches.IsClientClosed() {
			return nil
		}
		fetches.EachError(func(_ string, partition int32, err error) {
			if !errors.Is(err, context.DeadlineExceeded) {
				f.logger.WarnContext(ctx, "fetch failed", "partition", partition, "error", err)
			}
		})
		fetches.EachRecord(func(record *kgo.Record) {
			f.handleRecord(ctx, record)
			f.markRead(ctx, record.Offset)
		})
	}
}

func (f *KafkaFeed) poll(ctx context.Context) kgo.Fetches {
	if f.ready.Load() {
		return f.client.PollFetches(ctx)
	}
	pollCtx, cancel := context.WithTimeout(ctx, catchUpPollEvery)
	defer cancel()
	return f.client.PollFetches(pollCtx)
}

// waitForTopic checks the topic and reads where it ends. A missing topic or an unreachable broker is retried, so the
// replica stays not ready; a misconfigured topic stops the product.
func (f *KafkaFeed) waitForTopic(ctx context.Context) error {
	for {
		err := f.loadEnd(ctx)
		if err == nil || errors.Is(err, ErrTopicMisconfigured) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		f.logger.WarnContext(ctx, "tenant topic not available yet", "error", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(topicRetryEvery):
		}
	}
}

func (f *KafkaFeed) loadEnd(ctx context.Context) error {
	if err := CheckTopic(ctx, f.admin, f.cfg.Topic); err != nil {
		return err
	}
	starts, err := f.admin.ListStartOffsets(ctx, f.cfg.Topic)
	if err == nil {
		err = starts.Error()
	}
	ends, endErr := f.admin.ListEndOffsets(ctx, f.cfg.Topic)
	if endErr == nil {
		endErr = ends.Error()
	}
	if err = errors.Join(err, endErr); err != nil {
		return err
	}
	start, _ := starts.Lookup(f.cfg.Topic, 0)
	end, _ := ends.Lookup(f.cfg.Topic, 0)
	f.end = end.Offset
	if start.Offset >= end.Offset {
		f.markLoaded(ctx)
	}
	return nil
}

func (f *KafkaFeed) markRead(ctx context.Context, offset int64) {
	if !f.ready.Load() && f.end >= 0 && offset+1 >= f.end {
		f.markLoaded(ctx)
	}
}

func (f *KafkaFeed) markLoaded(ctx context.Context) {
	if !f.ready.Swap(true) {
		close(f.loaded)
		count, _ := f.registry.ReadDigest()
		f.logger.InfoContext(ctx, "tenant registry loaded", "tenants", count)
	}
}

func (f *KafkaFeed) handleRecord(ctx context.Context, record *kgo.Record) {
	if string(record.Key) == CheckpointKey {
		f.handleCheckpoint(ctx, record)
		return
	}
	if err := applyRecord(f.registry, record); err != nil {
		f.logger.WarnContext(ctx, "invalid tenant record skipped", "offset", record.Offset, "error", err)
	}
}

func (f *KafkaFeed) handleCheckpoint(ctx context.Context, record *kgo.Record) {
	checkpoint, err := ParseCheckpoint(record.Value)
	if err != nil {
		f.logger.WarnContext(ctx, "invalid checkpoint skipped", "offset", record.Offset, "error", err)
		return
	}
	if f.registry.Matches(checkpoint) {
		f.fresh.markFresh(checkpoint.PublishedAt)
		return
	}
	count, digest := f.registry.ReadDigest()
	f.logger.WarnContext(ctx, "registry does not match the checkpoint, reading the topic again",
		"offset", record.Offset, "tenants", count, "digest", FormatDigest(digest), "want_tenants", checkpoint.Tenants, "want_digest", checkpoint.Digest)
	reloaded, err := f.readUntil(ctx, record.Offset)
	if err != nil {
		f.logger.ErrorContext(ctx, "tenant topic reload failed, keeping the current registry", "error", err)
		return
	}
	f.registry.Replace(reloaded)
	if f.registry.Matches(checkpoint) {
		f.fresh.markFresh(checkpoint.PublishedAt)
		return
	}
	f.fresh.mismatches.Add(1)
	count, digest = f.registry.ReadDigest()
	f.logger.ErrorContext(ctx, "tenant topic does not match its checkpoint after a full reload",
		"offset", record.Offset, "tenants", count, "digest", FormatDigest(digest), "want_tenants", checkpoint.Tenants, "want_digest", checkpoint.Digest)
}

// readUntil reads the topic from its start into a new registry, up to the record before offset upTo.
func (f *KafkaFeed) readUntil(ctx context.Context, upTo int64) (*Registry, error) {
	reloaded := New()
	if upTo <= 0 {
		return reloaded, nil
	}
	opts := []kgo.Opt{
		kgo.SeedBrokers(f.cfg.Brokers...),
		kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{f.cfg.Topic: {0: kgo.NewOffset().AtStart()}}),
	}
	client, err := kgo.NewClient(append(opts, f.cfg.ClientOptions...)...)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	readCtx, cancel := context.WithTimeout(ctx, f.cfg.ReloadDeadline)
	defer cancel()
	for {
		fetches := client.PollFetches(readCtx)
		if err := readCtx.Err(); err != nil {
			return nil, fmt.Errorf("registry: read tenant topic up to offset %d: %w", upTo, err)
		}
		done := false
		fetches.EachRecord(func(record *kgo.Record) {
			if done || record.Offset >= upTo {
				done = true
				return
			}
			if string(record.Key) != CheckpointKey {
				_ = applyRecord(reloaded, record)
			}
			done = record.Offset+1 >= upTo
		})
		if done {
			return reloaded, nil
		}
	}
}

// applyRecord applies one tenant record: a null value is a tombstone, any other value is the whole state.
func applyRecord(registry *Registry, record *kgo.Record) error {
	tenantID, err := ParseKeyTenant(record.Key)
	if err != nil {
		return err
	}
	if record.Value == nil {
		registry.Remove(tenantID)
		return nil
	}
	rec, err := ParseRecord(record.Value)
	if err != nil {
		return err
	}
	if rec.TenantID != tenantID {
		return fmt.Errorf("registry: record of tenant %s under key %q", rec.TenantID, record.Key)
	}
	registry.Apply(rec)
	return nil
}

// CheckTopic confirms the tenant topic exists, is compacted with no time retention and has one partition.
func CheckTopic(ctx context.Context, admin *kadm.Client, topic string) error {
	details, err := admin.ListTopics(ctx, topic)
	if err != nil {
		return err
	}
	detail, ok := details[topic]
	if !ok || errors.Is(detail.Err, kerr.UnknownTopicOrPartition) {
		return errTopicMissing
	}
	if detail.Err != nil {
		return detail.Err
	}
	if len(detail.Partitions) != 1 {
		return fmt.Errorf("%w: %s has %d partitions", ErrTopicMisconfigured, topic, len(detail.Partitions))
	}
	configs, err := admin.DescribeTopicConfigs(ctx, topic)
	if err != nil {
		return err
	}
	config, err := configs.On(topic, nil)
	if err != nil {
		return err
	}
	if config.Err != nil {
		return config.Err
	}
	for _, c := range config.Configs {
		if c.Key == "cleanup.policy" && c.Value != nil && strings.TrimSpace(*c.Value) != "compact" {
			return fmt.Errorf("%w: %s has cleanup.policy=%s", ErrTopicMisconfigured, topic, *c.Value)
		}
	}
	return nil
}
