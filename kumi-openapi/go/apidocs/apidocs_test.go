package apidocs

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const yamlSpec = `openapi: 3.1.0
info:
  title: Ledger
  version: 1.0.0
servers:
  - url: https://api.kumi.dev
paths:
  /v1/ledgers:
    get:
      operationId: listLedgers
      security:
        - bearerAuth: ["ledger:ledgers:read"]
      responses:
        200:
          description: ok
`

func newTestServer(t *testing.T, spec string, opts ...Option) *httptest.Server {
	t.Helper()
	h, err := NewHandler([]byte(spec), opts...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	mux := http.NewServeMux()
	if err := Mount(mux, "/v1/docs", h); err != nil {
		t.Fatalf("Mount: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, string(body)
}

func TestServesThePageWithEmbeddedAssetsOnly(t *testing.T) {
	srv := newTestServer(t, yamlSpec, WithTitle("Kura <Ledger>"))
	resp, body := get(t, srv.URL+"/v1/docs/")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("page: status %d, content type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(body, "<title>Kura &lt;Ledger&gt;</title>") {
		t.Errorf("title is not escaped: %s", body)
	}
	if regexp.MustCompile(`(src|href)="(https?:)?//`).MatchString(body) {
		t.Errorf("page loads an external asset: %s", body)
	}
	if strings.Contains(body, "<script>") {
		t.Errorf("page has an inline script, which the CSP blocks: %s", body)
	}
	if !strings.Contains(body, `data-try-it-out="false"`) {
		t.Errorf("try it out must be off by default: %s", body)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'self'", "connect-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q lacks %q", csp, want)
		}
	}
	for _, asset := range []string{"swagger-ui-bundle.js", "swagger-ui.css", "swagger-initializer.js", "favicon-32x32.png"} {
		resp, body := get(t, srv.URL+"/v1/docs/"+asset)
		if resp.StatusCode != http.StatusOK || len(body) == 0 {
			t.Errorf("%s: status %d, %d bytes", asset, resp.StatusCode, len(body))
		}
	}
	_, initializer := get(t, srv.URL+"/v1/docs/swagger-initializer.js")
	if !strings.Contains(initializer, "validatorUrl: null") {
		t.Error("the initializer must turn off the external validator badge")
	}
}

func TestServesTheDocumentInBothFormats(t *testing.T) {
	srv := newTestServer(t, yamlSpec)
	resp, body := get(t, srv.URL+"/v1/docs/openapi.yaml")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/yaml" {
		t.Fatalf("yaml: status %d, content type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if body != strings.TrimSpace(yamlSpec) {
		t.Errorf("yaml must be served as given, got:\n%s", body)
	}
	resp, body = get(t, srv.URL+"/v1/docs/openapi.json")
	if resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("json content type %q", resp.Header.Get("Content-Type"))
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("json: %v", err)
	}
	responses := doc["paths"].(map[string]any)["/v1/ledgers"].(map[string]any)["get"].(map[string]any)["responses"].(map[string]any)
	if _, ok := responses["200"]; !ok {
		t.Errorf("unquoted response code was lost: %v", responses)
	}
}

func TestJSONInputIsServedAsGiven(t *testing.T) {
	spec := `{"openapi":"3.0.3","info":{"title":"x","version":"1"},"paths":{}}`
	srv := newTestServer(t, spec)
	if _, body := get(t, srv.URL+"/v1/docs/openapi.json"); body != spec {
		t.Errorf("json must be served as given, got %s", body)
	}
	_, body := get(t, srv.URL+"/v1/docs/openapi.yaml")
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(body), &doc); err != nil || doc["openapi"] != "3.0.3" {
		t.Errorf("yaml conversion: %v %v", err, doc)
	}
}

func TestWithServersReplacesTheServers(t *testing.T) {
	srv := newTestServer(t, yamlSpec, WithServers("/ledger"), WithTryItOut(true))
	_, body := get(t, srv.URL+"/v1/docs/openapi.json")
	var doc struct {
		Servers []struct{ URL string } `json:"servers"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Servers) != 1 || doc.Servers[0].URL != "/ledger" {
		t.Errorf("servers = %+v", doc.Servers)
	}
	_, yamlBody := get(t, srv.URL+"/v1/docs/openapi.yaml")
	if !strings.Contains(yamlBody, "url: /ledger") || strings.Contains(yamlBody, "api.kumi.dev") {
		t.Errorf("yaml servers not replaced:\n%s", yamlBody)
	}
	if _, page := get(t, srv.URL+"/v1/docs/"); !strings.Contains(page, `data-try-it-out="true"`) {
		t.Error("try it out was not turned on")
	}
}

func TestRedirectIsRelativeSoItWorksBehindAPrefix(t *testing.T) {
	srv := newTestServer(t, yamlSpec)
	resp, _ := get(t, srv.URL+"/v1/docs?x=1")
	if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != "docs/?x=1" {
		t.Errorf("redirect: status %d, location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, _ = get(t, srv.URL+"/v1/docs")
	if resp.Header.Get("Location") != "docs/" {
		t.Errorf("second redirect kept the earlier query: %q", resp.Header.Get("Location"))
	}
}

func TestUnknownPathsMethodsAndConditionalRequests(t *testing.T) {
	srv := newTestServer(t, yamlSpec)
	if resp, _ := get(t, srv.URL+"/v1/docs/web/index.html"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("embedded path outside the served files: status %d", resp.StatusCode)
	}
	resp, err := http.Post(srv.URL+"/v1/docs/openapi.json", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST: status %d", resp.StatusCode)
	}

	h, err := NewHandler([]byte(yamlSpec))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	traversal := httptest.NewRequest(http.MethodGet, "/", nil)
	traversal.URL.Path = "/../web/index.html"
	h.ServeHTTP(rec, traversal)
	if rec.Code != http.StatusNotFound {
		t.Errorf("traversal: status %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/openapi.json", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("DELETE: status %d, allow %q", rec.Code, rec.Header().Get("Allow"))
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	etag := rec.Header().Get("ETag")
	req := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if etag == "" || rec.Code != http.StatusNotModified {
		t.Errorf("conditional GET: etag %q, status %d", etag, rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("HEAD: status %d, %d bytes", rec.Code, rec.Body.Len())
	}
}

func TestNewHandlerRejectsWhatIsNotOpenAPI3(t *testing.T) {
	cases := map[string]string{
		"empty":      "  \n",
		"swagger 2":  "swagger: '2.0'\ninfo: {title: x, version: '1'}\n",
		"no version": "info: {title: x}\n",
		"list":       "- a\n- b\n",
		"broken":     "openapi: [3.0\n",
	}
	for name, spec := range cases {
		if _, err := NewHandler([]byte(spec)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestMountRejectsABadPrefix(t *testing.T) {
	h, err := NewHandler([]byte(yamlSpec))
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"", "/", "v1/docs", "/v1/docs/"} {
		if err := Mount(http.NewServeMux(), prefix, h); err == nil {
			t.Errorf("prefix %q: expected an error", prefix)
		}
	}
}

func TestMountedHandlerCanBeWrapped(t *testing.T) {
	h, err := NewHandler([]byte(yamlSpec))
	if err != nil {
		t.Fatal(err)
	}
	protect := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	mux := http.NewServeMux()
	if err := Mount(mux, "/v1/docs", protect(h)); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/docs/openapi.json", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("without token: status %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/docs/openapi.json", nil)
	req.Header.Set("Authorization", "Bearer x")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("with token: status %d", rec.Code)
	}
}
