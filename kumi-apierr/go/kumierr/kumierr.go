// Package kumierr puts the Kumi error catalog (kumi-core errs.Definition) into a huma API: every error is an RFC 9457
// problem with its catalog code, and every operation documents, per status, the problem schema, the enum of the
// codes it can return and one example per code. The errors of the auth chain are documented on every operation.
package kumierr

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

const (
	// CodesExtension lists, on each operation, every code it can return; errgen -refs reads the same extension.
	CodesExtension = "x-kumi-error-codes"
	// CatalogExtension lists, on the document, every code of the service with status and title.
	CatalogExtension = "x-kumi-errors"

	metadataKey = "kumierr.declared"
)

// pendingChainCodes are added to DefaultChain as soon as the kumi-core catalog defines them (usage limit and licence,
// KUMI-0016 and KUMI-0017, are being added by kumi-ratelimit and kumi-license).
var pendingChainCodes = []errs.Code{"KUMI-0016", "KUMI-0017"}

// DefaultChain is what the kumi-auth chain and the runtime can answer on any route: token, tenant, scope, quota and
// the shared validation and availability errors.
func DefaultChain() []errs.Definition {
	chain := []errs.Definition{
		errs.ValidationFailed, errs.Unauthenticated, errs.TenantNotResolved, errs.InsufficientScope,
		errs.QuotaExceeded, errs.Internal, errs.Unavailable,
	}
	for _, code := range pendingChainCodes {
		if def, ok := errs.Lookup(code); ok {
			chain = append(chain, def)
		}
	}
	return chain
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
	chain []errs.Definition
}

type Option func(*settings)

// WithChain replaces DefaultChain, the errors documented on every operation.
func WithChain(defs ...errs.Definition) Option {
	return func(s *settings) { s.chain = defs }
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
	problemSchema := oapi.Components.Schemas.Schema(reflect.TypeFor[Problem](), true, "Problem")
	if oapi.Extensions == nil {
		oapi.Extensions = map[string]any{}
	}
	oapi.Extensions[CatalogExtension] = listCatalog(known)
	oapi.OnAddOperation = append(oapi.OnAddOperation, func(_ *huma.OpenAPI, op *huma.Operation) {
		declared, _ := op.Metadata[metadataKey].([]errs.Definition)
		for _, def := range declared {
			if _, ok := known[def.Code]; !ok {
				panic(fmt.Sprintf("kumierr: %s %s declares %s, which is not in the catalog given to Install", op.Method, op.Path, def.Code))
			}
		}
		documentOperation(op, problemSchema, append(slices.Clone(s.chain), declared...))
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

func exampleProblem(def errs.Definition) map[string]any {
	return map[string]any{
		"type": errs.TypeBaseURI + string(def.Code), "title": def.Title, "status": def.Status, "code": string(def.Code),
	}
}

// Problem is the RFC 9457 body every error has, the same as kumi-core errs.Problem.
type Problem struct {
	Type     string            `json:"type" doc:"URI of the error, https://kumi.dev/errors/<code>"`
	Title    string            `json:"title" doc:"Title of the catalog code; never decide by it"`
	Status   int               `json:"status" doc:"HTTP status"`
	Code     string            `json:"code" doc:"Catalog code, KUMI-NNNN or <PRODUCT>-NNNN: decide by it"`
	Detail   string            `json:"detail,omitempty" doc:"What happened in this request"`
	Instance string            `json:"instance,omitempty" doc:"Path of the request"`
	TraceID  string            `json:"trace_id,omitempty" doc:"Trace of the request"`
	Errors   []errs.FieldError `json:"errors,omitempty" doc:"Fields that failed validation"`
}

type problemError struct {
	Problem
}

func (p *problemError) Error() string             { return p.Code + ": " + p.Title }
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
	instance := ""
	if ctx != nil {
		instance = ctx.URL().Path
	}
	for _, err := range list {
		if kerr, ok := errs.As(err); ok {
			return &problemError{Problem: fromErrsProblem(errs.ToProblem(kerr, instance, ""))}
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
			fields = append(fields, errs.FieldError{Field: detail.Location, Code: errs.InvalidField.Code, Message: detail.Message})
		}
	}
	return &problemError{Problem: fromErrsProblem(errs.ToProblem(kerr.WithFields(fields...), instance, ""))}
}

func fromErrsProblem(p errs.Problem) Problem {
	return Problem{
		Type: p.Type, Title: p.Title, Status: p.Status, Code: string(p.Code), Detail: p.Detail,
		Instance: p.Instance, TraceID: p.TraceID, Errors: p.Errors,
	}
}
