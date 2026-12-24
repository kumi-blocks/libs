package apierr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel/trace"
)

var (
	errInsufficientFunds = errs.Define("KTEST-0001", "insufficient_funds", 422, 9, "Insufficient funds")
	errLedgerFrozen      = errs.Define("KTEST-0002", "ledger_frozen", 422, 9, "Ledger frozen")
	errNeverDocumented   = errs.Define("KTEST-0003", "never_documented", 409, 10, "Never documented")
	catalog              = []errs.Definition{errInsufficientFunds, errLedgerFrozen, errNeverDocumented, errs.NotFound}
)

type transferInput struct {
	Body struct {
		Amount int64  `json:"amount" minimum:"1"`
		Mode   string `json:"mode,omitempty" enum:"fail,crash,conflict"`
	}
}

type transferOutput struct {
	Body struct {
		Status string `json:"status"`
	}
}

func newTestAPI(t *testing.T) (*http.ServeMux, huma.API) {
	t.Helper()
	mux := http.NewServeMux()
	config := huma.DefaultConfig("Test", "1.0.0")
	config.DocsPath = ""
	config.CreateHooks = nil
	api := humago.New(mux, config)
	Install(api, catalog)
	huma.Register(api, Declare(huma.Operation{
		OperationID: "createTransfer",
		Method:      http.MethodPost,
		Path:        "/v1/transfers",
		Summary:     "Create a transfer",
		Security:    []map[string][]string{{"bearerAuth": {"kura:transfers:write"}}},
	}, errInsufficientFunds, errLedgerFrozen, errs.NotFound), func(_ context.Context, in *transferInput) (*transferOutput, error) {
		switch in.Body.Mode {
		case "fail":
			return nil, errs.New(errInsufficientFunds, "account a has 10, needs 20")
		case "crash":
			return nil, errors.New("database password is hunter2")
		case "conflict":
			return nil, errs.New(errs.Conflict, "undeclared")
		}
		out := &transferOutput{}
		out.Body.Status = "ok"
		return out, nil
	})
	return mux, api
}

func readSpec(t *testing.T, api huma.API) map[string]any {
	t.Helper()
	raw, err := json.Marshal(api.OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func dig(t *testing.T, v any, keys ...string) any {
	t.Helper()
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("at %q: not an object: %v", k, v)
		}
		v = m[k]
	}
	return v
}

func TestSpecDocumentsDeclaredAndChainErrorsPerStatus(t *testing.T) {
	_, api := newTestAPI(t)
	doc := readSpec(t, api)
	op := dig(t, doc, "paths", "/v1/transfers", "post")
	responses := dig(t, op, "responses").(map[string]any)
	if _, ok := responses["default"]; ok {
		t.Error("the generic default error response must be replaced by the catalog")
	}
	want := map[string][]any{
		"400": {"KUMI-0001"},
		"401": {"KUMI-0002", "KUMI-0013"},
		"403": {"KUMI-0003", "KUMI-0004"},
		"404": {"KUMI-0005"},
		"422": {"KTEST-0001", "KTEST-0002"},
		"429": {"KUMI-0012"},
		"500": {"KUMI-0014"},
		"503": {"KUMI-0015"},
	}
	for status, codes := range want {
		media := dig(t, responses, status, "content", errs.ProblemContentType)
		allOf := dig(t, media, "schema", "allOf").([]any)
		if ref := dig(t, allOf[0], "$ref"); ref != "#/components/schemas/Problem" {
			t.Errorf("%s: schema is not the Problem: %v", status, ref)
		}
		if got := dig(t, allOf[1], "properties", "code", "enum").([]any); !slices.Equal(got, codes) {
			t.Errorf("%s: enum %v, want %v", status, got, codes)
		}
		examples := dig(t, media, "examples").(map[string]any)
		for _, code := range codes {
			if dig(t, examples, code.(string), "value", "code") != code {
				t.Errorf("%s: no example for %s", status, code)
			}
		}
	}
	codes := dig(t, op, CodesExtension).([]any)
	if len(codes) != 11 || codes[0] != "KTEST-0001" {
		t.Errorf("%s = %v", CodesExtension, codes)
	}
	catalogExt := dig(t, doc, CatalogExtension).([]any)
	if dig(t, catalogExt[0], "code") != "KTEST-0001" || dig(t, catalogExt[0], "status") != float64(422) {
		t.Errorf("%s = %v", CatalogExtension, catalogExt)
	}
	if _, ok := dig(t, doc, "components", "schemas").(map[string]any)["ErrorModel"]; ok {
		t.Error("huma's ErrorModel must not be in the document")
	}
	if headers := dig(t, responses, "200", "headers"); headers != nil {
		t.Errorf("rate limit headers documented without WithRateLimitHeaders: %v", headers)
	}
}

