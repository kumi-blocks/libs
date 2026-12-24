package erasure

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// StateTable is the table of schema.sql. It has a tenant_id and is not data of the erased tenant.
const StateTable = "tenant_erasures"

// Partitions are left out: they follow their parent.
const selectTenantTables = `SELECT n.nspname, c.relname
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_attribute a ON a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped
WHERE n.nspname = ANY($1) AND c.relkind IN ('r', 'p') AND NOT c.relispartition
ORDER BY 1, 2`

type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// CheckTables fails when a table with a tenant_id in the schemas belongs to no class or to two, and when a class names
// a table that does not exist. Each service runs it in its integration tests, after the migrations, so a new table says
// what happens to it when the customer leaves.
func CheckTables(ctx context.Context, db Querier, schemas []string, classes []Class) error {
	rows, err := db.Query(ctx, selectTenantTables, schemas)
	if err != nil {
		return fmt.Errorf("erasure: list tables: %w", err)
	}
	type table struct{ Schema, Name string }
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[table])
	if err != nil {
		return fmt.Errorf("erasure: list tables: %w", err)
	}
	if len(found) == 0 {
		return fmt.Errorf("erasure: no table with a tenant_id in %s", strings.Join(schemas, ", "))
	}
	owners := map[string][]string{}
	for _, class := range classes {
		for _, name := range class.Tables {
			owners[name] = append(owners[name], class.Name)
		}
	}
	var problems []error
	known := map[string]bool{}
	for _, t := range found {
		if t.Name == StateTable {
			continue
		}
		qualified := t.Schema + "." + t.Name
		known[t.Name], known[qualified] = true, true
		switch classNames := slices.Concat(owners[t.Name], owners[qualified]); len(classNames) {
		case 0:
			problems = append(problems, fmt.Errorf("erasure: table %s has no class", qualified))
		case 1:
		default:
			problems = append(problems, fmt.Errorf("erasure: table %s is in the classes %s", qualified, strings.Join(classNames, ", ")))
		}
	}
	for name, classNames := range owners {
		if !known[name] {
			problems = append(problems, fmt.Errorf("erasure: class %s has table %s, which has no tenant_id or does not exist", classNames[0], name))
		}
	}
	return errors.Join(problems...)
}
