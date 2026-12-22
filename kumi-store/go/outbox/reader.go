package outbox

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

var ErrMessageNotFound = errors.New("outbox: message not found")

const selectPending = `SELECT id, tenant_id, aggregate_type, aggregate_id, aggregate_version, event_type, topic,
    headers, payload, created_at, published_at, attempts, COALESCE(last_error, '')
FROM outbox
WHERE published_at IS NULL
ORDER BY created_at, id
LIMIT $1
FOR UPDATE SKIP LOCKED`

// FetchPending locks the returned rows until tx ends: publish and mark them inside the same tx.
func FetchPending(ctx context.Context, tx pgx.Tx, limit int) ([]Message, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("outbox: fetch pending: limit must be positive, got %d", limit)
	}
	rows, err := tx.Query(ctx, selectPending, limit)
	if err != nil {
		return nil, fmt.Errorf("outbox: fetch pending: %w", err)
	}
	messages, err := pgx.CollectRows(rows, scanMessage)
	if err != nil {
		return nil, fmt.Errorf("outbox: fetch pending: %w", err)
	}
	return messages, nil
}

func scanMessage(row pgx.CollectableRow) (Message, error) {
	var m Message
	err := row.Scan(&m.ID, &m.TenantID, &m.AggregateType, &m.AggregateID, &m.AggregateVersion, &m.EventType,
		&m.Topic, &m.Headers, &m.Payload, &m.CreatedAt, &m.PublishedAt, &m.Attempts, &m.LastError)
	return m, err
}

func MarkPublished(ctx context.Context, tx pgx.Tx, messageIDs ...ids.UUID) error {
	if len(messageIDs) == 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, "UPDATE outbox SET published_at = now() WHERE id = ANY($1)", messageIDs)
	if err != nil {
		return fmt.Errorf("outbox: mark published: %w", err)
	}
	if tag.RowsAffected() != int64(len(messageIDs)) {
		return fmt.Errorf("%w: marked %d of %d as published", ErrMessageNotFound, tag.RowsAffected(), len(messageIDs))
	}
	return nil
}

// MarkFailed cleans the text of cause, since a text Postgres refuses would undo the marks of the whole batch.
func MarkFailed(ctx context.Context, tx pgx.Tx, id ids.UUID, cause error) error {
	var lastError string
	if cause != nil {
		lastError = strings.ReplaceAll(strings.ToValidUTF8(cause.Error(), "\uFFFD"), "\x00", "\uFFFD")
	}
	tag, err := tx.Exec(ctx, "UPDATE outbox SET attempts = attempts + 1, last_error = $2 WHERE id = $1", id, lastError)
	if err != nil {
		return fmt.Errorf("outbox: mark failed: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: %s", ErrMessageNotFound, id)
	}
	return nil
}
