//go:build integration

package integration

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
)

const suffixedSchema = "suffixed"

func createSuffixedSchemas(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	for schema, table := range map[string]string{suffixedSchema + "_ledger": "movement", suffixedSchema + "_catalog": "product"} {
		statements := fmt.Sprintf(`CREATE SCHEMA %[1]s;
			CREATE TABLE %[1]s.%[2]s (id int);
			INSERT INTO %[1]s.%[2]s VALUES (1);
			GRANT USAGE ON SCHEMA %[1]s TO %[3]s;
			GRANT SELECT ON %[1]s.%[2]s TO %[3]s;`, schema, table, appUser)
		if _, err := conn.Exec(ctx, statements); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSchemaSuffixesExposeEverySchemaOfTheTenant(t *testing.T) {
	createSuffixedSchemas(t)
	tenant := newTenant(suffixedSchema)
	suffixed := postgres.NewDB(pool, postgres.WithSchemaSuffixes("ledger", "catalog"))

	var current string
	var rows int
	err := suffixed.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT current_schema()::text, (SELECT count(*) FROM movement) + (SELECT count(*) FROM product)").Scan(&current, &rows)
	})
	if err != nil {
		t.Fatal(err)
	}
	if current != suffixedSchema+"_ledger" || rows != 2 {
		t.Fatalf("current_schema=%s rows=%d", current, rows)
	}

	err = db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, execErr := tx.Exec(ctx, "SELECT 1 FROM movement")
		return execErr
	})
	if err == nil {
		t.Fatal("without the option the suffixed schemas must not be searched")
	}
}
