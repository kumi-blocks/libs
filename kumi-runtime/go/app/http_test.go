package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

const callerTraceID = "0af7651916cd43dd8448eb211c80319c"

func recordSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider, propagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() {
		otel.SetTracerProvider(provider)
		otel.SetTextMapPropagator(propagator)
	})
	return recorder
}

func TestACallThroughAServiceIsOneTraceWithoutTheQuery(t *testing.T) {
	recorder := recordSpans(t)
	var seen http.Header
	var query string
	product := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen, query = r.Header.Clone(), r.URL.RawQuery
	}))
	t.Cleanup(product.Close)
	client := &http.Client{Transport: NewTracedTransport(http.DefaultTransport)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/items/{id}", func(_ http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, product.URL+"/items?note=private", nil)
		if err != nil {
			t.Error(err)
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		_ = resp.Body.Close()
	})

	incoming := httptest.NewRequest(http.MethodGet, "/v1/items/7?note=private", nil)
	incoming.Header.Set("Traceparent", "00-"+callerTraceID+"-b7ad6b7169203331-01")
	incoming.Header.Set("Baggage", "note=private")
	instrumentHTTP("service", mux).ServeHTTP(httptest.NewRecorder(), incoming)

	if query != "note=private" {
		t.Errorf("the product received the query %q", query)
	}
	if !strings.Contains(seen.Get("Traceparent"), callerTraceID) || seen.Get("Baggage") != "" {
		t.Errorf("the product received %v, want the trace of the caller and no baggage", seen)
	}
	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want the client and the server ones", len(spans))
	}
	if spans[1].SpanKind() != trace.SpanKindServer || spans[1].Name() != "GET /v1/items/{id}" {
		t.Errorf("server span = %s %q", spans[1].SpanKind(), spans[1].Name())
	}
	for _, span := range spans {
		if span.SpanContext().TraceID().String() != callerTraceID {
			t.Errorf("%s is in the trace %s", span.Name(), span.SpanContext().TraceID())
		}
		for _, attribute := range span.Attributes() {
			if strings.Contains(attribute.Value.String(), "private") {
				t.Errorf("%s keeps %s = %s", span.Name(), attribute.Key, attribute.Value.String())
			}
		}
	}
}
