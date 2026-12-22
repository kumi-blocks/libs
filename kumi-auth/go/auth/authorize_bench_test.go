package auth

import (
	"context"
	"testing"
)

func BenchmarkAuthorizeMoneyRoute(b *testing.B) {
	const pattern = "PUT /scopes/0"
	access := buildContract(Scope{Name: "kura:transactions:write", Callers: []Caller{CallerPerson, CallerApp}, Tenant: ReachOwn, Marks: []string{markMoney}})
	declared, err := NewRoutePolicyFromOpenAPI(access, "bearerAuth")
	if err != nil {
		b.Fatal(err)
	}
	legacy, err := NewRoutePolicy(map[string]Permission{pattern: "kura:transactions:write"})
	if err != nil {
		b.Fatal(err)
	}
	app := Claims{Caller: CallerApp, Scopes: []string{"kura:transactions:read", "kura:transactions:write"}}
	person := Claims{Caller: CallerOperator, Scopes: app.Scopes, AuthMethods: []string{"pwd", "otp", "mfa"}}
	for _, bc := range []struct {
		name   string
		policy *RoutePolicy
		claims Claims
	}{{"callers/app", declared, app}, {"callers/operator", declared, person}, {"legacy/app", legacy, app}} {
		ctx := withProvenKey(WithClaims(context.Background(), bc.claims), "jkt")
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := bc.policy.Authorize(ctx, pattern); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestAuthorizeDoesNotAllocate(t *testing.T) {
	policy, err := NewRoutePolicyFromOpenAPI(buildContract(Scope{Name: "kura:transactions:write", Callers: []Caller{CallerPerson, CallerApp}, Tenant: ReachOwn}), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	ctx := withProvenKey(WithClaims(t.Context(), Claims{Caller: CallerApp, Scopes: []string{"kura:transactions:write"}}), "jkt")
	allocations := testing.AllocsPerRun(100, func() {
		if err := policy.Authorize(ctx, "PUT /scopes/0"); err != nil {
			t.Fatal(err)
		}
	})
	if allocations != 0 {
		t.Fatalf("%v allocations", allocations)
	}
}
