package telemetry

import (
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func newRecordingTracer() trace.Tracer {
	return sdktrace.NewTracerProvider().Tracer("test")
}
