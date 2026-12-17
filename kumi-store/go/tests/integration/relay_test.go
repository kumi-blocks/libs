//go:build integration

package integration

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
)

func writeMessages(t *testing.T, tenant tenantFixture, n int) []ids.UUID {
	t.Helper()
	messages := make([]outbox.Message, n)
	written := make([]ids.UUID, n)
	for i := range messages {
		messages[i] = newMessage(ids.NewV7())
		written[i] = messages[i].ID
	}
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		return outbox.Write(ctx, tx, messages...)
	})
	if err != nil {
		t.Fatalf("write messages: %v", err)
	}
	return written
}

type publishLog struct {
	mu    sync.Mutex
	times map[ids.UUID]int
}

func newPublishLog() *publishLog {
	return &publishLog{times: map[ids.UUID]int{}}
}

func (l *publishLog) record(messages []outbox.Message) []ids.UUID {
	l.mu.Lock()
	defer l.mu.Unlock()
	recorded := make([]ids.UUID, len(messages))
	for i, m := range messages {
		recorded[i] = m.ID
		l.times[m.ID]++
	}
	return recorded
}

func drainOutbox(tenant tenantFixture, published *publishLog) error {
	for {
		fetched := 0
		err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
			batch, err := outbox.FetchPending(ctx, tx, 7)
			if err != nil {
				return err
			}
			fetched = len(batch)
			return outbox.MarkPublished(ctx, tx, published.record(batch)...)
		})
		if err != nil || fetched == 0 {
			return err
		}
	}
}

func TestSecondRelaySkipsMessagesLockedByTheFirst(t *testing.T) {
	tenant := newTenant(sharedSchema)
	written := writeMessages(t, tenant, 20)

	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		first, err := outbox.FetchPending(ctx, tx, 5)
		if err != nil {
			return err
		}
		deadline, cancel := context.WithTimeout(tenant.ctx, 5*time.Second)
		defer cancel()
		var second []outbox.Message
		err = db.InTx(deadline, func(ctx context.Context, other pgx.Tx) error {
			var fetchErr error
			second, fetchErr = outbox.FetchPending(ctx, other, 20)
			return fetchErr
		})
		if err != nil {
			return err
		}
		if len(first) != 5 || len(second) != 15 {
			t.Fatalf("got %d and %d messages, want 5 and 15", len(first), len(second))
		}
		seen := map[ids.UUID]bool{}
		for _, m := range append(first, second...) {
			if seen[m.ID] {
				t.Fatalf("message %s taken by both relays", m.ID)
			}
			seen[m.ID] = true
		}
		for _, id := range written {
			if !seen[id] {
				t.Fatalf("message %s taken by no relay", id)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentRelaysPublishEachMessageOnce(t *testing.T) {
	tenant := newTenant(sharedSchema)
	const total = 200
	writeMessages(t, tenant, total)

	published := newPublishLog()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := drainOutbox(tenant, published); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	if len(published.times) != total {
		t.Fatalf("published %d messages, want %d", len(published.times), total)
	}
	for id, times := range published.times {
		if times != 1 {
			t.Fatalf("message %s published %d times", id, times)
		}
	}
	if pending := fetchPending(t, tenant, total); len(pending) != 0 {
		t.Fatalf("still pending: %d", len(pending))
	}
}

func TestMarkFailedKeepsTheMessagePendingWithTheError(t *testing.T) {
	tenant := newTenant(sharedSchema)
	written := writeMessages(t, tenant, 1)

	for _, cause := range []error{errors.New("broker down"), errors.New("broker timeout")} {
		err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
			return outbox.MarkFailed(ctx, tx, written[0], cause)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	pending := fetchPending(t, tenant, 10)
	if len(pending) != 1 || pending[0].Attempts != 2 || pending[0].LastError != "broker timeout" {
		t.Fatalf("unexpected pending: %+v", pending)
	}
}

func TestReaderRejectsBadArguments(t *testing.T) {
	tenant := newTenant(sharedSchema)
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := outbox.FetchPending(ctx, tx, 0); err == nil {
			t.Error("limit 0: expected error")
		}
		return outbox.MarkPublished(ctx, tx)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWriteKeepsAnExplicitCreationTimeAndFillsTheID(t *testing.T) {
	tenant := newTenant(sharedSchema)
	createdAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	message := newMessage(ids.NewV7())
	message.ID, message.Headers, message.CreatedAt = ids.Nil, nil, createdAt

	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		return outbox.Write(ctx, tx, message)
	})
	if err != nil {
		t.Fatal(err)
	}
	pending := fetchPending(t, tenant, 10)
	if len(pending) != 1 || pending[0].ID.IsNil() || !pending[0].CreatedAt.Equal(createdAt) || len(pending[0].Headers) != 0 {
		t.Fatalf("unexpected message: %+v", pending)
	}
}
