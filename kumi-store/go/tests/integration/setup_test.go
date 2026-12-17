//go:build integration

package integration

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-testkit/go"
	"github.com/kumi-blocks/libs/kumi-testkit/go/pgtest"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"
)

const (
	sharedSchema = "shared"
	schemaOne    = "tenant_one"
	schemaTwo    = "tenant_two"
	appUser      = pgtest.AppRole
)

const accountDDL = `CREATE TABLE account (id uuid PRIMARY KEY, tenant_id uuid NOT NULL, name text NOT NULL);
	ALTER TABLE account ENABLE ROW LEVEL SECURITY;
	ALTER TABLE account FORCE ROW LEVEL SECURITY;
	CREATE POLICY account_tenant ON account
	    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
	    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);`

var (
	adminURL string
	appURL   string
	pool     *pgxpool.Pool
	db       *postgres.DB
)

func TestMain(m *testing.M) {
	os.Exit(testkit.Run(m, setUp))
}

func setUp(ctx context.Context, teardown *testkit.Teardown) error {
	server, err := pgtest.Start(ctx)
	if err != nil {
		return err
	}
	teardown.Add(server.Terminate)
	adminURL, appURL = server.AdminURL, server.AppURL

	outboxDDL, err := os.ReadFile("../../outbox/schema.sql")
	if err != nil {
		return err
	}
	if err = server.CreateTenantSchemas(ctx, []string{sharedSchema, schemaOne, schemaTwo}, string(outboxDDL), accountDDL); err != nil {
		return err
	}
	pool, err = postgres.NewPool(ctx, postgres.Config{URL: appURL, MaxConns: 10, MinConns: 1})
	if err != nil {
		return err
	}
	teardown.Add(pool.Close)
	db = postgres.NewDB(pool)
	return nil
}

type tenantFixture struct {
	id  ids.UUID
	ctx context.Context
}

func newTenant(schema string) tenantFixture {
	tenant := tenanttest.NewTenant(schema)
	return tenantFixture{id: tenant.ID, ctx: tenanttest.NewContext(tenant)}
}

func newMessage(aggregateID ids.UUID) outbox.Message {
	return outbox.Message{
		ID:               ids.NewV7(),
		AggregateType:    "account",
		AggregateID:      aggregateID.String(),
		AggregateVersion: 1,
		EventType:        "account.created",
		Topic:            "kumi.account",
		Headers:          map[string]string{"traceparent": "00-abc-def-01"},
		Payload:          []byte(`{"name":"main"}`),
	}
}

func insertAccount(ctx context.Context, tx pgx.Tx, tenantID, accountID ids.UUID) error {
	_, err := tx.Exec(ctx, "INSERT INTO account (id, tenant_id, name) VALUES ($1, $2, 'main')", accountID, tenantID)
	return err
}

func createAccount(t *testing.T, tenant tenantFixture) (ids.UUID, outbox.Message) {
	t.Helper()
	accountID := ids.NewV7()
	message := newMessage(accountID)
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := insertAccount(ctx, tx, tenant.id, accountID); err != nil {
			return err
		}
		return outbox.Write(ctx, tx, message)
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	return accountID, message
}

func countRows(t *testing.T, tenant tenantFixture, table string) int {
	t.Helper()
	var n int
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n)
	})
	if err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func fetchPending(t *testing.T, tenant tenantFixture, limit int) []outbox.Message {
	t.Helper()
	var messages []outbox.Message
	err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		messages, err = outbox.FetchPending(ctx, tx, limit)
		return err
	})
	if err != nil {
		t.Fatalf("fetch pending: %v", err)
	}
	return messages
}
