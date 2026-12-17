package kumierr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.yaml.in/yaml/v3"
)

var specMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// readDeclaredCodes returns, per route pattern ("GET /v1/accounts"), the codes the document declares in CodesExtension.
func readDeclaredCodes(spec []byte) (map[string]map[string]bool, error) {
	var doc struct {
		Paths map[string]map[string]struct {
			Codes []string `yaml:"x-kumi-error-codes"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(spec, &doc); err != nil {
		return nil, fmt.Errorf("kumierr: read the OpenAPI document: %w", err)
	}
	declared := map[string]map[string]bool{}
	for path, item := range doc.Paths {
		for _, method := range specMethods {
			op, ok := item[method]
			if !ok {
				continue
			}
			codes := map[string]bool{}
			for _, code := range op.Codes {
				codes[code] = true
			}
			declared[strings.ToUpper(method)+" "+path] = codes
		}
	}
	return declared, nil
}

// FindUndocumented returns the catalog codes no operation of spec declares. A service test runs it with its whole
// catalog, so a code nobody documents fails CI.
func FindUndocumented(spec []byte, catalog ...errs.Definition) ([]errs.Code, error) {
	declared, err := readDeclaredCodes(spec)
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for _, codes := range declared {
		for code := range codes {
			used[code] = true
		}
	}
	var missing []errs.Code
	for _, def := range catalog {
		if !used[string(def.Code)] {
			missing = append(missing, def.Code)
		}
	}
	slices.Sort(missing)
	return missing, nil
}

// Recorder is a test middleware: it records the code of every problem a route answers, so a test can fail when a
// route returns a code its operation does not declare.
type Recorder struct {
	mu   sync.Mutex
	seen map[string]map[string]bool
}

func NewRecorder() *Recorder {
	return &Recorder{seen: map[string]map[string]bool{}}
}

// Wrap records the problems next answers. Wrap the ServeMux itself: r.Pattern is known only after it routes.
func (rec *Recorder) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture := &capturingWriter{ResponseWriter: w}
		next.ServeHTTP(capture, r)
		if !strings.HasPrefix(capture.Header().Get("Content-Type"), errs.ProblemContentType) {
			return
		}
		var body struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(io.LimitReader(&capture.body, 1<<20)).Decode(&body); err != nil || body.Code == "" {
			body.Code = "(problem without code)"
		}
		rec.mu.Lock()
		defer rec.mu.Unlock()
		if rec.seen[r.Pattern] == nil {
			rec.seen[r.Pattern] = map[string]bool{}
		}
		rec.seen[r.Pattern][body.Code] = true
	})
}

// FindUndeclared returns "<pattern>: <code>" for every code a route of spec answered without declaring it. Routes
// outside spec (the generic 404) are not checked.
func (rec *Recorder) FindUndeclared(spec []byte) ([]string, error) {
	declared, err := readDeclaredCodes(spec)
	if err != nil {
		return nil, err
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var out []string
	for pattern, codes := range rec.seen {
		allowed, ok := declared[pattern]
		if !ok {
			continue
		}
		for code := range codes {
			if !allowed[code] {
				out = append(out, pattern+": "+code)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

type capturingWriter struct {
	http.ResponseWriter
	body bytes.Buffer
}

func (w *capturingWriter) Write(b []byte) (int, error) {
	if strings.HasPrefix(w.Header().Get("Content-Type"), errs.ProblemContentType) {
		w.body.Write(b)
	}
	return w.ResponseWriter.Write(b)
}
