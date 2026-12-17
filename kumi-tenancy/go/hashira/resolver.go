package hashira

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"golang.org/x/sync/singleflight"
)

var _ tenancy.Resolver = (*Resolver)(nil)

var errUnexpectedStatus = errors.New("hashira: unexpected response")

// Resolver finds where a tenant lives for one block by asking Hashira, keeping answers in memory
// for the Cache-Control max-age and revalidating them with If-None-Match. When Hashira fails, the
// breaker opens and cached answers keep being served; unknown tenants fail fast with 503.
type Resolver struct {
	cfg     Config
	client  tenantsrest.ClientWithResponsesInterface
	tokens  TokenSource
	clock   clock.Clock
	logger  *slog.Logger
	breaker *breaker
	flights singleflight.Group

	mu      sync.RWMutex
	entries map[ids.UUID]entry
}

type Option func(*resolverOptions)

type resolverOptions struct {
	clock  clock.Clock
	logger *slog.Logger
	doer   tenantsrest.HttpRequestDoer
}

func WithClock(clk clock.Clock) Option {
	return func(o *resolverOptions) { o.clock = clk }
}

func WithLogger(logger *slog.Logger) Option {
	return func(o *resolverOptions) { o.logger = logger }
}

func WithHTTPClient(doer tenantsrest.HttpRequestDoer) Option {
	return func(o *resolverOptions) { o.doer = doer }
}

func NewResolver(cfg Config, tokens TokenSource, opts ...Option) (*Resolver, error) {
	cfg.applyDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if tokens == nil {
		return nil, errors.New("hashira: a token source is required")
	}
	o := resolverOptions{clock: clock.System(), logger: slog.Default()}
	for _, opt := range opts {
		opt(&o)
	}
	if o.doer == nil {
		o.doer = &http.Client{Timeout: cfg.Timeout}
	}
	r := &Resolver{cfg: cfg, tokens: tokens, clock: o.clock, logger: o.logger.With("component", "hashira-resolver"), entries: map[ids.UUID]entry{}}
	client, err := tenantsrest.NewClientWithResponses(cfg.URL, tenantsrest.WithHTTPClient(o.doer), tenantsrest.WithRequestEditorFn(r.authorize))
	if err != nil {
		return nil, fmt.Errorf("hashira: build client: %w", err)
	}
	r.client = client
	r.breaker = newBreaker(cfg.FailureThreshold, cfg.OpenFor, o.clock, r.logBreakerChange)
	return r, nil
}

func (r *Resolver) Resolve(ctx context.Context, id ids.UUID) (tenancy.Tenant, error) {
	if cached, ok := r.lookup(id); ok && cached.isFresh(r.clock.Now()) {
		return cached.toResult()
	}
	result, err, _ := r.flights.Do(id.String(), func() (any, error) {
		return r.refresh(context.WithoutCancel(ctx), id)
	})
	if err != nil {
		return tenancy.Tenant{}, err
	}
	return result.(entry).toResult()
}

func (r *Resolver) Invalidate(id ids.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		e.expiresAt = time.Time{}
		r.entries[id] = e
	}
}

func (r *Resolver) InvalidateAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, e := range r.entries {
		e.expiresAt = time.Time{}
		r.entries[id] = e
	}
}

