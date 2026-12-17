//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

func TestSuiteRunsWithARoleSubjectToRLS(t *testing.T) {
	var super, bypass bool
	err := pool.QueryRow(context.Background(),
		"SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user").Scan(&super, &bypass)
	if err != nil {
		t.Fatal(err)
	}
	if super || bypass {
		t.Fatalf("role bypasses RLS: rolsuper=%v rolbypassrls=%v", super, bypass)
	}
}

func TestQueryWithoutTenantFailsBeforeReachingTheDatabase(t *testing.T) {
	before := pool.Stat().AcquireCount()
	called := false
	err := db.InTx(context.Background(), func(context.Context, pgx.Tx) error {
		called = true
		return nil
	})
	if !errs.HasCode(err, errs.TenantNotResolved) {
		t.Fatalf("expected KUMI-0013, got %v", err)
	}
	if called || pool.Stat().AcquireCount() != before {
		t.Fatalf("database was reached: called=%v", called)
	}
}

func TestRawQueryOutsideInTxSeesNoRows(t *testing.T) {
	createAccount(t, newTenant(sharedSchema))

	conn, err := pgx.Connect(context.Background(), appURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	var n int
	if err := conn.QueryRow(context.Background(), "SELECT count(*) FROM shared.account").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("got %d rows without tenant, want 0", n)
	}
}

func TestTenantCannotReadOrWriteAnotherTenantsRows(t *testing.T) {
	owner, intruder := newTenant(sharedSchema), newTenant(sharedSchema)
	accountID, message := createAccount(t, owner)

	if accounts, events := countRows(t, intruder, "account"), countRows(t, intruder, "outbox"); accounts != 0 || events != 0 {
		t.Fatalf("intruder sees %d accounts and %d events", accounts, events)
	}
	if pending := fetchPending(t, intruder, 100); len(pending) != 0 {
		t.Fatalf("intruder fetched %d messages", len(pending))
	}

	for _, statement := range []string{
		"UPDATE account SET name = 'hacked' WHERE id = $1",
		"DELETE FROM account WHERE id = $1",
	} {
		err := db.InTx(intruder.ctx, func(ctx context.Context, tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, statement, accountID)
			if err == nil && tag.RowsAffected() != 0 {
				t.Fatalf("%s affected %d rows", statement, tag.RowsAffected())
			}
			return err
		})
		if err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	forged := map[string]func(ctx context.Context, tx pgx.Tx) error{
		"insert entity": func(ctx context.Context, tx pgx.Tx) error {
			return insertAccount(ctx, tx, owner.id, ids.NewV7())
		},
		"insert event": func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO outbox (id, tenant_id, aggregate_type, aggregate_id, aggregate_version, event_type, topic, payload)
				VALUES ($1, $2, 'account', 'x', 1, 'e', 't', '')`, ids.NewV7(), owner.id)
			return err
		},
	}
	for name, write := range forged {
		var pgErr *pgconn.PgError
		if err := db.InTx(intruder.ctx, write); !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("%s: expected RLS violation 42501, got %v", name, err)
		}
	}

	err := db.InTx(intruder.ctx, func(ctx context.Context, tx pgx.Tx) error {
		return outbox.MarkPublished(ctx, tx, message.ID)
	})
	if !errors.Is(err, outbox.ErrMessageNotFound) {
		t.Fatalf("mark published: expected ErrMessageNotFound, got %v", err)
	}
	err = db.InTx(intruder.ctx, func(ctx context.Context, tx pgx.Tx) error {
		return outbox.MarkFailed(ctx, tx, message.ID, nil)
	})
	if !errors.Is(err, outbox.ErrMessageNotFound) {
		t.Fatalf("mark failed: expected ErrMessageNotFound, got %v", err)
	}

	if accounts, events := countRows(t, owner, "account"), len(fetchPending(t, owner, 10)); accounts != 1 || events != 1 {
		t.Fatalf("owner data changed: %d accounts, %d pending", accounts, events)
	}
}

func TestSchemaFollowsTheTenantOnAReusedConnection(t *testing.T) {
	single, err := postgres.NewPool(context.Background(), postgres.Config{URL: appURL, MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer single.Close()
	singleDB := postgres.NewDB(single)

	one, two := newTenant(schemaOne), newTenant(schemaTwo)
	createAccount(t, one)

	for range 3 {
		for _, c := range []struct {
			tenant tenantFixture
			schema string
			rows   int
		}{{one, schemaOne, 1}, {two, schemaTwo, 0}} {
			err := singleDB.InTx(c.tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
				var schema, tenantID string
				var rows int
				if err := tx.QueryRow(ctx, "SELECT current_schema(), current_setting('kumi.tenant_id'), (SELECT count(*) FROM account)").
					Scan(&schema, &tenantID, &rows); err != nil {
					return err
				}
				if schema != c.schema || tenantID != c.tenant.id.String() || rows != c.rows {
					t.Fatalf("got schema=%s tenant=%s rows=%d, want %s %s %d", schema, tenantID, rows, c.schema, c.tenant.id, c.rows)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	}

	var leftover string
	if err := single.QueryRow(context.Background(), "SELECT current_setting('kumi.tenant_id', true)").Scan(&leftover); err != nil {
		t.Fatal(err)
	}
	if leftover != "" {
		t.Fatalf("tenant leaked into the pooled connection: %q", leftover)
	}
}
