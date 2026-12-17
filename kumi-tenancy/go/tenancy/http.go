package tenancy

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"go.opentelemetry.io/otel/trace"
)

type TIDFunc func(ctx context.Context) (string, bool)

func NewMiddleware(resolver Resolver, tid TIDFunc, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenant, err := resolveRequest(r.Context(), resolver, tid)
			if err != nil {
				writeProblem(w, r, logger, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithTenant(r.Context(), tenant)))
		})
	}
}

func resolveRequest(ctx context.Context, resolver Resolver, tid TIDFunc) (Tenant, error) {
	claim, ok := tid(ctx)
	if !ok {
		return Tenant{}, errs.New(errs.TenantNotResolved, "token has no tid claim")
	}
	return resolveClaim(ctx, resolver, claim)
}

func writeProblem(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	ctx := r.Context()
	if !errs.HasCode(err, errs.TenantNotResolved) {
		logger.ErrorContext(ctx, "resolve tenant failed", "error", err)
	}
	traceID := ""
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		traceID = sc.TraceID().String()
	}
	if werr := errs.WriteProblem(w, errs.ToProblem(err, r.URL.Path, traceID)); werr != nil {
		logger.WarnContext(ctx, "write problem response failed", "error", werr)
	}
}