// ApplyTenant takes a tenant from a hashira.tenant.* event. The entry stays stale, so the next
// Resolve revalidates it, but it is what is served while the breaker is open.
func (r *Resolver) ApplyTenant(t tenantsrest.Tenant) {
	id := ids.UUID(t.Id)
	e := r.buildEntry(id, t.Status, t.Version, `"`+strconv.FormatInt(t.Version, 10)+`"`, time.Time{})
	e.notContracted = t.Entitlements.Modules != nil && !slices.Contains(t.Entitlements.Modules, r.cfg.Block)
	e.provisioning = t.Provisioning.Status
	if placement, ok := t.Placements[r.cfg.Block]; ok {
		e = e.withPlacement(placement)
	} else {
		e.found = false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if current, ok := r.entries[id]; ok && current.found && current.version > e.version {
		return
	}
	r.entries[id] = e
}

func (r *Resolver) lookup(id ids.UUID) (entry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[id]
	return e, ok
}

func (r *Resolver) refresh(ctx context.Context, id ids.UUID) (entry, error) {
	cached, hasCached := r.lookup(id)
	if !r.breaker.allow() {
		if hasCached {
			return cached, nil
		}
		return entry{}, errs.New(errs.Unavailable, "tenant registry unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	fetched, err := r.fetch(ctx, id, cached.etag)
	if err != nil {
		r.breaker.recordFailure()
		r.logger.WarnContext(ctx, "tenant placement lookup failed", "tenant_id", id.String(), "block", r.cfg.Block, "serving_cached", hasCached, "error", err)
		if hasCached {
			return cached, nil
		}
		return entry{}, errs.Wrap(errs.Unavailable, err, "tenant registry unavailable")
	}
	r.breaker.recordSuccess()
	return r.store(id, fetched), nil
}

func (r *Resolver) store(id ids.UUID, fetched fetchResult) entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, ok := r.entries[id]
	if fetched.notModified {
		if ok && current.etag == fetched.entry.etag {
			current.expiresAt = fetched.entry.expiresAt
			r.entries[id] = current
			return current
		}
		return current
	}
	if ok && current.found && fetched.entry.found && current.version > fetched.entry.version {
		return current
	}
	r.entries[id] = fetched.entry
	return fetched.entry
}

type fetchResult struct {
	entry       entry
	notModified bool
}

func (r *Resolver) fetch(ctx context.Context, id ids.UUID, etag string) (fetchResult, error) {
	resp, err := r.requestPlacement(ctx, id, etag)
	if err == nil && resp.StatusCode() == http.StatusUnauthorized {
		r.tokens.Invalidate()
		resp, err = r.requestPlacement(ctx, id, etag)
	}
	if err != nil {
		return fetchResult{}, err
	}
	now := r.clock.Now()
	switch resp.StatusCode() {
	case http.StatusOK:
		if resp.JSON200 == nil {
			return fetchResult{}, fmt.Errorf("%w: 200 without a placement body", errUnexpectedStatus)
		}
		return fetchResult{entry: r.buildViewEntry(id, *resp.JSON200, resp.HTTPResponse.Header, now)}, nil
	case http.StatusNotModified:
		if etag == "" {
			return fetchResult{}, fmt.Errorf("%w: 304 without If-None-Match", errUnexpectedStatus)
		}
		e := entry{etag: etag, expiresAt: now.Add(r.readTTL(resp.HTTPResponse.Header))}
		return fetchResult{entry: e, notModified: true}, nil
	case http.StatusNotFound:
		return fetchResult{entry: entry{expiresAt: now.Add(r.cfg.NegativeTTL)}}, nil
	default:
		return fetchResult{}, fmt.Errorf("%w: status %d", errUnexpectedStatus, resp.StatusCode())
	}
}

func (r *Resolver) requestPlacement(ctx context.Context, id ids.UUID, etag string) (*tenantsrest.GetTenantPlacementResponse, error) {
	params := &tenantsrest.GetTenantPlacementParams{}
	if etag != "" {
		params.IfNoneMatch = &etag
	}
	return r.client.GetTenantPlacementWithResponse(ctx, tenantsrest.TenantId(id), r.cfg.Block, params)
}

func (r *Resolver) authorize(ctx context.Context, req *http.Request) error {
	token, err := r.tokens.Token(ctx)
	if err != nil {
		return fmt.Errorf("hashira: operator token: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

func (r *Resolver) buildViewEntry(id ids.UUID, view tenantsrest.TenantPlacementView, header http.Header, now time.Time) entry {
	e := r.buildEntry(id, view.Status, view.Version, header.Get("ETag"), now.Add(r.readTTL(header)))
	e.notContracted = !view.Contracted
	e.provisioning = view.Provisioning.Status
	if ids.UUID(view.TenantId) != id || view.Block != r.cfg.Block {
		e.problem = errs.Newf(errs.Internal, "tenant registry answered tenant %s block %q", ids.UUID(view.TenantId), view.Block)
		return e
	}
	return e.withPlacement(view.Placement)
}

func (r *Resolver) buildEntry(id ids.UUID, status tenantsrest.TenantStatus, version int64, etag string, expiresAt time.Time) entry {
	return entry{
		tenant:    tenancy.Tenant{ID: id},
		found:     true,
		suspended: status != tenantsrest.Active,
		version:   version,
		etag:      etag,
		expiresAt: expiresAt,
	}
}

func (r *Resolver) readTTL(header http.Header) time.Duration {
	return readTTL(header, r.cfg.DefaultTTL)
}

func readTTL(header http.Header, defaultTTL time.Duration) time.Duration {
	for directive := range strings.SplitSeq(header.Get("Cache-Control"), ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(strings.ToLower(directive)), "=")
		switch name {
		case "no-store", "no-cache":
			return 0
		case "max-age":
			if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
				return time.Duration(seconds) * time.Second
			}
		}
	}
	return defaultTTL
}

func (r *Resolver) logBreakerChange(from, to breakerState) {
	r.logger.Warn("tenant registry breaker changed", "from", from.String(), "to", to.String(), "block", r.cfg.Block)
}

type entry struct {
	tenant        tenancy.Tenant
	found         bool
	suspended     bool
	notContracted bool
	provisioning  tenantsrest.TenantProvisioningStatus
	problem       error
	version       int64
	etag          string
	expiresAt     time.Time
}

func (e entry) isFresh(now time.Time) bool { return now.Before(e.expiresAt) }

func (e entry) withPlacement(p tenantsrest.BlockPlacement) entry {
	if err := tenancy.ValidateSchema(p.Schema); err != nil {
		e.problem = errs.Wrap(errs.Internal, err, "tenant registry returned an invalid schema")
		return e
	}
	e.tenant.Resources = tenancy.Resources{
		Schema:      p.Schema,
		Database:    readString(p.Database),
		TopicPrefix: p.TopicPrefix,
		Bucket:      readString(p.Bucket),
	}
	return e
}

func (e entry) toResult() (tenancy.Tenant, error) {
	switch {
	case !e.found:
		return tenancy.Tenant{}, errs.New(errs.TenantNotResolved, "unknown tenant")
	case e.problem != nil:
		return tenancy.Tenant{}, e.problem
	case e.suspended:
		return tenancy.Tenant{}, errs.New(errs.TenantNotResolved, "tenant is suspended")
	case e.notContracted:
		return tenancy.Tenant{}, errs.New(errs.ModuleNotContracted, "block not contracted by the tenant")
	case e.provisioning == tenantsrest.TenantProvisioningStatusProvisioning:
		return tenancy.Tenant{}, errs.New(errs.Unavailable, "tenant is being provisioned")
	case e.provisioning == tenantsrest.TenantProvisioningStatusFailed:
		return tenancy.Tenant{}, errs.New(errs.Unavailable, "tenant provisioning failed")
	default:
		return e.tenant, nil
	}
}

func readString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
