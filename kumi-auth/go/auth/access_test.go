package auth

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

type fakeAccessRecorder struct {
	accesses []Access
}

func (f *fakeAccessRecorder) RecordAccess(_ context.Context, a Access) {
	f.accesses = append(f.accesses, a)
}

func newAuditedServer(t *testing.T, signer testSigner, recorder AccessRecorder) http.Handler {
	t.Helper()
	policy, err := NewRoutePolicyFromOpenAPI([]byte(`
paths:
  /v1/ledgers:
    post:
      operationId: createLedger
      security: [{bearerAuth: [kura:ledgers:write]}]
  /v1/transactions/{transaction_id}:
    get:
      operationId: getTransaction
      x-kumi-audit: sensitive
      security: [{bearerAuth: [kura:transactions:read]}]
  /v1/limited:
    get:
      operationId: getLimited
      security: [{bearerAuth: [kura:transactions:read]}]
  /v1/stream:
    get:
      operationId: getStream
      security: [{bearerAuth: [kura:transactions:read]}]
x-kumi-scopes:
  scopes:
    - {name: "kura:ledgers:write", callers: [person, app], tenant: own}
    - {name: "kura:transactions:read", callers: [person, app], tenant: own}
`), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	verifier := newTestVerifier(t, NewStaticKeySet(signer.toJWK()))
	rateLimit := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/limited" {
				writeProblem(w, r, slog.New(slog.DiscardHandler), errs.New(errs.QuotaExceeded, "slow down"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	authenticate := NewMiddleware(verifier, policy, fakeResolver{}, slog.New(slog.DiscardHandler), WithRateLimit(rateLimit), WithAccessAudit(recorder))
	mux := http.NewServeMux()
	mux.Handle("POST /v1/ledgers", authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})))
	mux.Handle("GET /v1/transactions/{transaction_id}", authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"1"}`))
	})))
	mux.Handle("GET /v1/limited", authenticate(http.NotFoundHandler()))
	mux.Handle("GET /v1/stream", authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("the audited writer must keep http.Flusher")
			return
		}
		_, _ = w.Write([]byte("data: 1\n\n"))
		flusher.Flush()
		if http.NewResponseController(w).Flush() != nil {
			t.Error("the response controller must reach the flusher")
		}
	})))
	return mux
}

func TestAccessAuditRecordsTheFinalStatusOfEveryVerifiedRequest(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	unknownTenant := buildWriterSpec()
	unknownTenant.tid = "01990000-0000-7000-8000-0000000000ff"
	reader := defaultSpec()
	reader.scope = "kura:transactions:read"
	reader.jti = "jti-1"

	cases := []struct {
		name, method, path string
		spec               *tokenSpec
		status             int
		code               errs.Code
		write, sensitive   bool
		route              string
	}{
		{"no token", http.MethodPost, "/v1/ledgers", nil, http.StatusUnauthorized, "", false, false, ""},
		{"write", http.MethodPost, "/v1/ledgers", new(buildWriterSpec()), http.StatusCreated, "", true, false, "createLedger"},
		{"missing scope", http.MethodPost, "/v1/ledgers", &reader, http.StatusForbidden, errs.InsufficientScope.Code, true, false, "createLedger"},
		{"tenant gate", http.MethodPost, "/v1/ledgers", &unknownTenant, http.StatusUnauthorized, errs.TenantNotResolved.Code, true, false, "createLedger"},
		{"sensitive read", http.MethodGet, "/v1/transactions/1", &reader, http.StatusOK, "", false, true, "getTransaction"},
		{"rate limited", http.MethodGet, "/v1/limited", &reader, http.StatusTooManyRequests, errs.QuotaExceeded.Code, false, false, "getLimited"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &fakeAccessRecorder{}
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.RemoteAddr = "10.0.0.9:5555"
			req.Header.Set("X-Forwarded-For", "1.1.1.1, 203.0.113.7")
			if tc.spec != nil {
				req.Header.Set("Authorization", "Bearer "+signer.sign(t, *tc.spec))
			}
			rec := httptest.NewRecorder()
			newAuditedServer(t, signer, recorder).ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
			}
			if tc.spec == nil {
				if len(recorder.accesses) != 0 {
					t.Fatalf("a rejected token was recorded: %+v", recorder.accesses)
				}
				return
			}
			if len(recorder.accesses) != 1 {
				t.Fatalf("accesses = %+v", recorder.accesses)
			}
			a := recorder.accesses[0]
			switch {
			case a.Status != tc.status, a.ErrorCode != string(tc.code), a.Write != tc.write:
				t.Fatalf("access = %+v", a)
			case a.Route.OperationID != tc.route, a.Route.Sensitive != tc.sensitive, a.Method != tc.method, a.Path != tc.path:
				t.Fatalf("route = %+v", a)
			case a.ClientIP != "203.0.113.7", a.Claims.Subject != "user-1":
				t.Fatalf("caller = %+v", a)
			}
		})
	}
}

func TestAccessAuditKeepsTheBodyAndTheFlusher(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	recorder := &fakeAccessRecorder{}
	server := newAuditedServer(t, signer, recorder)
	reader := defaultSpec()
	reader.scope = "kura:transactions:read"
	for path, body := range map[string]string{"/v1/transactions/1": `{"id":"1"}`, "/v1/stream": "data: 1\n\n"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+signer.sign(t, reader))
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != body {
			t.Fatalf("%s: status = %d, body = %q", path, rec.Code, rec.Body)
		}
	}
	if !recorderSawStream(recorder) {
		t.Fatalf("accesses = %+v", recorder.accesses)
	}
}

func recorderSawStream(r *fakeAccessRecorder) bool {
	for _, a := range r.accesses {
		if a.Route.OperationID == "getStream" && a.Status == http.StatusOK {
			return true
		}
	}
	return false
}

func TestAccessWriterReadsOnlyTheStartOfAProblem(t *testing.T) {
	rec := httptest.NewRecorder()
	w := &accessWriter{ResponseWriter: rec}
	w.Header().Set("Content-Type", errs.ProblemContentType)
	w.WriteHeader(http.StatusConflict)
	big := `{"code":"KUMI-0006","detail":"` + strings.Repeat("x", 2*maxProblemBytes) + `"}`
	if _, err := w.Write([]byte(big)); err != nil {
		t.Fatal(err)
	}
	if rec.Body.String() != big || w.body.Len() != maxProblemBytes {
		t.Fatalf("client got %d bytes, buffered %d", rec.Body.Len(), w.body.Len())
	}
	if w.readStatus() != http.StatusConflict || w.readErrorCode() != "" {
		t.Fatalf("status = %d, code = %q", w.readStatus(), w.readErrorCode())
	}
}

func TestWithoutTrustedProxiesTheClientIPIsTheConnection(t *testing.T) {
	cases := map[string]struct {
		remote    string
		forwarded []string
		want      string
	}{
		"peer":              {"10.0.0.1:443", nil, "10.0.0.1"},
		"peer without port": {"10.0.0.1", nil, "10.0.0.1"},
		"no trusted proxy":  {"10.0.0.1:443", []string{"1.1.1.1", "2.2.2.2"}, "10.0.0.1"},
	}
	for name, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = tc.remote
		for _, v := range tc.forwarded {
			req.Header.Add("X-Forwarded-For", v)
		}
		if got := (&Verifier{}).readClientIP(req); got != tc.want {
			t.Errorf("%s: ip = %q", name, got)
		}
	}
}
