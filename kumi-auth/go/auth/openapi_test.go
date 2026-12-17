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
  - bearerAuth: [kura:ledgers:read]
paths:
  /kura/v1/ledgers:
    parameters:
      - name: x
        in: query
    get:
      operationId: listLedgers
    post:
      operationId: createLedger
      security:
        - bearerAuth: [kura:ledgers:write]
  /kura/v1/ledgers/{ledger_id}:
    get:
      operationId: getLedger
      security:
        - bearerAuth: [kura:ledgers:read]
`

func TestNewRoutePolicyFromOpenAPIReadsOneScopePerOperation(t *testing.T) {
	policy, err := NewRoutePolicyFromOpenAPI([]byte(testContract), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"GET /kura/v1/ledgers", "GET /kura/v1/ledgers/{ledger_id}", "POST /kura/v1/ledgers"}
	if got := policy.ListPatterns(); !slices.Equal(got, want) {
		t.Fatalf("patterns = %v", got)
	}
	ctx := WithClaims(context.Background(), Claims{Scopes: []string{"kura:ledgers:read"}})
	if err := policy.Authorize(ctx, "GET /kura/v1/ledgers"); err != nil {
		t.Fatalf("document default scope: %v", err)
	}
	if err := policy.Authorize(ctx, "POST /kura/v1/ledgers"); !errs.HasCode(err, errs.InsufficientScope) {
		t.Fatalf("want insufficient scope, got %v", err)
	}
	if err := policy.Authorize(ctx, "DELETE /kura/v1/ledgers"); !errs.HasCode(err, errs.InsufficientScope) {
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
		"two schemes at once":  `{"security":[{"bearerAuth":["x:items:read"],"dpopAuth":["x:items:read"]}]}`,
	} {
		spec := `{"paths":{"/v1/x":{"get":` + operation + `}}}`
		if _, err := NewRoutePolicyFromOpenAPI([]byte(spec), "bearerAuth"); err == nil || !strings.Contains(err.Error(), "GET /v1/x") {
			t.Errorf("%s: want an error naming the operation, got %v", name, err)
		}
	}
}

func TestNewRoutePolicyFromOpenAPIReadsTheScopeOfAnyGivenScheme(t *testing.T) {
	spec := `{"paths":{"/v1/x":{"get":{"security":[{"bearerAuth":["x:items:read"]}]},"post":{"security":[{"dpopAuth":["x:items:write"]}]}}}}`
	policy, err := NewRoutePolicyFromOpenAPI([]byte(spec), "bearerAuth", "dpopAuth")
	if err != nil {
		t.Fatal(err)
	}
	if got := policy.ListPermissions(); !slices.Equal(got, []Permission{"x:items:read", "x:items:write"}) {
		t.Fatalf("permissions = %v", got)
	}
	if _, err := NewRoutePolicyFromOpenAPI([]byte(spec), "bearerAuth"); err == nil || !strings.Contains(err.Error(), "POST /v1/x") {
		t.Fatalf("a scheme not given must be refused, got %v", err)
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
	if _, err := NewRoutePolicyFromOpenAPI([]byte(testContract), "bearerAuth", ""); err == nil {
		t.Error("want error with an empty extra scheme")
	}
}

const auditContract = `
openapi: 3.1.0
paths:
  /kura/v1/accounts/{account_id}/balances:
    get:
      operationId: getBalances
      x-kumi-audit: sensitive
      security:
        - bearerAuth: [kura:balances:read]
  /kura/v1/ledgers:
    get:
      operationId: listLedgers
      security:
        - bearerAuth: [kura:ledgers:read]
`

func TestRoutePolicyKeepsOperationIDAndAuditClass(t *testing.T) {
	policy, err := NewRoutePolicyFromOpenAPI([]byte(auditContract), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	sensitive, ok := policy.ReadRoute("GET /kura/v1/accounts/{account_id}/balances")
	want := RouteInfo{Pattern: "GET /kura/v1/accounts/{account_id}/balances", OperationID: "getBalances", Permission: "kura:balances:read", Sensitive: true}
	if !ok || sensitive != want {
		t.Fatalf("sensitive route = %+v, %v", sensitive, ok)
	}
	ordinary, ok := policy.ReadRoute("GET /kura/v1/ledgers")
	if !ok || ordinary.Sensitive || ordinary.OperationID != "listLedgers" {
		t.Fatalf("ordinary route = %+v, %v", ordinary, ok)
	}
	if _, ok := policy.ReadRoute("DELETE /kura/v1/ledgers"); ok {
		t.Fatal("route outside the contract must not be known")
	}
}

func TestRoutePolicyRejectsUnknownAuditClass(t *testing.T) {
	spec := strings.Replace(auditContract, "x-kumi-audit: sensitive", "x-kumi-audit: always", 1)
	if _, err := NewRoutePolicyFromOpenAPI([]byte(spec), "bearerAuth"); err == nil || !strings.Contains(err.Error(), "x-kumi-audit") {
		t.Fatalf("err = %v", err)
	}
}

func TestRoutePolicyFromMapKnowsRoutesWithoutAuditClass(t *testing.T) {
	policy, err := NewRoutePolicy(map[string]Permission{"GET /v1/x": "x:items:read"}, "/v1/")
	if err != nil {
		t.Fatal(err)
	}
	if info, ok := policy.ReadRoute("GET /v1/x"); !ok || info.Permission != "x:items:read" || info.Sensitive || info.OperationID != "" {
		t.Fatalf("route = %+v, %v", info, ok)
	}
	if info, ok := policy.ReadRoute("/v1/"); !ok || info.Permission != "" {
		t.Fatalf("authenticated-only route = %+v, %v", info, ok)
	}
}

func TestRoutePolicyFromMapNamesTheOperationsItIsGiven(t *testing.T) {
	policy, err := NewRoutePolicy(map[string]Permission{"GET /v1/x": "x:items:read"}, "/v1/", "GET /v1/me")
	if err != nil {
		t.Fatal(err)
	}
	policy.WithOperations(map[string]string{"GET /v1/x": "list-x", "GET /v1/me": "read-me"})
	if info, _ := policy.ReadRoute("GET /v1/x"); info.OperationID != "list-x" || info.Permission != "x:items:read" {
		t.Fatalf("route = %+v", info)
	}
	if info, _ := policy.ReadRoute("GET /v1/me"); info.OperationID != "read-me" {
		t.Fatalf("authenticated-only route = %+v", info)
	}
	if info, _ := policy.ReadRoute("/v1/"); info.OperationID != "" {
		t.Fatalf("catch-all = %+v", info)
	}
}
