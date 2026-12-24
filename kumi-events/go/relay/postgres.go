package relay

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// tryLockOutbox is per tenant: every tenant shares the schema (ADR 21), and one that publishes must not stop the others.
const tryLockOutbox = "SELECT pg_try_advisory_xact_lock(hashtextextended('kumi.outbox.' || current_schema() || '.' || current_setting('kumi.tenant_id'), 0))"

type Transactor interface {
	InTx(ctx context.Context, fn postgres.TxFunc, opts ...postgres.TxOption) error
}

// PostgresSource reads the kumi-store outbox of one tenant, inside that tenant's schema and RLS scope.
type PostgresSource struct {
	db     Transactor
	tenant tenancy.Tenant
}

var _ Source = (*PostgresSource)(nil)

func NewPostgresSource(db Transactor, tenant tenancy.Tenant) *PostgresSource {
	return &PostgresSource{db: db, tenant: tenant}
}

// ProcessBatch lets a single replica relay the outbox of a tenant at a time, which keeps the per-key order;
// the others return without fetching anything.
func (s *PostgresSource) ProcessBatch(ctx context.Context, fn func(context.Context, Batch) error) error {
	return s.db.InTx(tenancy.WithTenant(ctx, s.tenant), func(ctx context.Context, tx pgx.Tx) error {
		var locked bool
		if err := tx.QueryRow(ctx, tryLockOutbox).Scan(&locked); err != nil {
			return fmt.Errorf("relay: lock outbox: %w", err)
		}
		if !locked {
			return nil
		}
		return fn(ctx, postgresBatch{tx: tx})
	})
}

type postgresBatch struct {
	tx pgx.Tx
}

func (b postgresBatch) FetchPending(ctx context.Context, limit, maxAttempts int, heldAggregates []string) ([]outbox.Message, error) {
	return outbox.FetchRetryable(ctx, b.tx, limit, maxAttempts, heldAggregates...)
}

func (b postgresBatch) DeletePublishedBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	return outbox.DeletePublishedBefore(ctx, b.tx, cutoff, limit)
}

func (b postgresBatch) CountBacklog(ctx context.Context, maxAttempts int) (outbox.Backlog, error) {
	return outbox.CountBacklog(ctx, b.tx, maxAttempts)
}

func (b postgresBatch) MarkPublished(ctx context.Context, messageIDs ...ids.UUID) error {
	return outbox.MarkPublished(ctx, b.tx, messageIDs...)
}

func (b postgresBatch) MarkFailed(ctx context.Context, id ids.UUID, cause error) error {
	return outbox.MarkFailed(ctx, b.tx, id, cause)
}

// Requeue takes messages of the tenant out of quarantine; with no ids it takes out every quarantined message.
func Requeue(ctx context.Context, db Transactor, tenant tenancy.Tenant, maxAttempts int, messageIDs ...ids.UUID) (int64, error) {
	var requeued int64
	err := db.InTx(tenancy.WithTenant(ctx, tenant), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if len(messageIDs) == 0 {
			requeued, err = outbox.RequeueQuarantined(ctx, tx, maxAttempts)
			return err
		}
		requeued, err = outbox.Requeue(ctx, tx, messageIDs...)
		return err
	})
	return requeued, err
}
