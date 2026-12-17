package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func TestInTxWithoutTenantNeverTouchesThePool(t *testing.T) {
	err := NewDB(nil).InTx(context.Background(), func(context.Context, pgx.Tx) error {
		t.Fatal("fn must not run")
		return nil
	})
	if !errs.HasCode(err, errs.TenantNotResolved) {
		t.Fatalf("expected KUMI-0013, got %v", err)
	}
}

func TestInTxWithUnsafeSchemaNeverTouchesThePool(t *testing.T) {
	ctx := tenancy.WithTenant(context.Background(), tenancy.Tenant{ID: ids.NewV7()})
	for _, schema := range []string{"", "Tenant", "a b", "a,public", `a"; DROP SCHEMA x`, "public", "pg_catalog", "information_schema", "1abc", "_a", strings.Repeat("a", 64)} {
		err := NewDB(nil, WithSchema(schema)).InTx(ctx, func(context.Context, pgx.Tx) error {
			t.Fatal("fn must not run")
			return nil
		})
		if !errs.HasCode(err, errs.Internal) {
			t.Errorf("schema %q: expected KUMI-0014, got %v", schema, err)
		}
	}
}

func TestInTxWithoutSchemaNeverTouchesThePool(t *testing.T) {
	ctx := tenancy.WithTenant(context.Background(), tenancy.Tenant{ID: ids.NewV7()})

	err := NewDB(nil).InTx(ctx, func(context.Context, pgx.Tx) error {
		t.Fatal("fn must not run")
		return nil
	})

	if !errs.HasCode(err, errs.Internal) {
		t.Fatalf("expected KUMI-0014, got %v", err)
	}
}

func TestValidateSchema(t *testing.T) {
	for _, name := range []string{"kura", "a", "kura_ledger", "a1_b2", strings.Repeat("a", 63)} {
		if err := ValidateSchema(name); err != nil {
			t.Errorf("%q should be valid: %v", name, err)
		}
	}
	for _, name := range []string{"", "Kura", "1a", "_a", "a-b", "a.b", "public", "information_schema", "pg_temp", strings.Repeat("a", 64)} {
		if err := ValidateSchema(name); err == nil {
			t.Errorf("%q should be invalid", name)
		}
	}
}

func TestBuildSearchPath(t *testing.T) {
	cases := []struct {
		name     string
		schema   string
		suffixes []string
		want     string
	}{
		{"single schema without suffixes", "acme", nil, `"acme"`},
		{"one schema per suffix in order", "acme", []string{"ledger", "catalog"}, `"acme_ledger", "acme_catalog"`},
		{"longest base that still fits", strings.Repeat("a", 55), []string{"catalog"}, `"` + strings.Repeat("a", 55) + `_catalog"`},
		{"derived name too long", strings.Repeat("a", 56), []string{"catalog"}, ""},
		{"unsafe suffix", "acme", []string{`x", public, "y`}, ""},
		{"reserved base stays reserved", "public", []string{"ledger"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildSearchPath(tc.schema, tc.suffixes)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestIsRetryable(t *testing.T) {
	cases := map[string]struct {
		err  error
		want bool
	}{
		"nil":                   {nil, false},
		"plain":                 {errors.New("boom"), false},
		"serialization failure": {fmt.Errorf("x: %w", &pgconn.PgError{Code: "40001"}), true},
		"deadlock":              {&pgconn.PgError{Code: "40P01"}, true},
		"unique violation":      {&pgconn.PgError{Code: "23505"}, false},
	}
	for name, c := range cases {
		if got := isRetryable(c.err); got != c.want {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}

func TestWaitBackoffStopsWhenContextIsDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitBackoff(ctx, 30); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestNewPoolRejectsBadConfig(t *testing.T) {
	for _, url := range []string{"", "postgres://%zz"} {
		if _, err := NewPool(context.Background(), Config{URL: url}); err == nil {
			t.Errorf("url %q: expected error", url)
		}
	}
}
