package relay

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

var errDrainExpired = errors.New("relay: drain timeout expired")

const (
	DefaultBatchSize       = 100
	DefaultPublishTimeout  = 10 * time.Second
	DefaultDrainTimeout    = 15 * time.Second
	DefaultMaxAttempts     = 20
	DefaultRetention       = 7 * 24 * time.Hour
	DefaultCleanupInterval = time.Minute
	DefaultCleanupBatch    = 1000

	// maxConcurrentBatches is half of the default pool of kumi-store. A batch holds a connection while it publishes, so
	// without a limit a slow broker would let the relays of many tenants take the pool from the rest of the process.
	maxConcurrentBatches = 5

	instrumentationName = "github.com/kumi-blocks/libs/kumi-events/go/relay"
)

// batchSlots is shared by every relay of the process. Who waits gets a slot in order of arrival.
var batchSlots = make(chan struct{}, maxConcurrentBatches)

type Batch interface {
	// FetchPending returns the oldest unpublished messages first, including the ones that already failed, but
	// not the quarantined ones that failed maxAttempts times nor the ones of heldAggregates, which wait for the broker.
	FetchPending(ctx context.Context, limit, maxAttempts int, heldAggregates []string) ([]outbox.Message, error)
	MarkPublished(ctx context.Context, messageIDs ...ids.UUID) error
	MarkFailed(ctx context.Context, id ids.UUID, cause error) error
	DeletePublishedBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
	CountBacklog(ctx context.Context, maxAttempts int) (outbox.Backlog, error)
}

type Source interface {
	// ProcessBatch keeps the fetched messages locked while fn runs and persists the marks only if fn returns nil.
	ProcessBatch(ctx context.Context, fn func(context.Context, Batch) error) error
}

type Producer interface {
	ProduceSync(ctx context.Context, records ...*kgo.Record) kgo.ProduceResults
}

type Config struct {
	Source         string
	BatchSize      int
	PublishTimeout time.Duration
	DrainTimeout   time.Duration
	// MaxAttempts is how many publish failures put a message in quarantine, which frees its key. A failure of the broker
	// (IsPassing) is not counted: the message waits.
	MaxAttempts int
	// Retention is how long published messages stay in the outbox before the relay deletes them.
	Retention       time.Duration
	CleanupInterval time.Duration
	Logger          *slog.Logger
	Now             func() time.Time
}

type Relay struct {
	source      Source
	producer    Producer
	cfg         Config
	lastCleanup time.Time
	wait        brokerWait
}

