package authtest

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/tenanttest"
)

func newResolver(t *testing.T, tenantID ids.UUID) tenancy.Resolver {
	t.Helper()
	fixture := tenanttest.NewFixture("kura", 0)
	fixture.AddTenant(tenancy.Tenant{ID: tenantID})
	gate, err := fixture.BuildGate()
	if err != nil {
		t.Fatal(err)
	}
	return gate
}

func TestABoundTokenPassesTheMoneyRouteAndABearerOneDoesNot(t *testing.T) {
	policy, err := auth.NewRoutePolicy(map[string]auth.Permission{"POST /kura/v1/transactions": "kura:transactions:write"}, "/kura/v1/")
	if err != nil {
		t.Fatal(err)
	}
	tenantID := ids.NewV7()
	mux := http.NewServeMux()
	mux.Handle("POST /kura/v1/transactions", auth.NewMiddleware(NewVerifier(), policy, newResolver(t, tenantID), slog.New(slog.DiscardHandler))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })))

	for name, c := range map[string]struct {
		authorize func(*http.Request)
		want      int
	}{
		"bound":  {func(r *http.Request) { SetBoundToken(r, tenantID, "kura:transactions:write") }, http.StatusCreated},
		"bearer": {func(r *http.Request) { SetToken(r, tenantID, "kura:transactions:write") }, http.StatusUnauthorized},
		"proof of another method": {func(r *http.Request) {
			r.Method = http.MethodGet
			SetBoundToken(r, tenantID, "kura:transactions:write")
			r.Method = http.MethodPost
		}, http.StatusUnauthorized},
	} {
		req := httptest.NewRequest(http.MethodPost, "/kura/v1/transactions", nil)
		c.authorize(req)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}

	server := httptest.NewServer(mux)
	defer server.Close()
	req, _ := http.NewRequest(http.MethodPost, server.URL+"/kura/v1/transactions", nil)
	SetBoundToken(req, tenantID, "kura:transactions:write")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("over the network: %d", resp.StatusCode)
	}
}
