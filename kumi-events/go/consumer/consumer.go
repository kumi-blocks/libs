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
	Name    string
	Brokers []string
	Topics  []string
	Tenants tenancy.Resolver
	// Admit decides by the headers alone, before the span, the parse and the retries, whether the group handles the
	// record. A refused one only moves the offset and counts in kumi.events.refused under Extension. Decide by the event
	// type (cloudevent.ReadEnvelope), never by record.Topic, which is the retry topic in a replay. Nil admits all.
	Admit func(record *kgo.Record) bool
	// Extension is required with Admit.
	Extension string
	// WaitReady blocks Run before it joins the group, such as registry.Feed.WaitLoaded: Admit answers nothing useful
	// before the tenant registry has its first load.
	WaitReady      func(ctx context.Context) error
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
	if (c.Admit == nil) != (c.Extension == "") {
		return errors.New("consumer: Admit and Extension go together")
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
	client     *kgo.Client
	clientOpts []kgo.Opt
}

func New(cfg Config, deduper Deduper, handler Handler) (*Consumer, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	if deduper == nil || handler == nil {
		return nil, errors.New("consumer: deduper and handler are required")
	}
	opts := append([]kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumerGroup(cfg.Name),
		kgo.ConsumeTopics(append(slices.Clone(cfg.Topics), BuildRetryTopic(cfg.Name))...),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(),
		kgo.AllowAutoTopicCreation(),
		kgo.RecordDeliveryTimeout(deliveryTimeout),
	}, cfg.ClientOptions...)
	if err := kgo.ValidateOpts(opts...); err != nil {
		return nil, fmt.Errorf("consumer: client: %w", err)
	}
	return &Consumer{processor: processor{cfg: cfg, deduper: deduper, handler: handler}, clientOpts: opts}, nil
}

func (c *Consumer) Name() string { return c.cfg.Name }

// Run consumes until ctx is cancelled and then leaves the group; a Consumer runs only once. It creates the client only
// after WaitReady, because a client joins the group at once and would hold partitions it does not read yet.
func (c *Consumer) Run(ctx context.Context) error {
	if err := c.waitReady(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("consumer: wait until ready: %w", err)
	}
	client, err := kgo.NewClient(c.clientOpts...)
	if err != nil {
		return fmt.Errorf("consumer: client: %w", err)
	}
	c.client = client
	c.deadLetters = c.newDeadLetterWriter(client)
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

func (c *Consumer) waitReady(ctx context.Context) error {
	if c.cfg.WaitReady == nil {
		return nil
	}
	return c.cfg.WaitReady(ctx)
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
