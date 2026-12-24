//go:build integration

package integration

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
)

func failMessage(t *testing.T, tenant tenantFixture, id ids.UUID, times int) {
	t.Helper()
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		for range times {
			if err := outbox.MarkFailed(ctx, tx, id, errors.New("broker down")); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func readBacklog(t *testing.T, tenant tenantFixture, maxAttempts int) outbox.Backlog {
	t.Helper()
	var backlog outbox.Backlog
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		backlog, err = outbox.CountBacklog(ctx, tx, maxAttempts)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return backlog
}

func TestQuarantinedMessagesAreSkippedUntilRequeued(t *testing.T) {
	tenant := newTenant()
	written := writeMessages(t, tenant, 3)
	failMessage(t, tenant, written[0], 3)

	var fetched []outbox.Message
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		fetched, err = outbox.FetchRetryable(ctx, tx, 100, 3)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range fetched {
		if m.ID == written[0] {
			t.Fatal("quarantined message was fetched")
		}
	}
	backlog := readBacklog(t, tenant, 3)
	if backlog.Quarantined != 1 || backlog.Pending < 2 || backlog.OldestPending == nil {
		t.Fatalf("backlog = %+v", backlog)
	}

	err = db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		n, requeueErr := outbox.Requeue(ctx, tx, written[0])
		if requeueErr == nil && n != 1 {
			t.Errorf("requeued = %d", n)
		}
		return requeueErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if backlog := readBacklog(t, tenant, 3); backlog.Quarantined != 0 {
		t.Fatalf("backlog after requeue = %+v", backlog)
	}

	failMessage(t, tenant, written[1], 3)
	err = db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		n, requeueErr := outbox.RequeueQuarantined(ctx, tx, 3)
		if requeueErr == nil && n != 1 {
			t.Errorf("requeued = %d", n)
		}
		return requeueErr
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMessagesOfHeldAggregatesAreSkipped(t *testing.T) {
	tenant := newTenant()
	write := func(aggregateID string) ids.UUID {
		t.Helper()
		id := ids.NewV7()
		err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
			return outbox.Write(ctx, tx, outbox.Message{ID: id, AggregateType: "account", AggregateID: aggregateID, EventType: "account.created", Topic: "accounts", Payload: []byte("{}")})
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	write("held-1")
	write("held-2")
	free := write("free")

	var fetched, all []outbox.Message
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if fetched, err = outbox.FetchRetryable(ctx, tx, 1, 3, "held-1", "held-2"); err != nil {
			return err
		}
		all, err = outbox.FetchRetryable(ctx, tx, 100, 3)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fetched) != 1 || fetched[0].ID != free || len(all) != 3 {
		t.Fatalf("fetched %+v, %d without holding", fetched, len(all))
	}
}

func TestMarkFailedKeepsACauseThatPostgresWouldRefuse(t *testing.T) {
	tenant := newTenant()
	id := writeMessages(t, tenant, 1)[0]
	var lastError string
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := outbox.MarkFailed(ctx, tx, id, errors.New("caf\xc3 \x00 end")); err != nil {
			return err
		}
		return tx.QueryRow(ctx, "SELECT last_error FROM outbox WHERE id = $1", id).Scan(&lastError)
	})
	if err != nil || lastError != "caf\uFFFD \uFFFD end" {
		t.Fatalf("last_error = %q, err = %v", lastError, err)
	}
}

func TestDeletePublishedBeforeKeepsRecentAndPendingMessages(t *testing.T) {
	tenant := newTenant()
	written := writeMessages(t, tenant, 4)
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := outbox.MarkPublished(ctx, tx, written[:3]...); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE outbox SET published_at = now() - interval '8 days' WHERE id = ANY($1)", written[:2])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	var deleted int64
	err = db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		for {
			n, deleteErr := outbox.DeletePublishedBefore(ctx, tx, time.Now().Add(-7*24*time.Hour), 1)
			if deleteErr != nil || n == 0 {
				return deleteErr
			}
			deleted += n
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d", deleted)
	}
	var left int
	err = db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE id = ANY($1)", written).Scan(&left)
	})
	if err != nil || left != 2 {
		t.Fatalf("left = %d, err = %v", left, err)
	}
}

func TestDeletePublishedBeforeReadsTheIndexOfPublishedMessages(t *testing.T) {
	tenant := newTenant()
	var plan []string
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		// The table of the test is too small for the planner to prefer any index.
		if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
			return err
		}
		traced := &explainTx{Tx: tx, plan: &plan}
		_, err := outbox.DeletePublishedBefore(ctx, traced, time.Now(), 10)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plan, "\n"); !strings.Contains(got, "outbox_published_idx") || !strings.Contains(got, "Index Cond: ((tenant_id =") {
		t.Fatalf("plan does not read outbox_published_idx by tenant:\n%s", got)
	}
}

// explainTx keeps the plan of the statement it is given instead of running it.
type explainTx struct {
	pgx.Tx
	plan *[]string
}

func (e *explainTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	rows, err := e.Query(ctx, "EXPLAIN "+sql, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	*e.plan, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return pgconn.CommandTag{}, err
}
