package outbox

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

var ErrInvalidMessage = errors.New("outbox: invalid message")

const insertMessage = `INSERT INTO outbox
    (id, tenant_id, aggregate_type, aggregate_id, aggregate_version, event_type, topic, headers, payload, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, COALESCE($10, now()))`

// Write must receive the same tx as the domain change, otherwise the event is not atomic with it.
func Write(ctx context.Context, tx pgx.Tx, messages ...Message) error {
	tenant, err := tenancy.Require(ctx)
	if err != nil {
		return err
	}
	batch := &pgx.Batch{}
	for _, m := range messages {
		if err := validateMessage(m, tenant.ID); err != nil {
			return err
		}
		if m.ID.IsNil() {
			m.ID = ids.NewV7()
		}
		headers := m.Headers
		if headers == nil {
			headers = map[string]string{}
		}
		var createdAt any
		if !m.CreatedAt.IsZero() {
			createdAt = m.CreatedAt
		}
		batch.Queue(insertMessage, m.ID, tenant.ID, m.AggregateType, m.AggregateID, m.AggregateVersion,
			m.EventType, m.Topic, headers, m.Payload, createdAt)
	}
	if batch.Len() == 0 {
		return nil
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("outbox: write: %w", err)
	}
	return nil
}

func validateMessage(m Message, tenantID ids.UUID) error {
	switch {
	case !m.TenantID.IsNil() && m.TenantID != tenantID:
		return fmt.Errorf("%w: tenant_id differs from the tenant in context", ErrInvalidMessage)
	case m.AggregateType == "", m.AggregateID == "", m.EventType == "", m.Topic == "":
		return fmt.Errorf("%w: aggregate_type, aggregate_id, event_type and topic are required", ErrInvalidMessage)
	}
	return nil
}
