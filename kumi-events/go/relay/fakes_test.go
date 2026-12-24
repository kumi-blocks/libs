package relay_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

type memorySource struct {
	messages  []outbox.Message
	fetchErr  error
	markErr   error
	deleteErr error
	batches   int
}

type memoryBatch struct {
	source   *memorySource
	messages []outbox.Message
}

func (s *memorySource) ProcessBatch(ctx context.Context, fn func(context.Context, relay.Batch) error) error {
	s.batches++
	batch := &memoryBatch{source: s, messages: slices.Clone(s.messages)}
	if err := fn(ctx, batch); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	s.messages = batch.messages
	return nil
}

func (b *memoryBatch) FetchPending(_ context.Context, limit, maxAttempts int, heldAggregates []string) ([]outbox.Message, error) {
	var pending []outbox.Message
	for _, m := range b.messages {
		if m.PublishedAt == nil && m.Attempts < maxAttempts && len(pending) < limit && !slices.Contains(heldAggregates, m.AggregateID) {
			pending = append(pending, m)
		}
	}
	return pending, b.source.fetchErr
}

func (b *memoryBatch) MarkPublished(_ context.Context, messageIDs ...ids.UUID) error {
	if b.source.markErr != nil {
		return b.source.markErr
	}
	now := time.Now()
	for i := range b.messages {
		if slices.Contains(messageIDs, b.messages[i].ID) {
			b.messages[i].PublishedAt = &now
		}
	}
	return nil
}

func (b *memoryBatch) MarkFailed(_ context.Context, id ids.UUID, cause error) error {
	for i := range b.messages {
		if b.messages[i].ID == id {
			b.messages[i].Attempts++
			b.messages[i].LastError = cause.Error()
		}
	}
	return nil
}

func (b *memoryBatch) DeletePublishedBefore(_ context.Context, cutoff time.Time, limit int) (int64, error) {
	if b.source.deleteErr != nil {
		return 0, b.source.deleteErr
	}
	var deleted int64
	b.messages = slices.DeleteFunc(b.messages, func(m outbox.Message) bool {
		if m.PublishedAt != nil && m.PublishedAt.Before(cutoff) && deleted < int64(limit) {
			deleted++
			return true
		}
		return false
	})
	return deleted, nil
}

func (b *memoryBatch) CountBacklog(_ context.Context, maxAttempts int) (outbox.Backlog, error) {
	var backlog outbox.Backlog
	for _, m := range b.messages {
		switch {
		case m.PublishedAt != nil:
		case m.Attempts >= maxAttempts:
			backlog.Quarantined++
		default:
			backlog.Pending++
			if backlog.OldestPending == nil || m.CreatedAt.Before(*backlog.OldestPending) {
				backlog.OldestPending = &m.CreatedAt
			}
		}
	}
	return backlog, nil
}

type fakeProducer struct {
	mu        sync.Mutex
	records   []*kgo.Record
	rejected  map[string]bool
	onProduce func(context.Context) error
	refuse    func(*kgo.Record) error
	calls     int
}

var errBrokerRejected = errors.New("broker rejected")

func (p *fakeProducer) ProduceSync(ctx context.Context, records ...*kgo.Record) kgo.ProduceResults {
	var hookErr error
	if p.onProduce != nil {
		hookErr = p.onProduce(ctx)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	results := make(kgo.ProduceResults, 0, len(records))
	for _, r := range records {
		var err error
		if hookErr != nil {
			err = hookErr
		} else if p.rejected[string(r.Value)] {
			err = errBrokerRejected
		} else if p.refuse != nil {
			err = p.refuse(r)
		}
		if err == nil {
			p.records = append(p.records, r)
		}
		results = append(results, kgo.ProduceResult{Record: r, Err: err})
	}
	return results
}

func (p *fakeProducer) listValues() []string {
	values := make([]string, 0, len(p.records))
	for _, r := range p.records {
		values = append(values, string(r.Value))
	}
	return values
}

var tenantID = ids.NewV7()

func buildMessage(aggregateID string, version int64) outbox.Message {
	return outbox.Message{
		ID:               ids.NewV7(),
		TenantID:         tenantID,
		AggregateType:    "account",
		AggregateID:      aggregateID,
		AggregateVersion: version,
		EventType:        "kura.account.changed.v1",
		Topic:            "kura.accounts",
		Payload:          []byte(aggregateID + "@" + strconv.FormatInt(version, 10)),
		CreatedAt:        time.Now(),
	}
}
