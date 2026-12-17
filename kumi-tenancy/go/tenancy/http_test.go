package tenancy

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.opentelemetry.io/otel/trace"
)

type failingResolver struct{ err error }

func (f failingResolver) Resolve(context.Context, ids.UUID) (Tenant, error) { return Tenant{}, f.err }

func serveWithResolver(ctx context.Context, r Resolver, logs *bytes.Buffer) *httptest.ResponseRecorder {
	claim := func(context.Context) (string, bool) { return tenantOne, true }
	handler := NewMiddleware(r, claim, slog.New(slog.NewTextHandler(logs, nil)))(http.NotFoundHandler())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/ping", nil))
	return rec
}

func TestMiddlewareHidesAndLogsResolverFailure(t *testing.T) {
	logs := &bytes.Buffer{}

	rec := serveWithResolver(context.Background(), failingResolver{err: errors.New("connection refused to 10.0.0.1")}, logs)

	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "10.0.0.1") {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(logs.String(), "resolve tenant failed") {
		t.Fatalf("logs = %q", logs)
	}
}

func TestMiddlewareKeepsResolverErrorCodeWithoutLogging(t *testing.T) {
	logs := &bytes.Buffer{}

	rec := serveWithResolver(context.Background(), failingResolver{err: errs.New(errs.TenantNotResolved, "unknown")}, logs)

	if rec.Code != http.StatusUnauthorized || logs.Len() != 0 {
		t.Fatalf("status = %d, logs %q", rec.Code, logs)
	}
}

func TestMiddlewareAddsTraceIDToProblem(t *testing.T) {
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{0xab, 1}, SpanID: trace.SpanID{1}})
	ctx := trace.ContextWithSpanContext(context.Background(), sc)

	rec := serveWithResolver(ctx, failingResolver{err: errs.New(errs.TenantNotResolved, "unknown")}, &bytes.Buffer{})

	if !strings.Contains(rec.Body.String(), `"trace_id":"ab010000000000000000000000000000"`) {
		t.Fatalf("body %s", rec.Body)
	}
}
