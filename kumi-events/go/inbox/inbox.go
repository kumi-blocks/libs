package inbox

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"

	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
)

// Schema is the DDL a product copies into its migrations, next to the outbox.
//
//go:embed schema.sql
var Schema string

const (
	// MinRetention outlives every way an event comes back: 7 days in its topic, 30 in the dead letter topic and up to
	// 14 in the retry topic after a replay. The rest covers Kafka, which deletes whole segments and so later than that.
	MinRetention       = 60 * 24 * time.Hour
	DefaultDeleteBatch = 1000

	insertProcessed = `INSERT INTO inbox (tenant_id, consumer, event_id)
VALUES (current_setting('kumi.tenant_id')::uuid, $1, $2)
ON CONFLICT DO NOTHING`
	deleteProcessed = `DELETE FROM inbox WHERE ctid IN (
    SELECT ctid FROM inbox WHERE processed_at < $1 ORDER BY processed_at LIMIT $2)`
)

type Transactor interface {
	InTx(ctx context.Context, fn postgres.TxFunc, opts ...postgres.TxOption) error
}

type txKey struct{}

// Inbox records each event in the same transaction as its effect, so an event is either applied and
// recorded or neither. A concurrent delivery of the same event waits on the row of the first one.
type Inbox struct {
	db Transactor
}

var _ consumer.Deduper = (*Inbox)(nil)

func New(db Transactor) *Inbox {
	return &Inbox{db: db}
}

func (i *Inbox) ProcessOnce(ctx context.Context, consumerName string, eventID ids.UUID, effect func(context.Context) error) (bool, error) {
	var duplicate bool
	err := i.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, insertProcessed, consumerName, eventID)
		if err != nil {
			return fmt.Errorf("inbox: record event: %w", err)
		}
		duplicate = tag.RowsAffected() == 0
		if duplicate {
			return nil
		}
		return effect(context.WithValue(ctx, txKey{}, tx))
	})
	return duplicate, err
}

// TxFromContext returns the transaction of ProcessOnce, which the effect must use for its writes.
func TxFromContext(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(txKey{}).(pgx.Tx)
	return tx, ok
}

// DeleteProcessedBefore removes, in batches, the rows of the tenant in ctx processed before the cutoff. The
// cutoff must leave at least MinRetention, so that a late replay still finds the event and skips it.
func (i *Inbox) DeleteProcessedBefore(ctx context.Context, cutoff time.Time, now time.Time) (int64, error) {
	if now.Sub(cutoff) < MinRetention {
		return 0, errors.New("inbox: cutoff keeps less than the minimum retention")
	}
	var total int64
	for {
		var deleted int64
		err := i.db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, deleteProcessed, cutoff, DefaultDeleteBatch)
			deleted = tag.RowsAffected()
			return err
		})
		if err != nil {
			return total, fmt.Errorf("inbox: delete processed: %w", err)
		}
		total += deleted
		if deleted < DefaultDeleteBatch {
			return total, nil
		}
	}
}
