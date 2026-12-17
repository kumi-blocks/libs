// Package apierr puts the Kumi error catalog (kumi-core errs.Definition) into a huma API: every error is an RFC 9457
// problem with its catalog code, and every operation documents, per status, the problem schema, the enum of the
// codes it can return and one example per code. The errors of the auth chain are documented on every operation.
package apierr

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/validation"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel/trace"
)

const (
	// CodesExtension lists, on each operation, every code it can return; errgen -refs reads the same extension.
	CodesExtension = "x-kumi-error-codes"
	// CatalogExtension lists, on the document, every code of the service with status and title.
	CatalogExtension = "x-kumi-errors"

	metadataKey = "apierr.declared"
)

// DefaultChain is what the kumi-auth chain and the runtime can answer on any route: token, tenant, module not
// contracted (kumi-tenancy), scope, quota and the shared validation and availability errors. Every entry is a
// kumi-core errs definition; this package defines no code of its own.
func DefaultChain() []errs.Definition {
	return []errs.Definition{
		errs.ValidationFailed, errs.Unauthenticated, errs.TenantNotResolved, errs.ModuleNotContracted, errs.InsufficientScope,
		errs.QuotaExceeded, errs.Internal, errs.Unavailable,
	}
}

// Declare records on op the catalog errors its handler can return. Install documents them when op is registered.
func Declare(op huma.Operation, defs ...errs.Definition) huma.Operation {
	if op.Metadata == nil {
		op.Metadata = map[string]any{}
	}
	declared, _ := op.Metadata[metadataKey].([]errs.Definition)
	op.Metadata[metadataKey] = append(slices.Clone(declared), defs...)
	return op
}

type settings struct {
	chain            []errs.Definition
	rateLimitHeaders bool
}

type Option func(*settings)

// WithChain replaces DefaultChain, the errors documented on every operation.
func WithChain(defs ...errs.Definition) Option {
	return func(s *settings) { s.chain = defs }
}

// WithRateLimitHeaders documents the headers of kumi-ratelimit: RateLimit and RateLimit-Policy on every success
// response, and Retry-After with both on the 429.
func WithRateLimitHeaders() Option {
	return func(s *settings) { s.rateLimitHeaders = true }
}

// Install must run before the first huma.Register. It makes huma answer every error as a problem with a catalog code,
// writes the catalog into the document and documents, on each registered operation, its declared errors plus the
// chain. Registering an operation that declares a code missing from the catalog panics.
func Install(api huma.API, catalog []errs.Definition, opts ...Option) {
	s := settings{chain: DefaultChain()}
	for _, opt := range opts {
		opt(&s)
	}
	known := map[errs.Code]errs.Definition{}
	for _, def := range append(slices.Clone(s.chain), catalog...) {
		known[def.Code] = def
	}

	huma.NewErrorWithContext = func(ctx huma.Context, status int, msg string, list ...error) huma.StatusError {
		return buildProblem(ctx, status, msg, list...)
	}
	huma.NewError = func(status int, msg string, list ...error) huma.StatusError {
		return buildProblem(nil, status, msg, list...)
	}

	oapi := api.OpenAPI()
	problemSchema := registerProblemSchema(oapi.Components.Schemas)
	if oapi.Extensions == nil {
		oapi.Extensions = map[string]any{}
	}
	oapi.Extensions[CatalogExtension] = listCatalog(known)
	oapi.OnAddOperation = append(oapi.OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		declared, _ := op.Metadata[metadataKey].([]errs.Definition)
		for _, def := range declared {
			if _, ok := known[def.Code]; !ok {
				panic(fmt.Sprintf("apierr: %s %s declares %s, which is not in the catalog given to Install", op.Method, op.Path, def.Code))
			}
		}
		documentOperation(op, problemSchema, append(slices.Clone(s.chain), declared...))
		if s.rateLimitHeaders {
			documentRateLimitHeaders(op)
		}
	})
}

func listCatalog(known map[errs.Code]errs.Definition) []map[string]any {
	defs := make([]errs.Definition, 0, len(known))
	for _, def := range known {
		defs = append(defs, def)
	}
	slices.SortFunc(defs, func(a, b errs.Definition) int { return strings.Compare(string(a.Code), string(b.Code)) })
	out := make([]map[string]any, 0, len(defs))
	for _, def := range defs {
		out = append(out, map[string]any{"code": string(def.Code), "name": def.Name, "status": def.Status, "title": def.Title})
	}
	return out
}

func documentOperation(op *huma.Operation, problemSchema *huma.Schema, defs []errs.Definition) {
	byStatus := map[int][]errs.Definition{}
	seen := map[errs.Code]bool{}
	var codes []string
	for _, def := range defs {
		if seen[def.Code] {
			continue
		}
		seen[def.Code] = true
		byStatus[def.Status] = append(byStatus[def.Status], def)
		codes = append(codes, string(def.Code))
	}
	slices.Sort(codes)
	if op.Responses == nil {
		op.Responses = map[string]*huma.Response{}
	}
	delete(op.Responses, "default")
	for status, group := range byStatus {
		slices.SortFunc(group, func(a, b errs.Definition) int { return strings.Compare(string(a.Code), string(b.Code)) })
		enum := make([]any, 0, len(group))
		examples := map[string]*huma.Example{}
		for _, def := range group {
			enum = append(enum, string(def.Code))
			examples[string(def.Code)] = &huma.Example{Summary: def.Title, Value: exampleProblem(def)}
		}
		op.Responses[strconv.Itoa(status)] = &huma.Response{
			Description: http.StatusText(status),
			Content: map[string]*huma.MediaType{errs.ProblemContentType: {
				Schema: &huma.Schema{AllOf: []*huma.Schema{
					problemSchema,
					{Type: huma.TypeObject, Properties: map[string]*huma.Schema{"code": {Type: huma.TypeString, Enum: enum}}},
				}},
				Examples: examples,
			}},
		}
	}
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	op.Extensions[CodesExtension] = codes
}

