package hashira

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
)

const testBlock = "kura"

var quiet = slog.New(slog.DiscardHandler)

type fakeHashira struct {
	t      *testing.T
	server *httptest.Server

	mu           sync.Mutex
	tenants      map[ids.UUID]tenantsrest.Tenant
	cacheControl string
	failWith     int
	rejectToken  string
	delay        time.Duration
	ifNoneMatch  []string
	tokens       []string
	calls        atomic.Int64
}

func newFakeHashira(t *testing.T) *fakeHashira {
	t.Helper()
	f := &fakeHashira{t: t, tenants: map[ids.UUID]tenantsrest.Tenant{}, cacheControl: "private, max-age=60"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/tenants/{tenant_id}/placements/{block}", f.servePlacement)
	mux.HandleFunc("GET /v1/tenants/{tenant_id}/entitlements", f.serveEntitlements)
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeHashira) servePlacement(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	f.mu.Lock()
	delay, failWith, rejectToken, cacheControl := f.delay, f.failWith, f.rejectToken, f.cacheControl
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.tokens = append(f.tokens, token)
	f.ifNoneMatch = append(f.ifNoneMatch, r.Header.Get("If-None-Match"))
	id, _ := ids.Parse(r.PathValue("tenant_id"))
	tenant, ok := f.tenants[id]
	f.mu.Unlock()
	time.Sleep(delay)
	if failWith != 0 {
		writeProblem(w, failWith)
		return
	}
	if rejectToken != "" && token == rejectToken {
		writeProblem(w, http.StatusUnauthorized)
		return
	}
	placement, hasBlock := tenant.Placements[r.PathValue("block")]
	if !ok || !hasBlock {
		writeProblem(w, http.StatusNotFound)
		return
	}
	etag := `"` + strconv.FormatInt(tenant.Version, 10) + `"`
	w.Header().Set("ETag", etag)
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	err := json.NewEncoder(w).Encode(tenantsrest.TenantPlacementView{
		TenantId: tenant.Id, Block: r.PathValue("block"), Contracted: slices.Contains(tenant.Entitlements.Modules, r.PathValue("block")), Provisioning: tenant.Provisioning, Status: tenant.Status, Mode: tenant.Mode, Placement: placement, Version: tenant.Version,
	})
	if err != nil {
		f.t.Errorf("encode placement: %v", err)
	}
}

func writeProblem(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"type":"about:blank","title":"x","status":` + strconv.Itoa(status) + `,"code":"HASHIRA-0000"}`))
}

func (f *fakeHashira) put(t tenantsrest.Tenant) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tenants[ids.UUID(t.Id)] = t
}

func (f *fakeHashira) update(fn func(*fakeHashira)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeHashira) readLastIfNoneMatch() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ifNoneMatch[len(f.ifNoneMatch)-1]
}

func newTenant(schema string, version int64, status tenantsrest.TenantStatus) tenantsrest.Tenant {
	database := "kumi"
	bucket := "kumi-" + schema
	return tenantsrest.Tenant{
		Id:           tenantsrest.Id(ids.NewV7()),
		Name:         schema,
		Mode:         tenantsrest.Shared,
		Status:       status,
		Version:      version,
		Entitlements: tenantsrest.Entitlements{Modules: []string{testBlock}},
		Placements: tenantsrest.TenantPlacements{
			testBlock: {Schema: schema, TopicPrefix: schema + ".", Database: &database, Bucket: &bucket},
		},
	}
}

func newTestConfig(url string) Config {
	return Config{URL: url, Block: testBlock, FailureThreshold: 2, OpenFor: 10 * time.Second}
}

type rotatingTokens struct {
	mu          sync.Mutex
	issued      int
	current     string
	invalidated int
	err         error
}

func (r *rotatingTokens) Token(context.Context) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return "", r.err
	}
	if r.current == "" {
		r.issued++
		r.current = "token-" + strconv.Itoa(r.issued)
	}
	return r.current, nil
}

func (r *rotatingTokens) Invalidate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.invalidated++
	r.current = ""
}

func newTestResolver(t *testing.T, f *fakeHashira, clk *clock.Fake, tokens TokenSource) *Resolver {
	t.Helper()
	if tokens == nil {
		tokens = StaticToken("operator")
	}
	r, err := NewResolver(newTestConfig(f.server.URL), tokens, WithClock(clk), WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	return r
}
