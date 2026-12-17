package auth

import (
	"context"
	"slices"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

func TestParsePermission(t *testing.T) {
	for _, ok := range []string{"ledger:transactions:write", "ledger:read", "a_b:c1"} {
		if _, err := ParsePermission(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "ledger", "Ledger:read", "ledger:", ":read", "ledger:*", "ledger::read", "ledger:read "} {
		if _, err := ParsePermission(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAllowsDeniesByDefault(t *testing.T) {
	claims := Claims{Scopes: []string{"ledger:transactions:read"}}
	if !claims.Allows("ledger:transactions:read") {
		t.Fatal("granted scope denied")
	}
	for _, p := range []Permission{"", "ledger:transactions:write", "ledger:transactions", "ledger:*"} {
		if claims.Allows(p) {
			t.Errorf("%q allowed", p)
		}
	}
	if (Claims{}).Allows("ledger:transactions:read") {
		t.Fatal("no scopes must deny")
	}
}

func TestRequire(t *testing.T) {
	if err := Require(context.Background(), "ledger:x:read"); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("without claims: %v", err)
	}
	ctx := WithClaims(context.Background(), Claims{Scopes: []string{"ledger:x:read"}})
	if err := Require(ctx, "ledger:x:read"); err != nil {
		t.Fatal(err)
	}
	if err := Require(ctx, "ledger:x:write"); !errs.HasCode(err, errs.InsufficientScope) {
		t.Fatalf("missing scope: %v", err)
	}
}

func TestNewRoutePolicyValidates(t *testing.T) {
	if _, err := NewRoutePolicy(map[string]Permission{"GET /x": "bad"}); err == nil {
		t.Fatal("bad permission accepted")
	}
	if _, err := NewRoutePolicy(map[string]Permission{"GET /x": "a:read"}, "GET /x"); err == nil {
		t.Fatal("route both permissioned and authenticated-only accepted")
	}
}

func TestRoutePolicyLists(t *testing.T) {
	policy, err := NewRoutePolicy(map[string]Permission{"GET /b": "a:read", "GET /a": "a:read", "POST /a": "a:write"}, "/v1/")
	if err != nil {
		t.Fatal(err)
	}
	if got := policy.ListPatterns(); !slices.Equal(got, []string{"/v1/", "GET /a", "GET /b", "POST /a"}) {
		t.Fatalf("patterns = %v", got)
	}
	if got := policy.ListPermissions(); !slices.Equal(got, []Permission{"a:read", "a:write"}) {
		t.Fatalf("permissions = %v", got)
	}
}
