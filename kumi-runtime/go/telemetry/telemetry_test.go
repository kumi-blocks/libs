package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
)

func TestSetupExportsTracesToOTLPEndpoint(t *testing.T) {
	var mu sync.Mutex
	paths := map[string]int{}
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)

	ctx := context.Background()
	shutdown, err := Setup(ctx, Settings{ServiceName: "test-svc", ServiceVersion: "v0", Environment: "test", RunMode: "all"})
	if err != nil {
		t.Fatal(err)
	}
	_, span := otel.Tracer("test").Start(ctx, "unit-span")
	span.End()
	NewLogger(&bytes.Buffer{}, "test-svc", slog.LevelInfo, nil).InfoContext(ctx, "hello")
	if err := shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, p := range []string{"/v1/traces", "/v1/logs", "/v1/metrics"} {
		if paths[p] == 0 {
			t.Errorf("no export received on %s (got %v)", p, paths)
		}
	}
}

func TestLoggerAddsTraceAndContextAttrs(t *testing.T) {
	ctx := context.Background()
	shutdown, err := Setup(ctx, Settings{ServiceName: "test-svc", Disabled: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = shutdown(ctx) }()

	type tenantKey struct{}
	var buf bytes.Buffer
	logger := NewLogger(&buf, "test-svc", slog.LevelInfo, func(ctx context.Context) []slog.Attr {
		if tid, ok := ctx.Value(tenantKey{}).(string); ok {
			return []slog.Attr{slog.String("tid", tid)}
		}
		return nil
	})

	recorderCtx, span := newRecordingTracer().Start(context.WithValue(ctx, tenantKey{}, "t-123"), "op")
	logger.InfoContext(recorderCtx, "hello")
	logger.DebugContext(recorderCtx, "filtered out")
	span.End()

	var line map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &line); err != nil {
		t.Fatalf("expected exactly one JSON line, got %q: %v", buf.String(), err)
	}
	if line["tid"] != "t-123" || line["trace_id"] == nil || line["span_id"] == nil {
		t.Fatalf("missing attrs: %v", line)
	}
}
