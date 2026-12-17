package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"github.com/twmb/franz-go/pkg/kgo"
)

const (
	defaultTimeout   = 5 * time.Minute
	replyAttempts    = 5
	replyBackoff     = time.Second
	maxPollRecords   = 10
	commitTimeout    = 10 * time.Second
	aggregateRunType = "provisioning"
)

type Config struct {
	Block         string
	Brokers       []string
	Source        string
	RequestTopic  string
	ReplyTopic    string
	Timeout       time.Duration
	Logger        *slog.Logger
	ClientOptions []kgo.Opt
}

func (c *Config) normalize() error {
	if c.Block == "" || c.Source == "" || len(c.Brokers) == 0 {
		return errors.New("provisioning: Block, Source and Brokers are required")
	}
	if c.RequestTopic == "" {
		c.RequestTopic = DefaultRequestTopic
	}
	if c.ReplyTopic == "" {
		c.ReplyTopic = DefaultReplyTopic
	}
	if c.Timeout <= 0 {
		c.Timeout = defaultTimeout
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return nil
}

// Worker consumes Hashira's provisioning requests in the "<block>-provisioner" group and publishes the
// replies straight to Kafka: the tenant's schema, and so its outbox, may not exist yet.
type Worker struct {
	name    string
	cfg     Config
	client  *kgo.Client
	handler *Handler
}

func NewWorker(cfg Config, provisioner Provisioner) (*Worker, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	if provisioner == nil {
		return nil, errors.New("provisioning: a provisioner is required")
	}
	name := cfg.Block + "-provisioner"
	opts := []kgo.Opt{
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumerGroup(name),
		kgo.ConsumeTopics(cfg.RequestTopic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(),
		kgo.RequiredAcks(kgo.AllISRAcks()),
	}
	client, err := kgo.NewClient(append(opts, cfg.ClientOptions...)...)
	if err != nil {
		return nil, fmt.Errorf("provisioning: client: %w", err)
	}
	logger := cfg.Logger.With("component", name)
	cfg.Logger = logger
	return &Worker{name: name, cfg: cfg, client: client, handler: newHandler(cfg.Block, provisioner, cfg.Timeout, logger)}, nil
}

func (w *Worker) Name() string { return w.name }

func (w *Worker) Run(ctx context.Context) error {
	defer w.client.CloseAllowingRebalance()
	for {
		fetches := w.client.PollRecords(ctx, maxPollRecords)
		if ctx.Err() != nil || fetches.IsClientClosed() {
			return nil
		}
		fetches.EachError(func(topic string, partition int32, err error) {
			w.cfg.Logger.WarnContext(ctx, "fetch failed", "topic", topic, "partition", partition, "error", err)
		})
		var handled []*kgo.Record
		fetches.EachRecord(func(record *kgo.Record) {
			if ctx.Err() == nil && w.handleRecord(ctx, record) {
				handled = append(handled, record)
			}
		})
		w.commit(ctx, handled)
		w.client.AllowRebalance()
	}
}

func (w *Worker) handleRecord(ctx context.Context, record *kgo.Record) bool {
	event, err := cloudevent.ParseRecord(record)
	if err != nil {
		w.cfg.Logger.WarnContext(ctx, "invalid provisioning record skipped", "topic", record.Topic, "offset", record.Offset, "error", err)
		return true
	}
	reply := w.handler.Handle(ctx, event)
	if reply == nil {
		return true
	}
	out, err := BuildReplyRecord(w.cfg.Source, w.cfg.ReplyTopic, *reply)
	if err != nil {
		w.cfg.Logger.ErrorContext(ctx, "build provisioning reply failed", "tenant_id", ids.UUID(reply.TenantId).String(), "error", err)
		return true
	}
	return w.publish(ctx, out)
}

func (w *Worker) publish(ctx context.Context, record *kgo.Record) bool {
	for attempt := 1; attempt <= replyAttempts; attempt++ {
		err := w.client.ProduceSync(ctx, record).FirstErr()
		if err == nil {
			return true
		}
		w.cfg.Logger.WarnContext(ctx, "provisioning reply not published", "attempt", attempt, "error", err)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(replyBackoff * time.Duration(attempt)):
		}
	}
	return false
}

func (w *Worker) commit(ctx context.Context, records []*kgo.Record) {
	if len(records) == 0 {
		return
	}
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), commitTimeout)
	defer cancel()
	if err := w.client.CommitRecords(commitCtx, records...); err != nil {
		w.cfg.Logger.WarnContext(ctx, "offset commit failed", "records", len(records), "error", err)
	}
}

// BuildReplyRecord is the reply as Hashira expects it: key and tenantid are the managed tenant.
func BuildReplyRecord(source, topic string, reply tenantsrest.ProvisioningReply) (*kgo.Record, error) {
	payload, err := json.Marshal(reply)
	if err != nil {
		return nil, err
	}
	eventType := CompletedType
	if reply.Status != "completed" {
		eventType = FailedType
	}
	tenantID := ids.UUID(reply.TenantId)
	record, err := cloudevent.BuildRecord(source, outbox.Message{
		ID:            ids.NewV7(),
		TenantID:      tenantID,
		AggregateType: aggregateRunType,
		AggregateID:   tenantID.String(),
		EventType:     eventType,
		Topic:         topic,
		Payload:       payload,
		CreatedAt:     time.Now(),
	})
	if err != nil {
		return nil, err
	}
	record.Key = []byte(tenantID.String())
	return record, nil
}
