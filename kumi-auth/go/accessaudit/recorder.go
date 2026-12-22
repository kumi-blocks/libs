package accessaudit

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"strings"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const (
	// AccessMessage is the message of the access record; the kumi.audit attribute is what the log pipeline routes on.
	AccessMessage = "access"
	auditKind     = "access"
)

type RecorderConfig struct {
	Product string
	Source  PolicySource
	// Enabled reports whether the tenant has the audit trail on; for the others nothing is recorded, not even a denial
	// (ADR 41 section 4). It is called on every request and must answer from memory. Nil records for every tenant.
	Enabled func(tenantID ids.UUID) bool
	Logger  *slog.Logger
	Clock   clock.Clock
}

// Recorder is an auth.AccessRecorder: it writes one log record per access the tenant policy keeps. The trace of
// the request comes from ctx through the log bridge.
type Recorder struct {
	product string
	source  PolicySource
	enabled func(tenantID ids.UUID) bool
	handler slog.Handler
	clock   clock.Clock
	ids     *ids.Generator
}

var _ auth.AccessRecorder = (*Recorder)(nil)

func NewRecorder(cfg RecorderConfig) (*Recorder, error) {
	if cfg.Product == "" {
		return nil, errors.New("accessaudit: the product is required")
	}
	if cfg.Source == nil {
		cfg.Source = StaticSource{Policy: ReadsNone}
	}
	if cfg.Enabled == nil {
		cfg.Enabled = func(ids.UUID) bool { return true }
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.System()
	}
	return &Recorder{product: cfg.Product, source: cfg.Source, enabled: cfg.Enabled, handler: cfg.Logger.Handler(), clock: cfg.Clock, ids: ids.NewGenerator(cfg.Clock)}, nil
}

func (r *Recorder) RecordAccess(ctx context.Context, a auth.Access) {
	if !r.enabled(a.Claims.TenantID) || !ShouldRecord(a, r.source.ReadPolicy(a.Claims.TenantID)) || !r.handler.Enabled(ctx, slog.LevelInfo) {
		return
	}
	var pcs [1]uintptr
	runtime.Callers(2, pcs[:])
	record := slog.NewRecord(r.clock.Now(), slog.LevelInfo, AccessMessage, pcs[0])
	record.AddAttrs(r.buildAttrs(a)...)
	_ = r.handler.Handle(ctx, record)
}

// buildAttrs returns the attributes of the access record. Their keys are the contract with the log pipeline and
// Kiroku (ADR 23), OpenTelemetry semantic names among them. What the caller chooses is cleaned and bounded here, so
// every service writes a record the pipeline and the trail can keep. http.route is the pattern the request matched.
//
//nolint:sloglint // the dotted keys are the agreed record format, not free log keys
func (r *Recorder) buildAttrs(a auth.Access) []slog.Attr {
	attrs := []slog.Attr{
		slog.String("kumi.audit", auditKind),
		slog.String("kumi.access.id", r.ids.MustNewV7().String()),
		slog.String("kumi.product", r.product),
		slog.String("tid", a.Claims.TenantID.String()),
		slog.String("sub", cleanText(a.Claims.Subject, maxIDBytes)),
		slog.String("client_id", cleanText(a.Claims.ClientID, maxIDBytes)),
		slog.String("jti", cleanText(a.Claims.TokenID, maxIDBytes)),
		slog.String("route", a.Route.OperationID),
		slog.String("http.method", cleanText(a.Method, maxMethodBytes)),
		slog.String("url.path", cleanText(a.Path, maxPathBytes)),
		slog.Int("http.status", a.Status),
	}
	if route := readRoutePath(a.Route.Pattern); route != "" {
		attrs = append(attrs, slog.String("http.route", route))
	}
	if a.ErrorCode != "" {
		attrs = append(attrs, slog.String("error.code", cleanText(a.ErrorCode, maxShortBytes)))
	}
	if a.Claims.Caller != "" {
		attrs = append(attrs, slog.String("kumi.caller", cleanText(string(a.Claims.Caller), maxShortBytes)))
	}
	if a.Denial != "" {
		attrs = append(attrs, slog.String("kumi.access.denial", string(a.Denial)))
	}
	if a.TargetTenant != "" {
		attrs = append(attrs, slog.String("kumi.access.target_tenant", cleanText(a.TargetTenant, maxShortBytes)))
	}
	return append(attrs, slog.String("client.ip", cleanText(a.ClientIP, maxShortBytes)), slog.Bool("kumi.access.sensitive", a.Route.Sensitive))
}

// readRoutePath drops the method of a ServeMux pattern.
func readRoutePath(pattern string) string {
	if _, path, ok := strings.Cut(pattern, " "); ok {
		return path
	}
	return pattern
}
