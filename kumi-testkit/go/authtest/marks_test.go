package authtest

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const markedContract = `
paths:
  /kanri/v1/plans:
    get: {security: [{bearerAuth: [kanri:plans:read]}]}
  /kanri/v1/plans/{plan_id}:
    put: {security: [{bearerAuth: [kanri:plans:write]}]}
  /kanri/v1/settings:
    put: {security: [{bearerAuth: [kanri:settings:write]}]}
x-kumi-scopes:
  scopes:
    - {name: "kanri:plans:read", callers: [person, app], tenant: own}
    - {name: "kanri:plans:write", callers: [person], tenant: own, marks: [fresh_mfa]}
    - {name: "kanri:settings:write", callers: [person, app], tenant: own, marks: [step_up]}
`

func buildTenantScope(name auth.Permission) auth.Scope {
	return auth.Scope{Name: name, Callers: []auth.Caller{auth.CallerPerson, auth.CallerApp}, Tenant: auth.ReachOwn}
}

func newMarkedHandler(t *testing.T, policy *auth.RoutePolicy, tenantID ids.UUID) http.Handler {
	t.Helper()
	authenticate := auth.NewMiddleware(NewVerifier(), policy, newResolver(t, tenantID), slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	for _, pattern := range policy.ListPatterns() {
		mux.Handle(pattern, authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))
	}
	return mux
}

func TestFindUnchallengedRoutesNamesTheMarkedRoutesTheAPILetsThrough(t *testing.T) {
	enforced, err := auth.NewRoutePolicyFromOpenAPI([]byte(markedContract), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	found, err := FindUnchallengedRoutes(newMarkedHandler(t, enforced, ids.NewV7()), []byte(markedContract), "bearerAuth")
	if err != nil || len(found) != 0 {
		t.Fatalf("enforced marks: %v, %v", found, err)
	}

	ignored, err := auth.NewRoutePolicy(map[string]auth.Scope{
		"GET /kanri/v1/plans":           buildTenantScope("kanri:plans:read"),
		"PUT /kanri/v1/plans/{plan_id}": buildTenantScope("kanri:plans:write"),
		"PUT /kanri/v1/settings":        buildTenantScope("kanri:settings:write"),
	})
	if err != nil {
		t.Fatal(err)
	}
	found, err = FindUnchallengedRoutes(newMarkedHandler(t, ignored, ids.NewV7()), []byte(markedContract), "bearerAuth")
	if err != nil || len(found) != 5 || !slices.ContainsFunc(found, func(s string) bool { return strings.HasPrefix(s, "PUT /kanri/v1/settings: ") }) {
		t.Fatalf("ignored marks: %v, %v", found, err)
	}
}

func TestATokenWithRecentMFAPassesTheFreshMFARoute(t *testing.T) {
	policy, err := auth.NewRoutePolicyFromOpenAPI([]byte(markedContract), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	tenantID := ids.NewV7()
	req := httptest.NewRequest(http.MethodPut, "/kanri/v1/plans/1", nil)
	req.Header.Set("Authorization", "Bearer "+Default().SignToken(Token{
		TenantID: tenantID, Scopes: []string{"kanri:plans:write"}, AuthMethods: []string{"pwd", "mfa"}, AuthTime: time.Now(),
	}))
	rec := httptest.NewRecorder()
	newMarkedHandler(t, policy, tenantID).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
}
