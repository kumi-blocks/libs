package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
)

type Component interface {
	Name() string
	Run(ctx context.Context) error
}

type httpServer struct {
	name            string
	server          *http.Server
	shutdownTimeout time.Duration
	listener        net.Listener
}

func newHTTPServer(name, addr string, handler http.Handler, shutdownTimeout time.Duration) *httpServer {
	return &httpServer{
		name:            name,
		shutdownTimeout: shutdownTimeout,
		server: &http.Server{
			Addr:              addr,
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		},
	}
}

func (s *httpServer) Name() string { return s.name }

func (s *httpServer) Run(ctx context.Context) error {
	listener := s.listener
	if listener == nil {
		var err error
		listener, err = net.Listen("tcp", s.server.Addr)
		if err != nil {
			return err
		}
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- s.server.Serve(listener) }()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.shutdownTimeout)
		defer cancel()
		return s.server.Shutdown(shutdownCtx)
	}
}

func instrumentHTTP(name string, handler http.Handler) http.Handler {
	return otelhttp.NewHandler(handler, name,
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			if r.Pattern != "" {
				return r.Pattern
			}
			return r.Method
		}),
	)
}

type pollingLoop struct {
	name     string
	interval time.Duration
	fn       func(context.Context) error
	logger   *slog.Logger
}

func NewPollingLoop(name string, interval time.Duration, logger *slog.Logger, fn func(context.Context) error) Component {
	return &pollingLoop{name: name, interval: interval, fn: fn, logger: logger.With("component", name)}
}

func (p *pollingLoop) Name() string { return p.name }

func (p *pollingLoop) Run(ctx context.Context) error {
	tracer := otel.Tracer("github.com/kumi-blocks/libs/kumi-runtime/go")
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			iterCtx, span := tracer.Start(ctx, p.name+".poll")
			if err := p.fn(iterCtx); err != nil {
				span.RecordError(err)
				p.logger.ErrorContext(iterCtx, "poll iteration failed", "error", err)
			}
			span.End()
		}
	}
}
