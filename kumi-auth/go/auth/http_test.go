package auth

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

type fakeResolver struct{}

func (fakeResolver) Resolve(_ context.Context, id ids.UUID) (tenancy.Tenant, error) {
	if id != testTenant {
		return tenancy.Tenant{}, errs.New(errs.TenantNotResolved, "unknown tenant")
	}
	return tenancy.Tenant{ID: id, Resources: tenancy.Resources{Schema: "tenant_acme"}}, nil
}

func newTestServer(t *testing.T, signers ...testSigner) http.Handler {
	t.Helper()
	policy, err := NewRoutePolicy(map[string]Permission{
		"POST /v1/ledgers":                      "kura:ledgers:write",
		"GET /v1/transactions/{transaction_id}": "kura:transactions:read",
	}, "/v1/")
	if err != nil {
		t.Fatal(err)
	}
	authenticate := NewMiddleware(newTestVerifier(t, NewStaticKeySet(toJWKs(signers)...)), policy, fakeResolver{}, slog.New(slog.DiscardHandler))
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenant, err := tenancy.Require(r.Context())
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("X-Schema", tenant.Resources.Schema)
		w.WriteHeader(http.StatusNoContent)
	})
	mux := http.NewServeMux()
	mux.Handle("POST /v1/ledgers", authenticate(ok))
	mux.Handle("GET /v1/transactions/{transaction_id}", authenticate(ok))
	mux.Handle("DELETE /v1/transactions/{transaction_id}", authenticate(ok))
	mux.Handle("/v1/", authenticate(http.NotFoundHandler()))
	return mux
}

func TestMiddleware(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	other := newES256Signer(t, testKeyID(1))
	unknownTenant := buildWriterSpec()
	unknownTenant.tid = "01990000-0000-7000-8000-0000000000ff"
	server := newTestServer(t, signer)
	readOnly := defaultSpec()
	readOnly.scope = "kura:transactions:read"

	cases := []struct {
		name, method, path, authorization string
		status                            int
		code                              errs.Code
	}{
		{"valid", http.MethodPost, "/v1/ledgers", "Bearer " + signer.sign(t, buildWriterSpec()), http.StatusNoContent, ""},
		{"lowercase scheme", http.MethodGet, "/v1/transactions/1", "bearer " + signer.sign(t, readOnly), http.StatusNoContent, ""},
		{"no header", http.MethodPost, "/v1/ledgers", "", http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"basic scheme", http.MethodPost, "/v1/ledgers", "Basic abc", http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"empty bearer", http.MethodPost, "/v1/ledgers", "Bearer  ", http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"forged", http.MethodPost, "/v1/ledgers", "Bearer " + other.sign(t, buildWriterSpec()), http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"unsigned", http.MethodPost, "/v1/ledgers", "Bearer " + buildUnsignedToken(t, map[string]any{"alg": "none"}, "unsigned"), http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"missing scope", http.MethodPost, "/v1/ledgers", "Bearer " + signer.sign(t, readOnly), http.StatusForbidden, errs.InsufficientScope.Code},
		{"route without policy", http.MethodDelete, "/v1/transactions/1", "Bearer " + signer.sign(t, buildWriterSpec()), http.StatusForbidden, errs.InsufficientScope.Code},
		{"authenticated only", http.MethodGet, "/v1/nothing", "Bearer " + signer.sign(t, readOnly), http.StatusNotFound, ""},
		{"authenticated only without token", http.MethodGet, "/v1/nothing", "", http.StatusUnauthorized, errs.Unauthenticated.Code},
		{"unknown tenant", http.MethodPost, "/v1/ledgers", "Bearer " + signer.sign(t, unknownTenant), http.StatusUnauthorized, errs.TenantNotResolved.Code},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}
			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
			}
			if tc.code == "" {
				return
			}
			var problem errs.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
				t.Fatal(err)
			}
			if problem.Code != tc.code || rec.Header().Get("Content-Type") != errs.ProblemContentType {
				t.Fatalf("problem = %+v", problem)
			}
		})
	}
}

func TestMiddlewareAnswers503WhenKeysAreUnavailable(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	policy, err := NewRoutePolicy(map[string]Permission{"GET /x": "kura:x:read"})
	if err != nil {
		t.Fatal(err)
	}
	verifier := newTestVerifier(t, NewRemoteKeySet("http://127.0.0.1:1/jwks"))
	mux := http.NewServeMux()
	mux.Handle("GET /x", NewMiddleware(verifier, policy, fakeResolver{}, slog.New(slog.DiscardHandler))(http.NotFoundHandler()))
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Authorization", "Bearer "+signer.sign(t, buildWriterSpec()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
}

func TestMiddlewareRunsRateLimitAfterTokenScopeAndTenant(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	readOnly := defaultSpec()
	readOnly.scope = "kura:transactions:read"
	policy, err := NewRoutePolicy(map[string]Permission{"POST /v1/ledgers": "kura:ledgers:write"})
	if err != nil {
		t.Fatal(err)
	}
	var limited []string
	rateLimit := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenant, err := tenancy.Require(r.Context())
			if err != nil {
				t.Error("rate limit ran without a tenant")
			}
			limited = append(limited, tenant.ID.String())
			w.WriteHeader(http.StatusTooManyRequests)
		})
	}
	verifier := newTestVerifier(t, NewStaticKeySet(toJWKs([]testSigner{signer})...))
	mux := http.NewServeMux()
	mux.Handle("POST /v1/ledgers", NewMiddleware(verifier, policy, fakeResolver{}, slog.New(slog.DiscardHandler), WithRateLimit(rateLimit))(http.NotFoundHandler()))
	send := func(authorization string) int {
		req := httptest.NewRequest(http.MethodPost, "/v1/ledgers", nil)
		req.Header.Set("Authorization", authorization)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}

	codes := []int{send(""), send("Bearer " + signer.sign(t, readOnly)), send("Bearer " + signer.sign(t, buildWriterSpec()))}

	if codes[0] != http.StatusUnauthorized || codes[1] != http.StatusForbidden || codes[2] != http.StatusTooManyRequests {
		t.Fatalf("codes = %v", codes)
	}
	if len(limited) != 1 || limited[0] != testTenant.String() {
		t.Fatalf("rate limit saw %v, want only the authorized request", limited)
	}
}

func buildWriterSpec() tokenSpec {
	spec := defaultSpec()
	spec.scope = "kura:ledgers:write kura:transactions:read"
	return spec
}
