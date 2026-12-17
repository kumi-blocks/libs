//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

func raise(ctx context.Context, tx pgx.Tx, code string) error {
	_, err := tx.Exec(ctx, "DO $$ BEGIN RAISE EXCEPTION 'forced' USING ERRCODE = '"+code+"'; END $$")
	return err
}

func TestInTxRetriesSerializationFailureAndDeadlock(t *testing.T) {
	for _, code := range []string{"40001", "40P01"} {
		t.Run(code, func(t *testing.T) {
			tenant := newTenant(sharedSchema)
			attempts := 0
			err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
				attempts++
				if err := insertAccount(ctx, tx, tenant.id, ids.NewV7()); err != nil {
					return err
				}
				if attempts < 3 {
					return raise(ctx, tx, code)
				}
				return nil
			})
			if err != nil || attempts != 3 {
				t.Fatalf("err=%v attempts=%d", err, attempts)
			}
			if got := countRows(t, tenant, "account"); got != 1 {
				t.Fatalf("accounts: got %d, want 1", got)
			}
		})
	}
}

func TestInTxStopsRetryingAtTheLimit(t *testing.T) {
	cases := map[string]struct {
		opts     []postgres.TxOption
		attempts int
	}{
		"default": {nil, postgres.DefaultMaxAttempts},
		"one":     {[]postgres.TxOption{postgres.WithMaxAttempts(0)}, 1},
		"five":    {[]postgres.TxOption{postgres.WithMaxAttempts(5)}, 5},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			attempts := 0
			err := db.InTx(newTenant(sharedSchema).ctx, func(ctx context.Context, tx pgx.Tx) error {
				attempts++
				return raise(ctx, tx, "40001")
			}, c.opts...)
			var pgErr *pgconn.PgError
			if !errs.HasCode(err, errs.Conflict) || !errors.As(err, &pgErr) || attempts != c.attempts {
				t.Fatalf("err=%v attempts=%d, want %d", err, attempts, c.attempts)
			}
		})
	}
}

func TestInTxDoesNotRetryOtherErrors(t *testing.T) {
	attempts := 0
	err := db.InTx(newTenant(sharedSchema).ctx, func(ctx context.Context, tx pgx.Tx) error {
		attempts++
		return raise(ctx, tx, "23505")
	})
	if err == nil || attempts != 1 {
		t.Fatalf("err=%v attempts=%d", err, attempts)
	}
}

func TestSerializableConflictIsRetriedUntilBothCommit(t *testing.T) {
	tenant := newTenant(sharedSchema)
	ctx, cancel := context.WithTimeout(tenant.ctx, 10*time.Second)
	defer cancel()

	attempts := 0
	insertIfAlone := func(ctx context.Context, tx pgx.Tx, concurrent func() error) error {
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM account").Scan(&n); err != nil {
			return err
		}
		if err := concurrent(); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		return insertAccount(ctx, tx, tenant.id, ids.NewV7())
	}
	noop := func() error { return nil }
	serializable := postgres.WithIsolation(pgx.Serializable)

	err := db.InTx(ctx, func(txCtx context.Context, tx pgx.Tx) error {
		attempts++
		return insertIfAlone(txCtx, tx, func() error {
			if attempts > 1 {
				return nil
			}
			return db.InTx(ctx, func(otherCtx context.Context, other pgx.Tx) error {
				return insertIfAlone(otherCtx, other, noop)
			}, serializable)
		})
	}, serializable)
	if err != nil || attempts != 2 {
		t.Fatalf("err=%v attempts=%d, want 2", err, attempts)
	}
	if got := countRows(t, tenant, "account"); got != 1 {
		t.Fatalf("accounts: got %d, want 1", got)
	}
}

func TestInTxHonorsIsolationAndAccessMode(t *testing.T) {
	tenant := newTenant(sharedSchema)
	check := func(wantIsolation, wantReadOnly string, opts ...postgres.TxOption) {
		t.Helper()
		err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
			var isolation, readOnly string
			if err := tx.QueryRow(ctx, "SELECT current_setting('transaction_isolation'), current_setting('transaction_read_only')").
				Scan(&isolation, &readOnly); err != nil {
				return err
			}
			if isolation != wantIsolation || readOnly != wantReadOnly {
				t.Fatalf("got %s/%s, want %s/%s", isolation, readOnly, wantIsolation, wantReadOnly)
			}
			return nil
		}, opts...)
		if err != nil {
			t.Fatal(err)
		}
	}
	check("read committed", "off")
	check("repeatable read", "on", postgres.WithIsolation(pgx.RepeatableRead), postgres.WithReadOnly())
}

func TestReadinessCheck(t *testing.T) {
	separate, err := postgres.NewPool(context.Background(), postgres.Config{URL: appURL, MaxConnLifetime: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	check := postgres.NewReadinessCheck(separate)
	if err := check(context.Background()); err != nil {
		t.Fatalf("ready: %v", err)
	}
	separate.Close()
	if err := check(context.Background()); err == nil {
		t.Fatal("closed pool: expected error")
	}
}
