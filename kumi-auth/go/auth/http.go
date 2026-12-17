package auth

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"go.opentelemetry.io/otel/trace"
)

type MiddlewareOption func(*middlewareSteps)

type middlewareSteps struct {
	rateLimit func(http.Handler) http.Handler
}

func WithRateLimit(step func(http.Handler) http.Handler) MiddlewareOption {
	return func(s *middlewareSteps) { s.rateLimit = step }
}

func NewMiddleware(verifier *Verifier, policy *RoutePolicy, resolver tenancy.Resolver, logger *slog.Logger, opts ...MiddlewareOption) func(http.Handler) http.Handler {
	steps := middlewareSteps{rateLimit: func(next http.Handler) http.Handler { return next }}
	for _, opt := range opts {
		opt(&steps)
	}
	resolveTenant := tenancy.NewMiddleware(resolver, ReadTID, logger)
	return func(next http.Handler) http.Handler {
		tenantScoped := resolveTenant(steps.rateLimit(next))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, err := authenticate(r, verifier)
			if err != nil {
				writeProblem(w, r, logger, err)
				return
			}
			ctx := WithClaims(r.Context(), claims)
			if err := policy.Authorize(ctx, r.Pattern); err != nil {
				writeProblem(w, r, logger, err)
				return
			}
			tenantScoped.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func authenticate(r *http.Request, verifier *Verifier) (Claims, error) {
	return verifier.VerifyAuthorization(r.Context(), r.Header.Get("Authorization"))
}

func readBearer(header string) (string, error) {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return "", errs.New(errs.Unauthenticated, "bearer token is required")
	}
	return strings.TrimSpace(token), nil
}

func writeProblem(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error) {
	ctx := r.Context()
	switch {
	case errs.HasCode(err, errs.Unavailable):
		logger.ErrorContext(ctx, "token verification unavailable", "error", err)
	case errs.HasCode(err, errs.InsufficientScope):
		logger.InfoContext(ctx, "request denied", "error", err, "route", r.Pattern)
	default:
		logger.InfoContext(ctx, "token rejected", "error", err)
	}
	traceID := ""
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		traceID = sc.TraceID().String()
	}
	switch {
	case errs.HasCode(err, errs.Unauthenticated):
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	case errs.HasCode(err, errs.InsufficientScope):
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
	}
	if werr := errs.WriteProblem(w, errs.ToProblem(err, r.URL.Path, traceID)); werr != nil {
		logger.WarnContext(ctx, "write problem response failed", "error", werr)
	}
}
