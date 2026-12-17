package tenancy

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.yaml.in/yaml/v3"
)

func loadSuite(t *testing.T, name string, out any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, out); err != nil {
		t.Fatal(err)
	}
}

// knownTenants resolves the tenants a suite lists, the way the registry admits them.
type knownTenants map[string]bool

func (k knownTenants) Resolve(_ context.Context, id ids.UUID) (Tenant, error) {
	if !k[id.String()] {
		return Tenant{}, errs.New(errs.TenantNotResolved, "unknown tenant")
	}
	return Tenant{ID: id}, nil
}

func buildKnownTenants(list []string) knownTenants {
	known := knownTenants{}
	for _, id := range list {
		known[id] = true
	}
	return known
}

type httpCase struct {
	Name    string            `yaml:"name"`
	TID     *string           `yaml:"tid"`
	Path    string            `yaml:"path"`
	Headers map[string]string `yaml:"headers"`
	Body    string            `yaml:"body"`
	Status  int               `yaml:"status"`
}

func runHTTPCase(t *testing.T, r Resolver, tc httpCase) {
	t.Helper()
	claim := func(context.Context) (string, bool) {
		if tc.TID == nil {
			return "", false
		}
		return *tc.TID, true
	}
	called, resolved := false, ""
	next := http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		called = true
		tenant, _ := FromContext(req.Context())
		resolved = tenant.ID.String()
	})
	handler := NewMiddleware(r, claim, slog.New(slog.DiscardHandler))(next)
	path := tc.Path
	if path == "" {
		path = "/v1/ping"
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(tc.Body))
	for k, v := range tc.Headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != tc.Status {
		t.Fatalf("status = %d, want %d, body %s", rec.Code, tc.Status, rec.Body)
	}
	if tc.Status == http.StatusOK {
		if !called || resolved != *tc.TID {
			t.Fatalf("called = %v, tenant = %q, want %q", called, resolved, *tc.TID)
		}
		return
	}
	if called {
		t.Fatal("next handler must not run")
	}
	var problem errs.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if ct := rec.Header().Get("Content-Type"); ct != errs.ProblemContentType {
		t.Errorf("content type = %q", ct)
	}
	if problem.Code != errs.TenantNotResolved.Code || problem.Instance != req.URL.Path {
		t.Errorf("problem = %+v", problem)
	}
}

func TestConformanceHTTP(t *testing.T) {
	var s struct {
		Tenants []string   `yaml:"tenants"`
		Cases   []httpCase `yaml:"cases"`
	}
	loadSuite(t, "http.yaml", &s)
	r := buildKnownTenants(s.Tenants)
	for _, tc := range s.Cases {
		t.Run(tc.Name, func(t *testing.T) { runHTTPCase(t, r, tc) })
	}
}

type eventCase struct {
	Name       string         `yaml:"name"`
	Extensions map[string]any `yaml:"extensions"`
	TenantID   string         `yaml:"tenant_id"`
	Resolvable bool           `yaml:"resolvable"`
}

func assertEventExtraction(t *testing.T, tc eventCase) {
	t.Helper()
	id, err := ExtractEventTenant(tc.Extensions)
	if tc.TenantID == "" {
		if !errs.HasCode(err, errs.TenantNotResolved) {
			t.Fatalf("got %s, %v", id, err)
		}
		return
	}
	if err != nil || id.String() != tc.TenantID {
		t.Fatalf("got %s, %v", id, err)
	}
}

func assertEventRestore(t *testing.T, r Resolver, tc eventCase) {
	t.Helper()
	ctx, err := RestoreEventContext(context.Background(), r, tc.Extensions)
	tenant, ok := FromContext(ctx)
	if !tc.Resolvable {
		if !errs.HasCode(err, errs.TenantNotResolved) || ok {
			t.Fatalf("got %+v, %v", tenant, err)
		}
		return
	}
	if err != nil || !ok || tenant.ID.String() != tc.TenantID {
		t.Fatalf("got %+v, %v", tenant, err)
	}
}

func TestConformanceEvents(t *testing.T) {
	var s struct {
		Extension string      `yaml:"extension"`
		Tenants   []string    `yaml:"tenants"`
		Cases     []eventCase `yaml:"cases"`
	}
	loadSuite(t, "events.yaml", &s)
	if s.Extension != EventTenantExtension {
		t.Fatalf("extension = %q", EventTenantExtension)
	}
	r := buildKnownTenants(s.Tenants)
	for _, tc := range s.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			assertEventExtraction(t, tc)
			assertEventRestore(t, r, tc)
		})
	}
}
