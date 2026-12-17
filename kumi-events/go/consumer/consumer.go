package consumer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/twmb/franz-go/pkg/kgo"
)

const (
	DefaultMaxAttempts    = 5
	DefaultInitialBackoff = 100 * time.Millisecond
	DefaultMaxBackoff     = 5 * time.Second

	maxPollRecords  = 100
	commitTimeout   = 10 * time.Second
	deliveryTimeout = 10 * time.Second
)

type Config struct {
	// Name is the consumer group, the deduplication namespace and the prefix of its <Name>.retry and <Name>.dlq topics.
	Name           string
	Brokers        []string
	Topics         []string
	Tenants        tenancy.Resolver
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	Logger         *slog.Logger
	ClientOptions  []kgo.Opt
}

func (c *Config) normalize() error {
	if c.Name == "" || len(c.Brokers) == 0 || len(c.Topics) == 0 || c.Tenants == nil {
		return errors.New("consumer: Name, Brokers, Topics and Tenants are required")
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = DefaultMaxAttempts
	}
	if c.InitialBackoff <= 0 {
		c.InitialBackoff = DefaultInitialBackoff
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = DefaultMaxBackoff
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	c.Logger = c.Logger.With("component", c.Name)
	return nil
}

type Consumer struct {
	processor
	client *kgo.Client
}

func New(cfg Config, deduper Deduper, handler Handler) (*Consumer, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	if deduper == nil || handler == nil {
		return nil, errors.New("consumer: deduper and handler are required")
	}
	opts := []kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumerGroup(cfg.Name),
		kgo.ConsumeTopics(append(slices.Clone(cfg.Topics), BuildRetryTopic(cfg.Name))...),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(),
		kgo.AllowAutoTopicCreation(),
		kgo.RecordDeliveryTimeout(deliveryTimeout),
	}
	client, err := kgo.NewClient(append(opts, cfg.ClientOptions...)...)
	if err != nil {
		return nil, fmt.Errorf("consumer: client: %w", err)
	}
	return &Consumer{processor: processor{cfg: cfg, deduper: deduper, handler: handler, producer: client}, client: client}, nil
}

func (c *Consumer) Name() string { return c.cfg.Name }

// Run consumes until ctx is cancelled and then leaves the group; a Consumer runs only once.
func (c *Consumer) Run(ctx context.Context) error {
	defer c.client.CloseAllowingRebalance()
	for {
		fetches := c.client.PollRecords(ctx, maxPollRecords)
		if ctx.Err() != nil || fetches.IsClientClosed() {
			return nil
		}
		fetches.EachError(func(topic string, partition int32, err error) {
			c.cfg.Logger.ErrorContext(ctx, "fetch failed", "topic", topic, "partition", partition, "error", err)
		})
		c.commitProcessed(ctx, c.processFetches(ctx, fetches))
		c.client.AllowRebalance()
	}
}

func (c *Consumer) processFetches(ctx context.Context, fetches kgo.Fetches) []*kgo.Record {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var processed []*kgo.Record
	fetches.EachPartition(func(partition kgo.FetchTopicPartition) {
		wg.Go(func() {
			for _, record := range partition.Records {
				if ctx.Err() != nil || c.processRecord(ctx, record) != nil {
					return
				}
				mu.Lock()
				processed = append(processed, record)
				mu.Unlock()
			}
		})
	})
	wg.Wait()
	return processed
}

func (c *Consumer) commitProcessed(ctx context.Context, records []*kgo.Record) {
	if len(records) == 0 {
		return
	}
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancel()
	if err := c.client.CommitRecords(commitCtx, records...); err != nil {
		c.cfg.Logger.WarnContext(ctx, "offset commit failed", "records", len(records), "error", err)
	}
}