func New(source Source, producer Producer, cfg Config) (*Relay, error) {
	if source == nil || producer == nil {
		return nil, errors.New("relay: source and producer are required")
	}
	if cfg.Source == "" {
		return nil, errors.New("relay: Config.Source is required")
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = DefaultBatchSize
	}
	if cfg.PublishTimeout <= 0 {
		cfg.PublishTimeout = DefaultPublishTimeout
	}
	if cfg.DrainTimeout <= 0 {
		cfg.DrainTimeout = DefaultDrainTimeout
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = DefaultMaxAttempts
	}
	if cfg.Retention <= 0 {
		cfg.Retention = DefaultRetention
	}
	if cfg.CleanupInterval <= 0 {
		cfg.CleanupInterval = DefaultCleanupInterval
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	cfg.Logger = cfg.Logger.With("component", "outbox-relay")
	loadInstruments()
	return &Relay{source: source, producer: producer, cfg: cfg}, nil
}

// RelayPending publishes what is pending. While the broker is unavailable it returns ErrBrokerUnavailable for each try
// and nil, without trying, for the calls in between.
func (r *Relay) RelayPending(ctx context.Context) error {
	now := r.cfg.Now()
	if r.wait.isResting(now) {
		return nil
	}
	r.wait.startPass(now, r.cfg.BatchSize)
	var probeErr error
	for ctx.Err() == nil {
		probing := r.wait.isProbing()
		fetched, err := r.relayBatch(ctx)
		if probing && errors.Is(err, ErrBrokerUnavailable) {
			probeErr = err
			continue
		}
		if err == nil && fetched == r.cfg.BatchSize {
			continue
		}
		return cmp.Or(err, probeErr)
	}
	return probeErr
}

func (r *Relay) relayBatch(ctx context.Context) (int, error) {
	if !takeBatchSlot(ctx) {
		return 0, nil
	}
	defer func() { <-batchSlots }()
	return r.processBatch(ctx)
}

func (r *Relay) processBatch(ctx context.Context) (int, error) {
	batchCtx, release := r.startBatchContext(ctx)
	defer release()
	var result batchResult
	err := r.source.ProcessBatch(batchCtx, func(ctx context.Context, batch Batch) error {
		messages, err := batch.FetchPending(ctx, r.cfg.BatchSize, r.cfg.MaxAttempts, r.wait.held)
		if err != nil {
			return fmt.Errorf("relay: fetch pending: %w", err)
		}
		result = batchResult{ran: true, fetched: messages}
		published, failures := r.publishByKey(ctx, messages)
		if errors.Is(context.Cause(ctx), errDrainExpired) {
			return errDrainExpired
		}

		result.published = len(published)
		if len(published) > 0 {
			if err := batch.MarkPublished(ctx, published...); err != nil {
				return fmt.Errorf("relay: mark published: %w", err)
			}
		}
		for _, f := range failures {
			if IsPassing(f.cause) {
				result.waiting = append(result.waiting, f)
				continue
			}
			if err := r.markFailed(ctx, batch, f); err != nil {
				return err
			}
			result.publishErr = errors.Join(result.publishErr, fmt.Errorf("relay: publish %s: %w", f.message.ID, f.cause))
		}
		return nil
	})
	if err != nil && errors.Is(context.Cause(batchCtx), errDrainExpired) {
		r.cfg.Logger.WarnContext(ctx, "drain timeout expired, batch returned to pending", "messages", len(result.fetched), "drain_timeout", r.cfg.DrainTimeout)
		return len(result.fetched), nil
	}
	if result.ran {
		r.recordWait(result)
		r.maintainOutbox(ctx)
	}
	return len(result.fetched), errors.Join(err, result.publishErr, result.describeWait())
}

// takeBatchSlot waits for a slot, and gives up when ctx ends: a batch that did not start is not drained at the shutdown.
func takeBatchSlot(ctx context.Context) bool {
	started := time.Now()
	select {
	case batchSlots <- struct{}{}:
		recordSlotWait(ctx, time.Since(started))
		return true
	case <-ctx.Done():
		return false
	}
}

type batchResult struct {
	ran        bool
	fetched    []outbox.Message
	published  int
	waiting    []failure
	publishErr error
}

func (b batchResult) describeWait() error {
	if len(b.waiting) == 0 {
		return nil
	}
	first := b.waiting[0]
	return fmt.Errorf("%w, %d aggregates wait: publish %s: %w", ErrBrokerUnavailable, len(b.waiting), first.message.ID, first.cause)
}

func (r *Relay) recordWait(b batchResult) {
	tried := triedBatch{published: b.published}
	for _, m := range b.fetched {
		tried.aggregates = append(tried.aggregates, m.AggregateID)
	}
	for _, f := range b.waiting {
		tried.waiting = append(tried.waiting, f.message.AggregateID)
	}
	now := r.cfg.Now()
	r.wait.recordBatch(now, tried)
	observeWaiting(r, r.wait.isActive(), now)
}

func (r *Relay) markFailed(ctx context.Context, batch Batch, f failure) error {
	attempts := f.message.Attempts + 1
	if err := batch.MarkFailed(ctx, f.message.ID, f.cause); err != nil {
		return fmt.Errorf("relay: mark failed: %w", err)
	}
	recordFailure(ctx)
	if attempts >= r.cfg.MaxAttempts {
		recordQuarantined(ctx)
		r.cfg.Logger.ErrorContext(ctx, "outbox message quarantined", "event_id", f.message.ID.String(), "event_type", f.message.EventType, "topic", f.message.Topic, "attempts", attempts, "error", f.cause)
		return nil
	}
	r.cfg.Logger.WarnContext(ctx, "publish failed", "event_id", f.message.ID.String(), "topic", f.message.Topic, "attempts", attempts, "error", f.cause)
	return nil
}

// maintainOutbox deletes old published messages and refreshes the backlog metrics, at most once per CleanupInterval
// unless the last cleanup filled a whole batch. It has a transaction of its own, after the one that publishes, so it
// neither holds the messages just published nor undoes their marks when it fails. A failure waits for the next interval.
func (r *Relay) maintainOutbox(ctx context.Context) {
	now := r.cfg.Now()
	if ctx.Err() != nil || now.Sub(r.lastCleanup) < r.cfg.CleanupInterval {
		return
	}
	var ran bool
	var deleted int64
	var backlog outbox.Backlog
	err := r.source.ProcessBatch(ctx, func(ctx context.Context, batch Batch) error {
		var err error
		if deleted, err = batch.DeletePublishedBefore(ctx, now.Add(-r.cfg.Retention), DefaultCleanupBatch); err != nil {
			return fmt.Errorf("delete published: %w", err)
		}
		if backlog, err = batch.CountBacklog(ctx, r.cfg.MaxAttempts); err != nil {
			return fmt.Errorf("count backlog: %w", err)
		}
		ran = true
		return nil
	})
	switch {
	case ctx.Err() != nil:
		return
	case err != nil:
		r.lastCleanup = now
		r.cfg.Logger.ErrorContext(ctx, "outbox cleanup failed", "error", err)
		return
	case !ran:
		return
	}
	observeBacklog(r, backlog, now)
	if deleted < DefaultCleanupBatch {
		r.lastCleanup = now
	}
	if deleted > 0 {
		r.cfg.Logger.DebugContext(ctx, "published messages deleted", "deleted", deleted)
	}
}

// startBatchContext keeps the batch alive for DrainTimeout after ctx ends, so a shutdown lets it finish and commit.
func (r *Relay) startBatchContext(ctx context.Context) (context.Context, func()) {
	batchCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(r.cfg.DrainTimeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel(errDrainExpired)
		case <-finished:
		}
	})
	return batchCtx, func() {
		stop()
		close(finished)
		cancel(nil)
	}
}