var rateLimitHeaders = map[string]string{
	"RateLimit":        "Remaining requests and seconds to the reset of the tenant's quota (IETF RateLimit header fields draft).",
	"RateLimit-Policy": "The tenant's quota (IETF RateLimit header fields draft).",
}

func documentRateLimitHeaders(op *huma.Operation) {
	for code, response := range op.Responses {
		limited := code == strconv.Itoa(http.StatusTooManyRequests)
		if !limited && !strings.HasPrefix(code, "2") {
			continue
		}
		if response.Headers == nil {
			response.Headers = map[string]*huma.Param{}
		}
		for name, description := range rateLimitHeaders {
			response.Headers[name] = &huma.Param{Description: description, Schema: &huma.Schema{Type: huma.TypeString}}
		}
		if limited {
			response.Headers["Retry-After"] = &huma.Param{Description: "Seconds to wait before retrying.", Schema: &huma.Schema{Type: huma.TypeInteger}}
		}
	}
}

func exampleProblem(def errs.Definition) map[string]any {
	return map[string]any{
		"type": errs.TypeBaseURI + string(def.Code), "title": def.Title, "status": def.Status, "code": string(def.Code),
	}
}

// problemDescriptions document the fields of kumi-core errs.Problem, the body every error has.
var problemDescriptions = map[string]string{
	"type":     "URI of the error, https://kumi.dev/errors/<code>",
	"title":    "Title of the catalog code; never decide by it",
	"status":   "HTTP status",
	"code":     "Catalog code, KUMI-NNNN or <PRODUCT>-NNNN: decide by it",
	"detail":   "What happened in this request",
	"instance": "Path of the request",
	"trace_id": "Trace of the request",
	"errors":   "Fields that failed validation",
}

func registerProblemSchema(registry huma.Registry) *huma.Schema {
	ref := registry.Schema(reflect.TypeFor[errs.Problem](), true, "Problem")
	if schema := registry.SchemaFromRef(ref.Ref); schema != nil {
		for name, description := range problemDescriptions {
			if property, ok := schema.Properties[name]; ok && property.Description == "" {
				property.Description = description
			}
		}
	}
	return ref
}

type problemError struct {
	errs.Problem
}

func (p *problemError) Error() string             { return string(p.Code) + ": " + p.Title }
func (p *problemError) GetStatus() int            { return p.Status }
func (p *problemError) ContentType(string) string { return errs.ProblemContentType }

var statusDefinitions = map[int]errs.Definition{
	http.StatusBadRequest:          errs.ValidationFailed,
	http.StatusUnprocessableEntity: errs.ValidationFailed,
	http.StatusUnauthorized:        errs.Unauthenticated,
	http.StatusForbidden:           errs.InsufficientScope,
	http.StatusNotFound:            errs.NotFound,
	http.StatusConflict:            errs.Conflict,
	http.StatusTooManyRequests:     errs.QuotaExceeded,
	http.StatusServiceUnavailable:  errs.Unavailable,
}

func buildProblem(ctx huma.Context, status int, msg string, list ...error) huma.StatusError {
	instance, traceID := "", ""
	if ctx != nil {
		instance = ctx.URL().Path
		if sc := trace.SpanContextFromContext(ctx.Context()); sc.HasTraceID() {
			traceID = sc.TraceID().String()
		}
	}
	for _, err := range list {
		if kerr, ok := errs.As(err); ok {
			return &problemError{Problem: errs.ToProblem(kerr, instance, traceID)}
		}
	}
	if status == 0 {
		return &problemError{}
	}
	def, ok := statusDefinitions[status]
	if !ok {
		def = errs.Internal
	}
	kerr := errs.New(def, "")
	if def.Status < http.StatusInternalServerError {
		kerr = errs.New(def, msg)
	}
	var fields []errs.FieldError
	for _, err := range list {
		var detail *huma.ErrorDetail
		if errors.As(err, &detail) {
			fields = append(fields, errs.FieldError{Field: locateField(detail), Code: errs.InvalidField.Code, Message: detail.Message})
		}
	}
	return &problemError{Problem: errs.ToProblem(kerr.WithFields(fields...), instance, traceID)}
}

// locateField names the missing property itself, as huma reports a required property on the object that lacks it.
func locateField(detail *huma.ErrorDetail) string {
	var property string
	if _, err := fmt.Sscanf(detail.Message, validation.MsgExpectedRequiredProperty, &property); err == nil && property != "" {
		return detail.Location + "." + property
	}
	return detail.Location
}
