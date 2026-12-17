// Package apidocs serves the OpenAPI document a service carries in its binary and a Swagger UI for it, with every
// asset embedded: the page loads nothing from outside the service.
package apidocs

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed swaggerui web
var assets embed.FS

var indexTemplate = template.Must(template.ParseFS(assets, "web/index.html"))

const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

type settings struct {
	title    string
	tryItOut bool
	servers  []string
}

type Option func(*settings)

// WithTitle sets the page title; the default is "API reference".
func WithTitle(title string) Option {
	return func(s *settings) { s.title = title }
}

// WithTryItOut lets the page send requests to the API. It is off by default: the page only reads the contract.
func WithTryItOut(enabled bool) Option {
	return func(s *settings) { s.tryItOut = enabled }
}

// WithServers replaces the servers of the served document, for example with the path the edge serves the service
// under ("/ledger"), so the requests the page sends reach the service.
func WithServers(urls ...string) Option {
	return func(s *settings) { s.servers = urls }
}

type file struct {
	body        []byte
	contentType string
	etag        string
}

// Handler serves, relative to the path it is mounted on: the page ("" and "index.html"), the document
// ("openapi.json" and "openapi.yaml") and the Swagger UI assets. It answers only GET and HEAD.
type Handler struct {
	files map[string]file
}

// NewHandler checks that spec is an OpenAPI 3 document, in JSON or YAML, and builds the handler that serves it.
func NewHandler(spec []byte, opts ...Option) (*Handler, error) {
	s := settings{title: "API reference"}
	for _, opt := range opts {
		opt(&s)
	}
	doc, err := parseSpec(spec, s.servers)
	if err != nil {
		return nil, err
	}
	var index bytes.Buffer
	if err := indexTemplate.Execute(&index, map[string]any{"Title": s.title, "TryItOut": s.tryItOut}); err != nil {
		return nil, fmt.Errorf("apidocs: render the page: %w", err)
	}
	h := &Handler{files: map[string]file{}}
	h.addFile("index.html", index.Bytes(), "text/html; charset=utf-8")
	h.addFile("openapi.json", doc.json, "application/json")
	h.addFile("openapi.yaml", doc.yaml, "application/yaml")
	if err := h.addEmbedded("web/swagger-initializer.js", "swaggerui/swagger-ui-bundle.js", "swaggerui/swagger-ui.css", "swaggerui/favicon-32x32.png"); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *Handler) addFile(name string, body []byte, contentType string) {
	sum := sha256.Sum256(body)
	h.files[name] = file{body: body, contentType: contentType, etag: `"` + hex.EncodeToString(sum[:16]) + `"`}
}

func (h *Handler) addEmbedded(names ...string) error {
	for _, name := range names {
		body, err := fs.ReadFile(assets, name)
		if err != nil {
			return fmt.Errorf("apidocs: read embedded %s: %w", name, err)
		}
		contentType := mime.TypeByExtension(path.Ext(name))
		if path.Ext(name) == ".js" {
			contentType = "text/javascript; charset=utf-8"
		}
		h.addFile(path.Base(name), body, contentType)
	}
	return nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w.Header())
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	f, ok := h.files[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", f.contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", f.etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(f.body))
}

func setSecurityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
}

// Mount registers handler under prefix (for example "/v1/docs") on mux, for GET and HEAD. prefix without the
// trailing slash redirects to it with a relative Location, so the page still works when a proxy serves the service
// under another path (the edge serves "/ledger/v1/docs" as "/v1/docs"). Wrap handler before mounting it to protect
// the page; the mux pattern is "GET <prefix>/".
func Mount(mux *http.ServeMux, prefix string, handler http.Handler) error {
	if !strings.HasPrefix(prefix, "/") || strings.HasSuffix(prefix, "/") || len(prefix) < 2 {
		return errors.New("apidocs: prefix must start with / and must not end with /")
	}
	mux.Handle("GET "+prefix+"/", http.StripPrefix(prefix, handler))
	location := path.Base(prefix) + "/"
	mux.HandleFunc("GET "+prefix, func(w http.ResponseWriter, r *http.Request) {
		target := location
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusMovedPermanently)
	})
	return nil
}
