//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

const lockKey = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`

func TestInTxGivesUpOnALockAfterTheLockTimeout(t *testing.T) {
	tenant := newTenant()
	locked, release, holder := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		holder <- db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, lockKey, tenant.id.String())
			close(locked)
			<-release
			return err
		})
	}()
	<-locked
	start, attempts := time.Now(), 0
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		attempts++
		_, err := tx.Exec(ctx, lockKey, tenant.id.String())
		return err
	}, postgres.WithLockTimeout(100*time.Millisecond))
	waited := time.Since(start)
	close(release)
	if holderErr := <-holder; holderErr != nil {
		t.Fatal(holderErr)
	}
	if !postgres.IsLockTimeout(err) || attempts != 1 || waited < 100*time.Millisecond {
		t.Fatalf("err=%v attempts=%d waited=%s", err, attempts, waited)
	}
}

func TestLockTimeoutEndsWithItsTransaction(t *testing.T) {
	for name, c := range map[string]struct {
		opts []postgres.TxOption
		want string
	}{
		"with":              {[]postgres.TxOption{postgres.WithLockTimeout(1500 * time.Millisecond)}, "1500ms"},
		"below the unit":    {[]postgres.TxOption{postgres.WithLockTimeout(time.Microsecond)}, "1ms"},
		"without, as after": {nil, "0"},
	} {
		t.Run(name, func(t *testing.T) {
			var got string
			err := db.InTx(newTenant().ctx, func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, "SHOW lock_timeout").Scan(&got)
			}, c.opts...)
			if err != nil || got != c.want {
				t.Fatalf("lock_timeout %q, want %q, err=%v", got, c.want, err)
			}
		})
	}
}
