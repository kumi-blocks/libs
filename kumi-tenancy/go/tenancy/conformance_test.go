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

	"github.com/caarlos0/env/v11"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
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

func loadResolver(vars map[string]string) (*StaticResolver, Config, error) {
	environment := map[string]string{}
	for k, v := range vars {
		environment[k] = v
	}
	cfg, err := env.ParseAsWithOptions[Config](env.Options{Environment: environment})
	if err != nil {
		return nil, cfg, err
	}
	r, err := NewStaticResolver(cfg)
	return r, cfg, err
}

func writeTenantsFile(t *testing.T, vars map[string]string, content *string) map[string]string {
	t.Helper()
	if content == nil {
		return vars
	}
	path := filepath.Join(t.TempDir(), "tenants.yaml")
	if err := os.WriteFile(path, []byte(*content), 0o600); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{"TENANCY_TENANTS_FILE": path}
	for k, v := range vars {
		out[k] = v
	}
	return out
}

func TestConformanceSchemaNames(t *testing.T) {
	var s struct {
		Valid   []string `yaml:"valid"`
		Invalid []string `yaml:"invalid"`
	}
	loadSuite(t, "schema.yaml", &s)
	for _, name := range s.Valid {
		if err := ValidateSchema(name); err != nil {
			t.Errorf("%q should be valid: %v", name, err)
		}
	}
	for _, name := range s.Invalid {
		if err := ValidateSchema(name); err == nil {
			t.Errorf("%q should be invalid", name)
		}
	}
}

type tenantCase struct {
	ID     string `yaml:"id"`
	Schema string `yaml:"schema"`
}

type configCase struct {
	Name    string            `yaml:"name"`
	Env     map[string]string `yaml:"env"`
	File    *string           `yaml:"file"`
	Mode    Mode              `yaml:"mode"`
	Tenants []tenantCase      `yaml:"tenants"`
}

func assertValidConfig(t *testing.T, tc configCase) {
	t.Helper()
	r, cfg, err := loadResolver(writeTenantsFile(t, tc.Env, tc.File))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != tc.Mode {
		t.Fatalf("mode = %q, want %q", cfg.Mode, tc.Mode)
	}
	got := r.ListTenants()
	if len(got) != len(tc.Tenants) {
		t.Fatalf("tenants = %+v", got)
	}
	for i, want := range tc.Tenants {
		assertTenant(t, r, got[i], want)
	}
}

func assertTenant(t *testing.T, r Resolver, got Tenant, want tenantCase) {
	t.Helper()
	if got.ID.String() != want.ID || got.Resources.Schema != want.Schema {
		t.Errorf("tenant = %+v, want %+v", got, want)
	}
	resolved, err := r.Resolve(context.Background(), parseID(t, want.ID))
	if err != nil || resolved != got {
		t.Errorf("resolve %s = %+v, %v", want.ID, resolved, err)
	}
}

func TestConformanceConfig(t *testing.T) {
	var s struct {
		Valid   []configCase `yaml:"valid"`
		Invalid []configCase `yaml:"invalid"`
	}
	loadSuite(t, "config.yaml", &s)
	for _, tc := range s.Valid {
		t.Run(tc.Name, func(t *testing.T) { assertValidConfig(t, tc) })
	}
	for _, tc := range s.Invalid {
		t.Run(tc.Name, func(t *testing.T) {
			if _, _, err := loadResolver(writeTenantsFile(t, tc.Env, tc.File)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

type httpCase struct {
	Name    string            `yaml:"name"`
	Mode    string            `yaml:"mode"`
	TID     *string           `yaml:"tid"`
	Path    string            `yaml:"path"`
	Headers map[string]string `yaml:"headers"`
	Body    string            `yaml:"body"`
	Status  int               `yaml:"status"`
	Schema  string            `yaml:"schema"`
}

func runHTTPCase(t *testing.T, vars map[string]string, tc httpCase) {
	t.Helper()
	r, _, err := loadResolver(vars)
	if err != nil {
		t.Fatal(err)
	}
	claim := func(context.Context) (string, bool) {
		if tc.TID == nil {
			return "", false
		}
		return *tc.TID, true
	}
	called, schema := false, ""
	next := http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		called = true
		tenant, _ := FromContext(req.Context())
		schema = tenant.Resources.Schema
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
		if !called || schema != tc.Schema {
			t.Fatalf("called = %v, schema = %q, want %q", called, schema, tc.Schema)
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
		Modes map[string]map[string]string `yaml:"modes"`
		Cases []httpCase                   `yaml:"cases"`
	}
	loadSuite(t, "http.yaml", &s)
	for _, tc := range s.Cases {
		t.Run(tc.Name, func(t *testing.T) { runHTTPCase(t, s.Modes[tc.Mode], tc) })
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
		Tenants   string      `yaml:"tenants"`
		Cases     []eventCase `yaml:"cases"`
	}
	loadSuite(t, "events.yaml", &s)
	if s.Extension != EventTenantExtension {
		t.Fatalf("extension = %q", EventTenantExtension)
	}
	r, _, err := loadResolver(map[string]string{"TENANCY_TENANTS": s.Tenants})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range s.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			assertEventExtraction(t, tc)
			assertEventRestore(t, r, tc)
		})
	}
}
