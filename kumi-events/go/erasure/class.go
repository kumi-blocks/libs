package erasure

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// statementTimeout ends a batch that a lock or a missing index would keep open: a long transaction holds back the
// VACUUM of a table every tenant shares.
const statementTimeout = 30 * time.Second

// Transactor is postgres.DB: a transaction in the tenant of the context, under its row level security.
type Transactor interface {
	InTx(ctx context.Context, fn postgres.TxFunc, opts ...postgres.TxOption) error
}

// Class is one kind of data of a tenant. Every function gets the erased tenant in the context.
type Class struct {
	Name string
	// Tables are the tables the class answers for, as CheckTables reads them.
	Tables []string
	// Retained is why the class stays, such as legal_hold. A retained class has no Erase.
	Retained string
	Count    func(ctx context.Context) (int64, error)
	// Erase deletes at most limit items in one short step and returns how many. It is called until it returns zero.
	Erase func(ctx context.Context, limit int) (int64, error)
	// Block returns what must happen before the step can finish, or an empty string. Nil never blocks.
	Block func(ctx context.Context, mode tenancy.ErasureMode) (string, error)
}

func (c Class) validate() error {
	switch {
	case !namePattern.MatchString(c.Name):
		return fmt.Errorf("erasure: class name %q does not match %s", c.Name, namePattern)
	case c.Count == nil:
		return fmt.Errorf("erasure: class %s has no Count", c.Name)
	case (c.Retained == "") == (c.Erase == nil):
		return fmt.Errorf("erasure: class %s needs either Erase or the reason it is Retained", c.Name)
	}
	return nil
}

// EraseTables is a class whose rows all go. The tables are in the order of the deletes: children before parents.
// It is for a table with an index that starts with tenant_id, or for a small one: without the index, every batch and
// every count read the rows of all tenants. Any other table is reached from its parent, with RunBatch.
func EraseTables(db Transactor, name string, tables ...string) Class {
	return Class{
		Name: name, Tables: tables,
		Count: func(ctx context.Context) (int64, error) { return countRows(ctx, db, tables) },
		Erase: func(ctx context.Context, limit int) (int64, error) { return deleteRows(ctx, db, tables, "", limit) },
	}
}

// RetainTables is a class that stays, with the reason the report gives.
func RetainTables(db Transactor, name, reason string, tables ...string) Class {
	return Class{
		Name: name, Tables: tables, Retained: reason,
		Count: func(ctx context.Context) (int64, error) { return countRows(ctx, db, tables) },
	}
}

// EraseOutbox deletes the outbox of the tenant once all of it is published. A message the relay gave up on blocks too,
// until an operator puts it back in the queue: deleting it would lose the fact.
func EraseOutbox(db Transactor) Class {
	tables := []string{"outbox"}
	return Class{
		Name: "outbox", Tables: tables,
		Count: func(ctx context.Context) (int64, error) { return countRows(ctx, db, tables) },
		Erase: func(ctx context.Context, limit int) (int64, error) {
			return deleteRows(ctx, db, tables, " AND published_at IS NOT NULL", limit)
		},
		Block: func(ctx context.Context, mode tenancy.ErasureMode) (string, error) {
			if mode != tenancy.ErasureDrain && mode != tenancy.ErasureErase {
				return "", nil
			}
			var backlog outbox.Backlog
			err := db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) (countErr error) {
				backlog, countErr = outbox.CountBacklog(ctx, tx, 1)
				return countErr
			})
			if err != nil {
				return "", err
			}
			if backlog.Pending+backlog.Quarantined > 0 {
				return "unpublished_events", nil
			}
			return "", nil
		},
	}
}

func countRows(ctx context.Context, db Transactor, tables []string) (total int64, err error) {
	tenant, err := tenancy.Require(ctx)
	if err != nil {
		return 0, err
	}
	err = db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		total = 0
		for _, table := range tables {
			var rows int64
			if scanErr := tx.QueryRow(ctx, "SELECT count(*) FROM "+quoteTable(table)+" WHERE tenant_id = $1", tenant.ID).Scan(&rows); scanErr != nil {
				return fmt.Errorf("erasure: count %s: %w", table, scanErr)
			}
			total += rows
		}
		return nil
	}, postgres.WithReadOnly())
	return total, err
}

func deleteRows(ctx context.Context, db Transactor, tables []string, condition string, limit int) (int64, error) {
	return RunBatch(ctx, db, func(ctx context.Context, tx pgx.Tx, tenant tenancy.Tenant) (int64, error) {
		return deleteBatch(ctx, tx, tenant, tables, condition, limit)
	})
}

// RunBatch is one step of an Erase written by hand: a short transaction in the erased tenant, which never reads a whole
// table while an index can answer. The statements of fn still name the tenant: the row level security and the statement
// both have to be wrong for a delete to reach another customer.
func RunBatch(ctx context.Context, db Transactor, fn func(ctx context.Context, tx pgx.Tx, tenant tenancy.Tenant) (int64, error)) (deleted int64, err error) {
	tenant, err := tenancy.Require(ctx)
	if err != nil {
		return 0, err
	}
	err = db.InTx(ctx, func(ctx context.Context, tx pgx.Tx) (batchErr error) {
		if _, batchErr = tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true), set_config('enable_seqscan', 'off', true)",
			fmt.Sprint(statementTimeout.Milliseconds())); batchErr != nil {
			return fmt.Errorf("erasure: set up the batch: %w", batchErr)
		}
		deleted, batchErr = fn(ctx, tx, tenant)
		return batchErr
	})
	return deleted, err
}

// deleteBatch deletes from the first table that still has rows.
func deleteBatch(ctx context.Context, tx pgx.Tx, tenant tenancy.Tenant, tables []string, condition string, limit int) (int64, error) {
	for _, table := range tables {
		name := quoteTable(table)
		tag, err := tx.Exec(ctx, "DELETE FROM "+name+" WHERE tenant_id = $1 AND ctid = ANY(ARRAY(SELECT ctid FROM "+name+
			" WHERE tenant_id = $1"+condition+" LIMIT $2))"+condition, tenant.ID, limit)
		if err != nil {
			return 0, fmt.Errorf("erasure: delete from %s: %w", table, err)
		}
		if tag.RowsAffected() > 0 {
			return tag.RowsAffected(), nil
		}
	}
	return 0, nil
}

func quoteTable(name string) string {
	return pgx.Identifier(strings.Split(name, ".")).Sanitize()
}
