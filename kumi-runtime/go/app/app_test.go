package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
)

type fakeComponent struct {
	name    string
	started atomic.Bool
	stopped atomic.Bool
	failErr error
}

func (f *fakeComponent) Name() string { return f.name }

func (f *fakeComponent) Run(ctx context.Context) error {
	f.started.Store(true)
	if f.failErr != nil {
		return f.failErr
	}
	<-ctx.Done()
	f.stopped.Store(true)
	return nil
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func newTestApp(t *testing.T, mode string) (*App, string) {
	t.Helper()
	admin := freeAddr(t)
	t.Setenv("RUN_MODE", mode)
	t.Setenv("OTEL_SDK_DISABLED", "true")
	t.Setenv("ADMIN_ADDR", admin)
	t.Setenv("HTTP_ADDR", freeAddr(t))
	t.Setenv("SHUTDOWN_DRAIN_DELAY", "0s")
	t.Setenv("SHUTDOWN_TIMEOUT", "2s")
	a, err := New(context.Background(), Options{ServiceName: "test-svc", LogOutput: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	return a, admin
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRunModeSelectsComponents(t *testing.T) {
	cases := []struct {
		mode              string
		wantAPI, wantWork bool
	}{
		{"api", true, false},
		{"worker", false, true},
		{"all", true, true},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			a, _ := newTestApp(t, tc.mode)
			api, worker := &fakeComponent{name: "api"}, &fakeComponent{name: "worker"}
			a.AddAPI(api)
			a.AddWorker(worker)

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- a.run(ctx) }()
			if tc.wantAPI {
				waitFor(t, api.started.Load)
			}
			if tc.wantWork {
				waitFor(t, worker.started.Load)
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatalf("run: %v", err)
			}
			if api.started.Load() != tc.wantAPI || worker.started.Load() != tc.wantWork {
				t.Fatalf("api=%v worker=%v", api.started.Load(), worker.started.Load())
			}
			if tc.wantAPI && !api.stopped.Load() {
				t.Fatal("api component was not stopped gracefully")
			}
		})
	}
}

func TestRunFailsWithoutComponentsForMode(t *testing.T) {
	a, _ := newTestApp(t, "worker")
	a.AddAPI(&fakeComponent{name: "api"})
	if err := a.run(context.Background()); err == nil {
		t.Fatal("expected error when no component matches RUN_MODE")
	}
}

func TestComponentFailureStopsTheApp(t *testing.T) {
	a, _ := newTestApp(t, "all")
	boom := errors.New("boom")
	healthy := &fakeComponent{name: "healthy"}
	a.AddAPI(healthy)
	a.AddWorker(&fakeComponent{name: "broken", failErr: boom})
	err := a.run(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if !healthy.stopped.Load() {
		t.Fatal("healthy component should be stopped when another fails")
	}
}

func TestHealthAndReadinessEndpoints(t *testing.T) {
	a, admin := newTestApp(t, "api")
	a.AddAPI(&fakeComponent{name: "api"})
	var dbUp atomic.Bool
	a.AddReadinessCheck("postgres", func(context.Context) error {
		if !dbUp.Load() {
			return errors.New("connection refused")
		}
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.run(ctx) }()

	get := func(path string) (int, string) {
		resp, err := http.Get("http://" + admin + path)
		if err != nil {
			return 0, err.Error()
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	waitFor(t, func() bool { code, _ := get("/healthz"); return code == http.StatusOK })

	if code, body := get("/readyz"); code != http.StatusServiceUnavailable || !bytes.Contains([]byte(body), []byte("connection refused")) {
		t.Fatalf("readyz with db down = %d %s", code, body)
	}
	dbUp.Store(true)
	if code, _ := get("/readyz"); code != http.StatusOK {
		t.Fatalf("readyz with db up = %d", code)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestHTTPAPIServesAndShutsDownGracefully(t *testing.T) {
	a, _ := newTestApp(t, "api")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ping", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("pong")) })
	a.AddHTTPAPI("http-api", mux)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.run(ctx) }()

	url := "http://" + a.Config().HTTPAddr + "/v1/ping"
	waitFor(t, func() bool {
		resp, err := http.Get(url)
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return string(body) == "pong"
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if resp, err := http.Get(url); err == nil {
		_ = resp.Body.Close()
		t.Fatal("server should be closed after shutdown")
	}
}

func TestAnInstrumentedHandlerContinuesTheTraceOfTheCaller(t *testing.T) {
	a, _ := newTestApp(t, "api")
	const traceID = "0af7651916cd43dd8448eb211c80319c"
	var got string
	handler := a.InstrumentHTTP(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = trace.SpanContextFromContext(r.Context()).TraceID().String()
	}))
	req := httptest.NewRequest(http.MethodGet, "/v1/ping", nil)
	req.Header.Set("Traceparent", "00-"+traceID+"-b7ad6b7169203331-01")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if got != traceID {
		t.Fatalf("trace = %s, want %s", got, traceID)
	}
}

func TestAdminServerFailureStopsTheAppWithoutHanging(t *testing.T) {
	a, admin := newTestApp(t, "api")
	busy, err := net.Listen("tcp", admin)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	a.AddAPI(&fakeComponent{name: "api"})

	done := make(chan error, 1)
	go func() { done <- a.run(context.Background()) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected admin bind error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run hung after admin server failure")
	}
}
