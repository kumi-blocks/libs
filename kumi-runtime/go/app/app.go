package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kumi-blocks/libs/kumi-runtime/go/config"
	"github.com/kumi-blocks/libs/kumi-runtime/go/runmode"
	"github.com/kumi-blocks/libs/kumi-runtime/go/telemetry"
)

type Options struct {
	ServiceName  string
	Version      string
	LogOutput    io.Writer
	ContextAttrs telemetry.ContextAttrs
}

type ReadinessCheck func(ctx context.Context) error

type App struct {
	opts      Options
	cfg       config.Base
	logger    *slog.Logger
	shutdown  telemetry.Shutdown
	api       []Component
	workers   []Component
	checksMu  sync.Mutex
	checks    map[string]ReadinessCheck
	draining  atomic.Bool
	adminHTTP *httpServer
}

func New(ctx context.Context, opts Options) (*App, error) {
	if opts.ServiceName == "" {
		return nil, errors.New("app: ServiceName is required")
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.LogOutput == nil {
		opts.LogOutput = os.Stdout
	}
	cfg, err := config.Load[config.Base]()
	if err != nil {
		return nil, err
	}
	shutdown, err := telemetry.Setup(ctx, telemetry.Settings{
		ServiceName:    opts.ServiceName,
		ServiceVersion: opts.Version,
		Environment:    cfg.Environment,
		RunMode:        string(cfg.RunMode),
		Disabled:       cfg.OTelDisabled,
	})
	if err != nil {
		return nil, err
	}
	logger := telemetry.NewLogger(opts.LogOutput, opts.ServiceName, cfg.LogLevel, opts.ContextAttrs).
		With("service", opts.ServiceName, "version", opts.Version, "run_mode", string(cfg.RunMode))
	slog.SetDefault(logger)

	a := &App{opts: opts, cfg: cfg, logger: logger, shutdown: shutdown, checks: map[string]ReadinessCheck{}}
	a.adminHTTP = newHTTPServer("admin", cfg.AdminAddr, a.adminMux(), cfg.ShutdownTimeout)
	return a, nil
}

func (a *App) Config() config.Base { return a.cfg }

func (a *App) Logger() *slog.Logger { return a.logger }

func (a *App) RunMode() runmode.Mode { return a.cfg.RunMode }

func (a *App) AddAPI(components ...Component) { a.api = append(a.api, components...) }

func (a *App) AddWorker(components ...Component) { a.workers = append(a.workers, components...) }

func (a *App) AddHTTPAPI(name string, handler http.Handler) {
	a.AddAPI(newHTTPServer(name, a.cfg.HTTPAddr, a.InstrumentHTTP(handler), a.cfg.ShutdownTimeout))
}

// InstrumentHTTP is what AddHTTPAPI puts around its handler, for a service whose handler runs on a server that is not
// the App's: a server span that continues the caller's trace, and the HTTP metrics.
func (a *App) InstrumentHTTP(handler http.Handler) http.Handler {
	return instrumentHTTP(a.opts.ServiceName, handler)
}

func (a *App) AddReadinessCheck(name string, check ReadinessCheck) {
	a.checksMu.Lock()
	defer a.checksMu.Unlock()
	a.checks[name] = check
}

func (a *App) Run(ctx context.Context) error {
	signalCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	return a.run(signalCtx)
}

func (a *App) run(ctx context.Context) error {
	selected := a.selectComponents()
	if len(selected) == 0 {
		return fmt.Errorf("app: no components registered for RUN_MODE=%s", a.cfg.RunMode)
	}

	componentsCtx, cancelComponents := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelComponents()
	adminCtx, cancelAdmin := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelAdmin()

	adminDone := make(chan error, 1)
	go func() { adminDone <- a.adminHTTP.Run(adminCtx) }()

	failures := make(chan error, len(selected))
	var wg sync.WaitGroup
	for _, c := range selected {
		wg.Go(func() {
			if err := c.Run(componentsCtx); err != nil {
				failures <- fmt.Errorf("%s: %w", c.Name(), err)
			}
		})
	}
	a.logger.InfoContext(ctx, "app started", "components", componentNames(selected), "http_addr", a.cfg.HTTPAddr, "admin_addr", a.cfg.AdminAddr)

	var runErr error
	adminStopped := false
	select {
	case <-ctx.Done():
		a.logger.InfoContext(ctx, "shutdown requested", "drain_delay", a.cfg.DrainDelay.String())
	case runErr = <-failures:
		a.logger.ErrorContext(ctx, "component failed", "error", runErr)
	case err := <-adminDone:
		adminStopped = true
		runErr = fmt.Errorf("admin: %w", err)
	}

	a.draining.Store(true)
	if runErr == nil && a.cfg.DrainDelay > 0 {
		time.Sleep(a.cfg.DrainDelay)
	}
	cancelComponents()
	runErr = a.awaitComponents(&wg, failures, runErr)

	cancelAdmin()
	if !adminStopped {
		if err := <-adminDone; err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("admin: %w", err))
		}
	}
	return a.finish(runErr)
}

func (a *App) awaitComponents(wg *sync.WaitGroup, failures chan error, runErr error) error {
	stopped := make(chan struct{})
	go func() { wg.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(a.cfg.ShutdownTimeout):
		runErr = errors.Join(runErr, errors.New("app: shutdown timeout exceeded"))
	}
	close(failures)
	for err := range failures {
		if !errors.Is(runErr, err) {
			runErr = errors.Join(runErr, err)
		}
	}
	return runErr
}

func (a *App) finish(runErr error) error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), a.cfg.ShutdownTimeout)
	defer cancel()
	if err := a.shutdown(shutdownCtx); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("telemetry shutdown: %w", err))
	}
	if runErr != nil {
		a.logger.Error("app stopped with error", "error", runErr)
	} else {
		a.logger.Info("app stopped")
	}
	return runErr
}

func (a *App) selectComponents() []Component {
	var selected []Component
	if a.cfg.RunMode.RunsAPI() {
		selected = append(selected, a.api...)
	}
	if a.cfg.RunMode.RunsWorker() {
		selected = append(selected, a.workers...)
	}
	return selected
}

func (a *App) adminMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		a.writeJSON(w, r, http.StatusOK, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", a.handleReadiness)
	return mux
}

func (a *App) handleReadiness(w http.ResponseWriter, r *http.Request) {
	if a.draining.Load() {
		a.writeJSON(w, r, http.StatusServiceUnavailable, map[string]any{"status": "draining"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	a.checksMu.Lock()
	checks := make(map[string]ReadinessCheck, len(a.checks))
	for name, check := range a.checks {
		checks[name] = check
	}
	a.checksMu.Unlock()

	status, results := http.StatusOK, map[string]string{}
	for name, check := range checks {
		if err := check(ctx); err != nil {
			status = http.StatusServiceUnavailable
			results[name] = err.Error()
			continue
		}
		results[name] = "ok"
	}
	label := "ready"
	if status != http.StatusOK {
		label = "not_ready"
	}
	a.writeJSON(w, r, status, map[string]any{"status": label, "checks": results})
}

func (a *App) writeJSON(w http.ResponseWriter, r *http.Request, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		a.logger.WarnContext(r.Context(), "write admin response failed", "error", err)
	}
}

func componentNames(cs []Component) []string {
	names := make([]string, 0, len(cs))
	for _, c := range cs {
		names = append(names, c.Name())
	}
	return names
}