func TestRateLimitHeadersAreDocumentedOnSuccessAndOn429(t *testing.T) {
	mux := http.NewServeMux()
	config := huma.DefaultConfig("Test", "1.0.0")
	config.DocsPath = ""
	api := humago.New(mux, config)
	Install(api, nil, WithRateLimitHeaders())
	huma.Register(api, huma.Operation{OperationID: "ping", Method: http.MethodGet, Path: "/v1/ping"},
		func(context.Context, *struct{}) (*transferOutput, error) { return &transferOutput{}, nil })
	responses := dig(t, readSpec(t, api), "paths", "/v1/ping", "get", "responses")
	for status, want := range map[string][]string{
		"200": {"RateLimit", "RateLimit-Policy"},
		"429": {"RateLimit", "RateLimit-Policy", "Retry-After"},
		"400": nil,
	} {
		headers, _ := dig(t, responses, status, "headers").(map[string]any)
		got := make([]string, 0, len(headers))
		for name := range headers {
			got = append(got, name)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) && (len(got) != 0 || want != nil) {
			t.Errorf("%s headers = %v, want %v", status, got, want)
		}
	}
}

func TestErrorsCarryTheTraceOfTheRequest(t *testing.T) {
	mux, _ := newTestAPI(t)
	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: spanID}))
	for _, body := range []string{`{"amount": 0}`, `{"amount": 5, "mode": "fail"}`} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/transfers", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(rec, req)
		var p errs.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.TraceID != traceID.String() {
			t.Errorf("%s: trace_id %q, %v: %s", body, p.TraceID, err, rec.Body)
		}
	}
}

func post(t *testing.T, h http.Handler, body string) (*httptest.ResponseRecorder, errs.Problem) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/transfers", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	var p errs.Problem
	if rec.Code >= 400 {
		if ct := rec.Header().Get("Content-Type"); ct != errs.ProblemContentType {
			t.Errorf("content type %q", ct)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatalf("problem body: %v: %s", err, rec.Body)
		}
	}
	return rec, p
}

func TestErrorsAreProblemsWithCatalogCodes(t *testing.T) {
	mux, _ := newTestAPI(t)
	if rec, _ := post(t, mux, `{"amount": 5}`); rec.Code != http.StatusOK {
		t.Fatalf("ok: status %d %s", rec.Code, rec.Body)
	}

	rec, p := post(t, mux, `{"amount": 5, "mode": "fail"}`)
	if rec.Code != 422 || p.Code != "KTEST-0001" || p.Detail != "account a has 10, needs 20" || p.Type != "https://kumi.dev/errors/KTEST-0001" || p.Instance != "/v1/transfers" {
		t.Errorf("catalog error: %d %+v", rec.Code, p)
	}

	rec, p = post(t, mux, `{"amount": 5, "mode": "crash"}`)
	if rec.Code != 500 || p.Code != "KUMI-0014" || strings.Contains(rec.Body.String(), "hunter2") {
		t.Errorf("unknown error must be KUMI-0014 without detail: %d %s", rec.Code, rec.Body)
	}
}

