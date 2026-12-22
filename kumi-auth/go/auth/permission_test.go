package auth

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

func TestRequire(t *testing.T) {
	if err := Require(context.Background(), "kura:x:read"); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("without claims: %v", err)
	}
	ctx := WithClaims(context.Background(), Claims{Scopes: []string{"kura:x:read"}})
	if err := Require(ctx, "kura:x:read"); err != nil {
		t.Fatal(err)
	}
	if err := Require(ctx, "kura:x:write"); !errs.HasCode(err, errs.InsufficientScope) {
		t.Fatalf("missing scope: %v", err)
	}
}

func TestAPolicyInCodeFollowsTheRulesOfAContract(t *testing.T) {
	for problem, scope := range map[string]Scope{
		"must be resource:action": buildTenantScope("bad"),
		"declare callers":         {Name: "a:read", Tenant: ReachOwn},
		"declare tenant":          {Name: "a:read", Callers: []Caller{CallerPerson}},
		"act on customers":        {Name: "a:read", Callers: []Caller{CallerOperator}, Tenant: ReachCustomers},
	} {
		if _, err := NewRoutePolicy(map[string]Scope{"GET /x": scope}); err == nil || !strings.Contains(err.Error(), problem) || !strings.Contains(err.Error(), "GET /x") {
			t.Errorf("%s: %v", problem, err)
		}
	}
	policy, err := NewRoutePolicy(map[string]Scope{"GET /x": {Name: "a:read", Callers: []Caller{CallerPerson}, Tenant: ReachOwn}})
	if err != nil {
		t.Fatal(err)
	}
	for caller, want := range map[Caller]errs.Definition{CallerApp: errs.InsufficientScope, "": errs.Unauthenticated} {
		ctx := WithClaims(t.Context(), Claims{Caller: caller, Scopes: []string{"a:read"}})
		if err := policy.Authorize(ctx, "GET /x"); !errs.HasCode(err, want) {
			t.Errorf("caller %q: %v", caller, err)
		}
	}
}

func TestRoutePolicyLists(t *testing.T) {
	policy, err := NewRoutePolicy(map[string]Scope{"GET /b": buildTenantScope("a:read"), "GET /a": buildTenantScope("a:read"), "POST /a": buildTenantScope("a:write")})
	if err != nil {
		t.Fatal(err)
	}
	if got := policy.ListPatterns(); !slices.Equal(got, []string{"GET /a", "GET /b", "POST /a"}) {
		t.Fatalf("patterns = %v", got)
	}
	if got := policy.ListPermissions(); !slices.Equal(got, []Permission{"a:read", "a:write"}) {
		t.Fatalf("permissions = %v", got)
	}
}

func TestRoutePolicyRefusesMoneyWithoutAProvenKey(t *testing.T) {
	policy, err := NewRoutePolicy(map[string]Scope{"/kumi.kura.v1.Ledger/CreateHold": buildTenantScope("kura:holds:write")})
	if err != nil {
		t.Fatal(err)
	}
	app := WithClaims(context.Background(), Claims{TenantID: testTenant, Caller: CallerApp, Scopes: []string{"kura:holds:write"}})
	if err := policy.Authorize(app, "/kumi.kura.v1.Ledger/CreateHold"); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("err = %v, want a gRPC call refused without a DPoP proof", err)
	}
	if err := policy.Authorize(withProvenKey(app, "jkt"), "/kumi.kura.v1.Ledger/CreateHold"); err != nil {
		t.Fatal(err)
	}
	if !IsMoneyPermission("kura:transactions:write") || IsMoneyPermission("kura:transactions:read") {
		t.Fatal("money permissions")
	}
}
