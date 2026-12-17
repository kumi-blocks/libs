package auth

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

const testContract = `
openapi: 3.1.0
security:
  - bearerAuth: [ledger:ledgers:read]
paths:
  /ledger/v1/ledgers:
    parameters:
      - name: x
        in: query
    get:
      operationId: listLedgers
    post:
      operationId: createLedger
      security:
        - bearerAuth: [ledger:ledgers:write]
  /ledger/v1/ledgers/{ledger_id}:
    get:
      operationId: getLedger
      security:
        - bearerAuth: [ledger:ledgers:read]
`

func TestNewRoutePolicyFromOpenAPIReadsOneScopePerOperation(t *testing.T) {
	policy, err := NewRoutePolicyFromOpenAPI([]byte(testContract), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /ledger/v1/ledgers", "GET /ledger/v1/ledgers/{ledger_id}", "POST /ledger/v1/ledgers"}
	if got := policy.ListPatterns(); !slices.Equal(got, want) {
		t.Fatalf("patterns = %v", got)
	}
	ctx := WithClaims(context.Background(), Claims{Scopes: []string{"ledger:ledgers:read"}})
	if err := policy.Authorize(ctx, "GET /ledger/v1/ledgers"); err != nil {
		t.Fatalf("document default scope: %v", err)
	}
	if err := policy.Authorize(ctx, "POST /ledger/v1/ledgers"); !errs.HasCode(err, errs.InsufficientScope) {
		t.Fatalf("want insufficient scope, got %v", err)
	}
	if err := policy.Authorize(ctx, "DELETE /ledger/v1/ledgers"); !errs.HasCode(err, errs.InsufficientScope) {
		t.Fatalf("route outside the contract must be denied, got %v", err)
	}
}

func TestNewRoutePolicyFromOpenAPIAcceptsJSON(t *testing.T) {
	spec := `{"paths":{"/v1/x":{"get":{"security":[{"bearerAuth":["x:items:read"]}]}}}}`
	policy, err := NewRoutePolicyFromOpenAPI([]byte(spec), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	if got := policy.ListPermissions(); !slices.Equal(got, []Permission{"x:items:read"}) {
		t.Fatalf("permissions = %v", got)
	}
}

func TestNewRoutePolicyFromOpenAPIRejectsOperationsWithoutOneScope(t *testing.T) {
	for name, operation := range map[string]string{
		"no security":          `{}`,
		"public operation":     `{"security":[]}`,
		"two scopes":           `{"security":[{"bearerAuth":["x:items:read","x:items:write"]}]}`,
		"two requirements":     `{"security":[{"bearerAuth":["x:items:read"]},{"bearerAuth":["x:items:write"]}]}`,
		"another scheme":       `{"security":[{"apiKey":["x:items:read"]}]}`,
		"malformed permission": `{"security":[{"bearerAuth":["Items"]}]}`,
	} {
		spec := `{"paths":{"/v1/x":{"get":` + operation + `}}}`
		if _, err := NewRoutePolicyFromOpenAPI([]byte(spec), "bearerAuth"); err == nil || !strings.Contains(err.Error(), "GET /v1/x") {
			t.Errorf("%s: want an error naming the operation, got %v", name, err)
		}
	}
}

func TestNewRoutePolicyFromOpenAPIRejectsEmptyContracts(t *testing.T) {
	for name, spec := range map[string]string{"no paths": `{"openapi":"3.1.0"}`, "not a document": `[`} {
		if _, err := NewRoutePolicyFromOpenAPI([]byte(spec), "bearerAuth"); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := NewRoutePolicyFromOpenAPI([]byte(testContract), ""); err == nil {
		t.Error("want error without a scheme")
	}
}