func TestValidationErrorsNameTheFields(t *testing.T) {
	mux, _ := newTestAPI(t)
	rec, p := post(t, mux, `{"amount": 0, "extra": true}`)
	if rec.Code != 400 || p.Code != "KUMI-0001" || len(p.Errors) < 2 {
		t.Fatalf("validation: %d %s", rec.Code, rec.Body)
	}
	for _, f := range p.Errors {
		if f.Code != errs.InvalidField.Code || f.Field == "" {
			t.Errorf("field error %+v", f)
		}
	}
}

func TestAMissingPropertyIsNamedByItsOwnField(t *testing.T) {
	mux, _ := newTestAPI(t)
	rec, p := post(t, mux, `{"mode": "fail"}`)
	if rec.Code != 400 || len(p.Errors) != 1 || p.Errors[0].Field != "body.amount" {
		t.Fatalf("missing amount: %d %s", rec.Code, rec.Body)
	}
	rec, p = post(t, mux, `{"amount": 0}`)
	if rec.Code != 400 || len(p.Errors) != 1 || p.Errors[0].Field != "body.amount" {
		t.Fatalf("invalid amount: %d %s", rec.Code, rec.Body)
	}
}

func TestDeclaringACodeOutsideTheCatalogPanics(t *testing.T) {
	_, api := newTestAPI(t)
	outside := errs.Definition{Code: "KTEST-0099", Name: "outside", Status: 400, Title: "Outside"}
	defer func() {
		if r := recover(); r == nil || !strings.Contains(r.(string), "KTEST-0099") {
			t.Errorf("recover() = %v", r)
		}
	}()
	huma.Register(api, Declare(huma.Operation{OperationID: "other", Method: http.MethodGet, Path: "/v1/other"}, outside),
		func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })
}

func TestRecorderFindsCodesARouteDoesNotDeclare(t *testing.T) {
	mux, api := newTestAPI(t)
	spec, err := api.OpenAPI().YAML()
	if err != nil {
		t.Fatal(err)
	}
	recorder := NewRecorder()
	h := recorder.Wrap(mux)
	post(t, h, `{"amount": 5, "mode": "fail"}`)
	post(t, h, `{"amount": 0}`)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nowhere", nil))
	undeclared, err := recorder.FindUndeclared(spec)
	if err != nil || len(undeclared) != 0 {
		t.Fatalf("declared codes reported: %v %v", undeclared, err)
	}
	post(t, h, `{"amount": 5, "mode": "conflict"}`)
	undeclared, err = recorder.FindUndeclared(spec)
	if err != nil || !slices.Equal(undeclared, []string{"POST /v1/transfers: KUMI-0006"}) {
		t.Errorf("undeclared = %v, %v", undeclared, err)
	}
}

func TestFindUndocumentedListsCatalogCodesNoRouteDeclares(t *testing.T) {
	_, api := newTestAPI(t)
	spec, err := api.OpenAPI().YAML()
	if err != nil {
		t.Fatal(err)
	}
	missing, err := FindUndocumented(spec, catalog...)
	if err != nil || !slices.Equal(missing, []errs.Code{"KTEST-0003"}) {
		t.Errorf("missing = %v, %v", missing, err)
	}
	if _, err := FindUndocumented([]byte("paths: [")); err == nil {
		t.Error("broken document must fail")
	}
}

func TestChainOptions(t *testing.T) {
	for _, def := range DefaultChain() {
		if def.Code == "" {
			t.Error("empty definition in the chain")
		}
	}
	mux := http.NewServeMux()
	config := huma.DefaultConfig("Test", "1.0.0")
	config.DocsPath = ""
	api := humago.New(mux, config)
	Install(api, nil, WithChain(errs.Unauthenticated))
	huma.Register(api, huma.Operation{OperationID: "ping", Method: http.MethodGet, Path: "/v1/ping"},
		func(context.Context, *struct{}) (*struct{}, error) { return nil, nil })
	op := readSpec(t, api)
	if codes := dig(t, op, "paths", "/v1/ping", "get", CodesExtension).([]any); !slices.Equal(codes, []any{"KUMI-0002"}) {
		t.Errorf("codes = %v", codes)
	}
}
