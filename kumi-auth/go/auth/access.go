package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

const maxProblemBytes = 4 << 10

// Access is one authenticated request as the audit trail sees it (ADR 23).
type Access struct {
	Route     RouteInfo
	Method    string
	Path      string
	Status    int
	ErrorCode string
	Claims    Claims
	ClientIP  string
	Write     bool
	// Denial is why the route refused the caller, empty when it did not (ADR 42).
	Denial DenialReason
	// TargetTenant is the tenant_id of the path on a route that acts on customers, as the caller sent it.
	TargetTenant string
}

const targetTenantParameter = "tenant_id"

// AccessRecorder decides whether an access goes to the audit trail and records it; it must not block the request.
type AccessRecorder interface {
	RecordAccess(ctx context.Context, a Access)
}

// WithAccessAudit hands every request with a verified token to the recorder once its final status is known,
// denials of the policy, the tenant gate and the rate limit included. A rejected token is not recorded: it names no
// tenant to record it in.
func WithAccessAudit(r AccessRecorder) MiddlewareOption {
	return func(s *middlewareSteps) { s.accessRecorder = r }
}

func buildAccess(r *http.Request, policy *RoutePolicy, claims Claims) Access {
	route, ok := policy.ReadRoute(r.Pattern)
	if !ok {
		route = RouteInfo{Pattern: r.Pattern}
	}
	target := ""
	if route.Tenant == ReachCustomers {
		target = r.PathValue(targetTenantParameter)
	}
	return Access{
		Route:        route,
		Method:       r.Method,
		Path:         r.URL.Path,
		Claims:       claims,
		ClientIP:     readClientIP(r),
		Write:        isWriteMethod(r.Method),
		TargetTenant: target,
	}
}

func recordDenial(ctx context.Context, recorder AccessRecorder, a Access, err error) {
	problem := errs.ToProblem(err, "", "")
	a.Status = problem.Status
	a.ErrorCode = string(problem.Code)
	a.Denial = ReadDenialReason(err)
	recorder.RecordAccess(ctx, a)
}

func isWriteMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// readClientIP takes the last X-Forwarded-For entry, the one the edge appended (ADR 01), else the peer address.
func readClientIP(r *http.Request) string {
	if forwarded := r.Header.Values("X-Forwarded-For"); len(forwarded) > 0 {
		last := forwarded[len(forwarded)-1]
		if i := strings.LastIndexByte(last, ','); i >= 0 {
			last = last[i+1:]
		}
		if ip := strings.TrimSpace(last); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// accessWriter keeps the status and the start of a problem body, to read its code, and passes everything through.
type accessWriter struct {
	http.ResponseWriter
	status  int
	problem bool
	body    bytes.Buffer
}

func (w *accessWriter) WriteHeader(status int) {
	if w.status == 0 && status >= http.StatusOK {
		w.status = status
		w.problem = strings.HasPrefix(w.Header().Get("Content-Type"), errs.ProblemContentType)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *accessWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.problem && w.body.Len() < maxProblemBytes {
		w.body.Write(b[:min(len(b), maxProblemBytes-w.body.Len())])
	}
	return w.ResponseWriter.Write(b)
}

func (w *accessWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *accessWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *accessWriter) readStatus() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *accessWriter) readErrorCode() string {
	if !w.problem {
		return ""
	}
	var problem struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.body.Bytes(), &problem); err != nil {
		return ""
	}
	return problem.Code
}
