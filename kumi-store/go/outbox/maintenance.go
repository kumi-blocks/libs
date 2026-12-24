package outbox

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	selectRetryable = `SELECT id, tenant_id, aggregate_type, aggregate_id, aggregate_version, event_type, topic,
    headers, payload, created_at, published_at, attempts, COALESCE(last_error, '')
FROM outbox
WHERE published_at IS NULL AND attempts < $2 AND NOT (aggregate_id = ANY($3))
ORDER BY created_at, id
LIMIT $1
FOR UPDATE SKIP LOCKED`
	updateRequeue = `UPDATE outbox SET attempts = 0, last_error = NULL
WHERE published_at IS NULL AND id = ANY($1)`
	updateRequeueQuarantined = `UPDATE outbox SET attempts = 0, last_error = NULL
WHERE published_at IS NULL AND attempts >= $1`
	deletePublished = `DELETE FROM outbox WHERE id IN (
    SELECT id FROM outbox WHERE published_at < $1 ORDER BY published_at LIMIT $2 FOR UPDATE SKIP LOCKED)`
	selectBacklog = `SELECT
    count(*) FILTER (WHERE attempts < $1),
    count(*) FILTER (WHERE attempts >= $1),
    min(created_at) FILTER (WHERE attempts < $1)
FROM outbox
WHERE published_at IS NULL`
)

// Backlog describes the unpublished messages: the ones still retried and the quarantined ones that reached the
// attempt limit and wait for an operator.
type Backlog struct {
	Pending       int64
	Quarantined   int64
	OldestPending *time.Time
}

// FetchRetryable is FetchPending without the quarantined messages, the ones that failed maxAttempts times.
// Skipping them frees their key, so the later messages of the same aggregate are published. It also skips every message
// of heldAggregates, which the caller keeps waiting.
func FetchRetryable(ctx context.Context, tx pgx.Tx, limit, maxAttempts int, heldAggregates ...string) ([]Message, error) {
	if limit <= 0 || maxAttempts <= 0 {
		return nil, fmt.Errorf("outbox: fetch retryable: limit and maxAttempts must be positive, got %d and %d", limit, maxAttempts)
	}
	rows, err := tx.Query(ctx, selectRetryable, limit, maxAttempts, append([]string{}, heldAggregates...))
	if err != nil {
		return nil, fmt.Errorf("outbox: fetch retryable: %w", err)
	}
	messages, err := pgx.CollectRows(rows, scanMessage)
	if err != nil {
		return nil, fmt.Errorf("outbox: fetch retryable: %w", err)
	}
	return messages, nil
}

// Requeue resets the attempts of unpublished messages, taking them out of quarantine.
func Requeue(ctx context.Context, tx pgx.Tx, messageIDs ...ids.UUID) (int64, error) {
	if len(messageIDs) == 0 {
		return 0, nil
	}
	tag, err := tx.Exec(ctx, updateRequeue, messageIDs)
	if err != nil {
		return 0, fmt.Errorf("outbox: requeue: %w", err)
	}
	return tag.RowsAffected(), nil
}

func RequeueQuarantined(ctx context.Context, tx pgx.Tx, maxAttempts int) (int64, error) {
	tag, err := tx.Exec(ctx, updateRequeueQuarantined, maxAttempts)
	if err != nil {
		return 0, fmt.Errorf("outbox: requeue quarantined: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeletePublishedBefore deletes at most limit messages published before cutoff, the oldest first; the outbox is not a
// history. The order keeps the plan on outbox_published_idx even when most of the table is past the cutoff.
func DeletePublishedBefore(ctx context.Context, tx pgx.Tx, cutoff time.Time, limit int) (int64, error) {
	if limit <= 0 {
		return 0, fmt.Errorf("outbox: delete published: limit must be positive, got %d", limit)
	}
	tag, err := tx.Exec(ctx, deletePublished, cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("outbox: delete published: %w", err)
	}
	return tag.RowsAffected(), nil
}

func CountBacklog(ctx context.Context, tx pgx.Tx, maxAttempts int) (Backlog, error) {
	var b Backlog
	if err := tx.QueryRow(ctx, selectBacklog, maxAttempts).Scan(&b.Pending, &b.Quarantined, &b.OldestPending); err != nil {
		return Backlog{}, fmt.Errorf("outbox: count backlog: %w", err)
	}
	return b, nil
}