type failure struct {
	message outbox.Message
	cause   error
}

type pendingPublish struct {
	message outbox.Message
	record  *kgo.Record
	span    trace.Span
}

// publishByKey sends one message per key at a time, so a failure never lets a later message of the same key overtake it.
func (r *Relay) publishByKey(ctx context.Context, messages []outbox.Message) (published []ids.UUID, failures []failure) {
	queues := groupByKey(messages)
	for len(queues) > 0 {
		wave := make([]pendingPublish, 0, len(queues))
		for key, queue := range queues {
			record, span, err := r.buildPublish(ctx, queue[0])
			if err != nil {
				failures = append(failures, failure{message: queue[0], cause: err})
				delete(queues, key)
				continue
			}
			wave = append(wave, pendingPublish{message: queue[0], record: record, span: span})
		}
		for _, p := range r.sendWave(ctx, wave) {
			key := string(p.record.Key)
			if p.cause != nil {
				failures = append(failures, failure{message: p.message, cause: p.cause})
				delete(queues, key)
				continue
			}
			published = append(published, p.message.ID)
			if queues[key] = queues[key][1:]; len(queues[key]) == 0 {
				delete(queues, key)
			}
		}
	}
	return published, failures
}

type publishResult struct {
	pendingPublish
	cause error
}

func (r *Relay) sendWave(ctx context.Context, wave []pendingPublish) []publishResult {
	if len(wave) == 0 {
		return nil
	}
	slices.SortFunc(wave, func(a, b pendingPublish) int { return cmp.Compare(string(a.record.Key), string(b.record.Key)) })
	records := make([]*kgo.Record, len(wave))
	byRecord := make(map[*kgo.Record]pendingPublish, len(wave))
	for i, p := range wave {
		records[i] = p.record
		byRecord[p.record] = p
	}

	publishCtx, cancel := context.WithTimeout(ctx, r.cfg.PublishTimeout)
	defer cancel()
	results := make([]publishResult, 0, len(wave))
	started := time.Now()
	produced := r.producer.ProduceSync(publishCtx, records...)
	recordPublishDuration(ctx, time.Since(started))
	for _, res := range produced {
		p := byRecord[res.Record]
		if res.Err != nil {
			p.span.RecordError(res.Err)
			p.span.SetStatus(codes.Error, "publish failed")
		}
		p.span.End()
		results = append(results, publishResult{pendingPublish: p, cause: res.Err})
	}
	return results
}

// buildPublish refuses a type outside <product>.<aggregate>.<fact>.v<major> of the relay product (ADR 08).
func (r *Relay) buildPublish(ctx context.Context, m outbox.Message) (*kgo.Record, trace.Span, error) {
	if err := cloudevent.ValidateNames(r.cfg.Source, m.EventType); err != nil {
		return nil, nil, err
	}
	record, err := cloudevent.BuildRecord(r.cfg.Source, m)
	if err != nil {
		return nil, nil, err
	}
	parent := cloudevent.ExtractTrace(ctx, record)
	spanCtx, span := otel.Tracer(instrumentationName).Start(parent, "publish "+record.Topic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			attribute.String("messaging.system", "kafka"),
			attribute.String("messaging.destination.name", record.Topic),
			attribute.String("messaging.message.id", m.ID.String()),
			attribute.String("kumi.tenant_id", m.TenantID.String()),
		),
	)
	cloudevent.InjectTrace(spanCtx, record)
	return record, span, nil
}

func groupByKey(messages []outbox.Message) map[string][]outbox.Message {
	queues := map[string][]outbox.Message{}
	for _, m := range messages {
		key := cloudevent.BuildPartitionKey(m.TenantID, m.AggregateID)
		queues[key] = append(queues[key], m)
	}
	for _, queue := range queues {
		slices.SortStableFunc(queue, func(a, b outbox.Message) int { return cmp.Compare(a.AggregateVersion, b.AggregateVersion) })
	}
	return queues
}
