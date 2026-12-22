package ratelimit

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"go.opentelemetry.io/otel/trace"
)

type PolicyFunc func(ctx context.Context, tenant tenancy.Tenant) (Policy, bool)

func NewStaticPolicy(policy Policy) PolicyFunc {
	return func(context.Context, tenancy.Tenant) (Policy, bool) { return policy, policy.IsLimited() }
}

const (
	contractPlan         = "contract"
	maxRequestsPerSecond = 1_000_000
)

// NewContractPolicy takes the rate of the tenant's contract, and fallback when the contract sets none (ADR 04). A
// fraction rounds up, because a Policy counts whole requests and 0 would lift the limit.
func NewContractPolicy(fallback Policy) PolicyFunc {
	return func(_ context.Context, tenant tenancy.Tenant) (Policy, bool) {
		if tenant.Entitlement == nil || tenant.Entitlement.Rate == nil || tenant.Entitlement.Rate.RPS <= 0 {
			return fallback, fallback.IsLimited()
		}
		rate := tenant.Entitlement.Rate
		return Policy{
			Plan:              contractPlan,
			RequestsPerSecond: int64(min(math.Ceil(rate.RPS), maxRequestsPerSecond)),
			Burst:             int64(min(rate.Burst, maxRequestsPerSecond)),
		}, true
	}
}

func NewMiddleware(limiter IRateLimiter, product string, policies PolicyFunc, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			tenant, ok := tenancy.FromContext(ctx)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			policy, ok := policies(ctx, tenant)
			if !ok || !policy.IsLimited() {
				next.ServeHTTP(w, r)
				return
			}
			decision, err := limiter.Allow(ctx, Key{TenantID: tenant.ID, Product: product}, policy)
			if err != nil {
				logger.WarnContext(ctx, "rate limiter unavailable, request allowed", "error", err, "tenant_id", tenant.ID.String())
				next.ServeHTTP(w, r)
				return
			}
			writeHeaders(w.Header(), policy, decision)
			if !decision.Allowed {
				writeTooManyRequests(w, r, logger, tenant, decision)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeHeaders(h http.Header, policy Policy, decision Decision) {
	name := strconv.Quote(policy.Plan)
	h.Set("RateLimit-Policy", name+";q="+strconv.FormatInt(policy.RequestsPerSecond, 10)+";w=1;burst="+strconv.FormatInt(policy.readBurst(), 10))
	h.Set("RateLimit", name+";r="+strconv.FormatInt(decision.Remaining, 10)+";t="+strconv.FormatInt(toSeconds(decision.ResetAfter), 10))
}

func writeTooManyRequests(w http.ResponseWriter, r *http.Request, logger *slog.Logger, tenant tenancy.Tenant, decision Decision) {
	ctx := r.Context()
	logger.InfoContext(ctx, "rate limit exceeded", "tenant_id", tenant.ID.String(), "retry_after", decision.RetryAfter)
	w.Header().Set("Retry-After", strconv.FormatInt(max(toSeconds(decision.RetryAfter), 1), 10))
	traceID := ""
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		traceID = sc.TraceID().String()
	}
	err := errs.New(errs.QuotaExceeded, "rate limit of the plan exceeded")
	if werr := errs.WriteProblem(w, errs.ToProblem(err, r.URL.Path, traceID)); werr != nil {
		logger.WarnContext(ctx, "write problem response failed", "error", werr)
	}
}

func toSeconds(d time.Duration) int64 {
	return int64(math.Ceil(d.Seconds()))
}
