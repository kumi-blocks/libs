package telemetry

import (
	"context"
	"io"
	"log/slog"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

type ContextAttrs func(context.Context) []slog.Attr

func NewLogger(out io.Writer, serviceName string, level slog.Leveler, extra ContextAttrs) *slog.Logger {
	stdout := slog.NewJSONHandler(out, &slog.HandlerOptions{Level: level})
	otlp := otelslog.NewHandler(serviceName, otelslog.WithLoggerProvider(otel.GetLoggerProvider()))
	return slog.New(slog.NewMultiHandler(
		&contextHandler{next: stdout, extra: extra, withTrace: true},
		&levelFilter{next: &contextHandler{next: otlp, extra: extra}, level: level},
	))
}

type contextHandler struct {
	next      slog.Handler
	extra     ContextAttrs
	withTrace bool
}

func (h *contextHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

func (h *contextHandler) Handle(ctx context.Context, r slog.Record) error {
	if h.withTrace {
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
		}
	}
	if h.extra != nil {
		r.AddAttrs(h.extra(ctx)...)
	}
	return h.next.Handle(ctx, r)
}

func (h *contextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &contextHandler{next: h.next.WithAttrs(attrs), extra: h.extra, withTrace: h.withTrace}
}

func (h *contextHandler) WithGroup(name string) slog.Handler {
	return &contextHandler{next: h.next.WithGroup(name), extra: h.extra, withTrace: h.withTrace}
}

type levelFilter struct {
	next  slog.Handler
	level slog.Leveler
}

func (f *levelFilter) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= f.level.Level() && f.next.Enabled(ctx, l)
}

func (f *levelFilter) Handle(ctx context.Context, r slog.Record) error { return f.next.Handle(ctx, r) }

func (f *levelFilter) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &levelFilter{next: f.next.WithAttrs(attrs), level: f.level}
}

func (f *levelFilter) WithGroup(name string) slog.Handler {
	return &levelFilter{next: f.next.WithGroup(name), level: f.level}
}
