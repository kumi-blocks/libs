package authtest

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const accessContract = `
paths:
  /things: {get: {security: [{bearerAuth: [app:things:read]}]}}
  /transfers: {post: {security: [{dpopAuth: [app:transfers:write]}]}}
  /apps: {post: {security: [{bearerAuth: [app:apps:write]}]}}
  /brand: {get: {security: [{bearerAuth: []}], x-kumi-open: {class: token, reason: The same for everybody}}}
  /ping: {get: {security: [], x-kumi-open: {class: public, reason: Health}}}
  /sign-in: {post: {security: [{consoleAssertion: []}], x-kumi-open: {class: console, reason: No token yet}}}
  /tenants/{tenant_id}: {put: {security: [{bearerAuth: [app:tenants:apply]}]}}
  /tenants/{tenant_id}/close: {post: {security: [{bearerAuth: [app:tenants:close]}]}}
  /keys: {post: {security: [{bearerAuth: [app:keys:write]}]}}
x-kumi-scopes:
  scopes:
    - {name: "app:things:read", callers: [person, app], tenant: own}
    - {name: "app:transfers:write", callers: [person, app], tenant: own, marks: [money]}
    - {name: "app:apps:write", callers: [person], tenant: own, grants: credential, marks: [step_up]}
    - {name: "app:tenants:apply", callers: ["service:kanri"], tenant: customers}
    - {name: "app:tenants:close", callers: [operator], tenant: customers, marks: [fresh_mfa]}
    - {name: "app:keys:write", callers: [operator], tenant: installation, marks: [step_up]}
`

func readAccessPolicy(t *testing.T, installation auth.Installation) *auth.RoutePolicy {
	t.Helper()
	policy, err := auth.NewInstallationPolicyFromOpenAPI([]byte(accessContract), installation, "bearerAuth", "dpopAuth")
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

type anyTenant struct{}

func (anyTenant) Resolve(_ context.Context, id ids.UUID) (tenancy.Tenant, error) {
	return tenancy.Tenant{ID: id}, nil
}

// newService is a service that answers the routes of the contract behind enforced, with no use case behind them.
func newService(t *testing.T, contract, enforced *auth.RoutePolicy) http.Handler {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	authenticate := auth.NewMiddleware(NewVerifier(), enforced, anyTenant{}, logger)
	mux := http.NewServeMux()
	for _, pattern := range contract.ListPatterns() {
		route, _ := contract.ReadRoute(pattern)
		switch route.Open.Class {
		case auth.OpenPublic:
			mux.HandleFunc(pattern, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		case auth.OpenConsole:
			mux.HandleFunc(pattern, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
		default:
			mux.Handle(pattern, authenticate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("no use case") })))
		}
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		_ = errs.WriteProblem(w, errs.ToProblem(errs.New(errs.NotFound, "no route"), r.URL.Path, ""))
	})
	return mux
}

func TestFindUndeniedRoutesFindsNothingInAServiceThatEnforcesItsContract(t *testing.T) {
	for _, installation := range []auth.Installation{auth.InstallationSaaS, auth.InstallationBYOC} {
		policy := readAccessPolicy(t, installation)
		undenied, err := FindUndeniedRoutes(newService(t, policy, policy), policy)
		if err != nil || len(undenied) != 0 {
			t.Errorf("%s: %v\n%s", installation, err, strings.Join(undenied, "\n"))
		}
	}
}

func TestFindUndeniedRoutesNamesEachRequestTheServiceLetsThrough(t *testing.T) {
	contract := readAccessPolicy(t, auth.InstallationSaaS)
	permissions := map[string]auth.Permission{}
	for _, pattern := range contract.ListPatterns() {
		if route, _ := contract.ReadRoute(pattern); route.Permission != "" {
			permissions[pattern] = route.Permission
		}
	}
	onlyScopes, err := auth.NewRoutePolicy(permissions, "GET /brand")
	if err != nil {
		t.Fatal(err)
	}
	undenied, err := FindUndeniedRoutes(newService(t, contract, onlyScopes), contract)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"GET /things: caller service:stranger reached the operation",
		"GET /things: a token without kumi_caller reached the operation",
		"POST /transfers: a token without DPoP reached the operation",
		"POST /apps: caller app reached the operation",
		"PUT /tenants/{tenant_id}: caller operator reached the operation",
		"POST /tenants/{tenant_id}/close: caller service:kanri reached the operation",
		"POST /tenants/{tenant_id}/close: a person with an old mfa reached the operation",
		"GET /brand: a token without kumi_caller reached the operation",
	} {
		if !slices.ContainsFunc(undenied, func(line string) bool { return strings.HasPrefix(line, want) }) {
			t.Errorf("missing %q", want)
		}
	}
	if t.Failed() {
		t.Log(strings.Join(undenied, "\n"))
	}
}

func TestFindUndeniedRoutesNamesARouteThatShouldNotExistInBYOC(t *testing.T) {
	saas, byoc := readAccessPolicy(t, auth.InstallationSaaS), readAccessPolicy(t, auth.InstallationBYOC)
	undenied, err := FindUndeniedRoutes(newService(t, saas, saas), byoc)
	if err != nil || !slices.ContainsFunc(undenied, func(line string) bool {
		return strings.HasPrefix(line, "PUT /tenants/{tenant_id}: caller operator answered 403")
	}) {
		t.Fatalf("undenied = %v, %v", undenied, err)
	}
}

func TestTheMatrixNeedsAContractWithCallers(t *testing.T) {
	legacy, err := auth.NewRoutePolicyFromOpenAPI([]byte(markedContract), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FindUndeniedRoutes(http.NotFoundHandler(), legacy); err == nil {
		t.Error("a legacy contract passed")
	}
	if err := CheckMatrixFile(filepath.Join(t.TempDir(), "matrix.csv"), legacy, true); err == nil {
		t.Error("the matrix of a legacy contract was written")
	}
}

func TestCheckMatrixFileNamesWhatChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.v1.access.csv")
	policy := readAccessPolicy(t, auth.InstallationSaaS)
	if err := CheckMatrixFile(path, policy, false); err == nil {
		t.Fatal("a missing file passed")
	}
	if err := CheckMatrixFile(path, policy, true); err != nil {
		t.Fatal(err)
	}
	if err := CheckMatrixFile(path, policy, false); err != nil {
		t.Fatal(err)
	}
	committed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	older := strings.Replace(string(committed), "GET /things,app,app:things:read,own,,\n", "GET /others,app,app:things:read,own,,\n", 1)
	if err = os.WriteFile(path, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	err = CheckMatrixFile(path, policy, false)
	if err == nil || !strings.Contains(err.Error(), "widened: GET /things: app may call it now") || !strings.Contains(err.Error(), "narrowed: GET /others: app may not call it any more") {
		t.Fatalf("got %v", err)
	}
}

func TestTheCallerOfATokenFollowsItsAuthMethods(t *testing.T) {
	for want, token := range map[auth.Caller]Token{
		auth.CallerApp:      {},
		auth.CallerPerson:   {AuthMethods: []string{"pwd"}},
		auth.CallerOperator: {AuthMethods: []string{"pwd"}, Caller: auth.CallerOperator},
		"":                  {Caller: NoCaller},
	} {
		token.TenantID = ids.NewV7()
		claims, err := NewVerifier().Verify(t.Context(), Default().SignToken(token))
		if err != nil || claims.Caller != want {
			t.Errorf("caller = %q, %v, want %q", claims.Caller, err, want)
		}
	}
}
