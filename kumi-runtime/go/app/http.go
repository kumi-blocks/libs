package app

import (
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
)

func instrumentHTTP(name string, handler http.Handler) http.Handler {
	return otelhttp.NewHandler(omitQueryFromServerSpan(handler), name,
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			if r.Pattern != "" {
				return r.Pattern
			}
			return r.Method
		}),
	)
}

// otelhttp has no option to leave the query out, so the last value of the attribute replaces the one it wrote.
func omitQueryFromServerSpan(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			trace.SpanFromContext(r.Context()).SetAttributes(semconv.URLQuery(""))
		}
		next.ServeHTTP(w, r)
	})
}

// NewTracedTransport opens a client span for each call and sends its traceparent, never the baggage, which is what the
// caller of this service wrote.
func NewTracedTransport(base http.RoundTripper) http.RoundTripper {
	return otelhttp.NewTransport(queryOmitter{base: base}, otelhttp.WithPropagators(propagation.TraceContext{}))
}

type queryOmitter struct{ base http.RoundTripper }

func (o queryOmitter) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.RawQuery != "" {
		address := *r.URL
		address.RawQuery, address.User = "", nil
		trace.SpanFromContext(r.Context()).SetAttributes(semconv.URLFull(address.String()))
	}
	return o.base.RoundTrip(r)
}
