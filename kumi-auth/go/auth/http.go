package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"go.opentelemetry.io/otel/trace"
)

type MiddlewareOption func(*middlewareSteps)

type middlewareSteps struct {
	rateLimit      func(http.Handler) http.Handler
	proofs         *ProofVerifier
	accessRecorder AccessRecorder
}

func WithRateLimit(step func(http.Handler) http.Handler) MiddlewareOption {
	return func(s *middlewareSteps) { s.rateLimit = step }
}

// WithProofVerifier sets how the DPoP proofs are checked, in place of the Verifier's own; without either the
// middleware takes the default window and the Host of the request as the origin.
func WithProofVerifier(proofs *ProofVerifier) MiddlewareOption {
	return func(s *middlewareSteps) { s.proofs = proofs }
}

func NewMiddleware(verifier *Verifier, policy *RoutePolicy, resolver tenancy.Resolver, logger *slog.Logger, opts ...MiddlewareOption) func(http.Handler) http.Handler {
	steps := middlewareSteps{rateLimit: func(next http.Handler) http.Handler { return next }}
	for _, opt := range opts {
		opt(&steps)
	}
	if steps.proofs == nil {
		steps.proofs = verifier.proofs
	}
	if steps.proofs == nil {
		steps.proofs, _ = NewProofVerifier(ProofConfig{})
	}
	resolveTenant := tenancy.NewMiddleware(resolver, ReadTID, logger)
	return func(next http.Handler) http.Handler {
		tenantScoped := resolveTenant(steps.rateLimit(next))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, jkt, err := verifier.VerifyRequest(r, steps.proofs)
			if err != nil {
				writeProblem(w, r, logger, err)
				return
			}
			ctx := WithClientIP(withProvenKey(WithClaims(r.Context(), claims), jkt), verifier.readClientIP(r))
			if steps.accessRecorder != nil {
				serveAudited(w, r.WithContext(ctx), policy, claims, steps.accessRecorder, tenantScoped, logger)
				return
			}
			if err := policy.Authorize(ctx, r.Pattern); err != nil {
				writeProblem(w, r, logger, err)
				return
			}
			tenantScoped.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func serveAudited(w http.ResponseWriter, r *http.Request, policy *RoutePolicy, claims Claims, recorder AccessRecorder, next http.Handler, logger *slog.Logger) {
	ctx := r.Context()
	access := buildAccess(r, policy, claims)
	if err := policy.Authorize(ctx, r.Pattern); err != nil {
		writeProblem(w, r, logger, err)
		recordDenial(ctx, recorder, access, err)
		return
	}
	audited := &accessWriter{ResponseWriter: w}
	next.ServeHTTP(audited, r)
	access.Status = audited.readStatus()
	access.ErrorCode = audited.readErrorCode()
	recorder.RecordAccess(ctx, access)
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
		logger.InfoContext(ctx, "request denied", "error", err, "reason", string(ReadDenialReason(err)), "route", r.Pattern)
	default:
		logger.InfoContext(ctx, "token rejected", "error", err)
	}
	traceID := ""
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		traceID = sc.TraceID().String()
	}
	var answer *challenge
	switch {
	case errors.As(err, &answer):
		w.Header().Set("WWW-Authenticate", answer.readHeader())
	case errs.HasCode(err, errs.Unauthenticated):
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	case errs.HasCode(err, errs.InsufficientScope):
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
	}
	if werr := errs.WriteProblem(w, errs.ToProblem(err, r.URL.Path, traceID)); werr != nil {
		logger.WarnContext(ctx, "write problem response failed", "error", werr)
	}
}
