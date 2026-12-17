package hashira

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	tenantsrest "github.com/kumi-blocks/libs/kumi-hashira-client/go/tenants/v1/rest"
	"golang.org/x/sync/singleflight"
)

var _ Cache = (*EntitlementsResolver)(nil)

type Plan struct {
	Name              string
	RequestsPerSecond int64
	Burst             int64
}

type Entitlements struct {
	TenantID  ids.UUID
	Modules   []string
	RateLimit Plan
	Version   int64
}

func (e Entitlements) Contracts(module string) bool {
	return slices.Contains(e.Modules, module)
}

// EntitlementsResolver answers what a tenant contracted (GET /v1/tenants/{id}/entitlements) for a gateway.
// Unlike Resolver, a stale answer is served at once and revalidated in the background: only the first
// lookup of a tenant waits for Hashira. Events from hashira.tenant.v1 replace the cached answer, so a
// suspension or a module removed takes effect as soon as the event is read.
type EntitlementsResolver struct {
	cfg     Config
	client  tenantsrest.ClientWithResponsesInterface
	tokens  TokenSource
	clock   clock.Clock
	logger  *slog.Logger
	breaker *breaker
	flights singleflight.Group
	mu      sync.RWMutex
	entries map[ids.UUID]entitlementsEntry
}

func NewEntitlementsResolver(cfg Config, tokens TokenSource, opts ...Option) (*EntitlementsResolver, error) {
	cfg.applyDefaults()
	if cfg.URL == "" {
		return nil, errors.New("hashira: TENANCY_HASHIRA_URL is required")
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
	r := &EntitlementsResolver{cfg: cfg, tokens: tokens, clock: o.clock, logger: o.logger.With("component", "hashira-entitlements"), entries: map[ids.UUID]entitlementsEntry{}}
	client, err := tenantsrest.NewClientWithResponses(cfg.URL, tenantsrest.WithHTTPClient(o.doer), tenantsrest.WithRequestEditorFn(r.authorize))
	if err != nil {
		return nil, fmt.Errorf("hashira: build client: %w", err)
	}
	r.client = client
	r.breaker = newBreaker(cfg.FailureThreshold, cfg.OpenFor, o.clock, r.logBreakerChange)
	return r, nil
}

// Resolve returns the entitlements of an active tenant: 401 KUMI-0013 for an unknown or suspended
// tenant, 503 KUMI-0015 when Hashira never answered for it.
func (r *EntitlementsResolver) Resolve(ctx context.Context, id ids.UUID) (Entitlements, error) {
	cached, ok := r.lookup(id)
	if ok {
		if !cached.isFresh(r.clock.Now()) {
			r.refreshInBackground(id)
		}
		return cached.toResult()
	}
	result, err, _ := r.flights.Do(id.String(), func() (any, error) {
		return r.refresh(context.WithoutCancel(ctx), id)
	})
	if err != nil {
		return Entitlements{}, err
	}
	return result.(entitlementsEntry).toResult()
}

func (r *EntitlementsResolver) Invalidate(id ids.UUID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		e.expiresAt = time.Time{}
		r.entries[id] = e
	}
}

func (r *EntitlementsResolver) InvalidateAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, e := range r.entries {
		e.expiresAt = time.Time{}
		r.entries[id] = e
	}
}

// ApplyTenant takes the state carried by a hashira.tenant.* event; it is served right away and revalidated on the next lookup.
func (r *EntitlementsResolver) ApplyTenant(t tenantsrest.Tenant) {
	id := ids.UUID(t.Id)
	e := buildEntitlementsEntry(id, t.Status, t.Entitlements, t.Version, `"`+strconv.FormatInt(t.Version, 10)+`"`, time.Time{})
	r.mu.Lock()
	defer r.mu.Unlock()
	if current, ok := r.entries[id]; ok && current.found && current.version > e.version {
		return
	}
	r.entries[id] = e
}

func (r *EntitlementsResolver) lookup(id ids.UUID) (entitlementsEntry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[id]
	return e, ok
}

func (r *EntitlementsResolver) refreshInBackground(id ids.UUID) {
	r.flights.DoChan(id.String(), func() (any, error) {
		return r.refresh(context.Background(), id)
	})
}

func (r *EntitlementsResolver) refresh(ctx context.Context, id ids.UUID) (entitlementsEntry, error) {
	cached, hasCached := r.lookup(id)
	if !r.breaker.allow() {
		if hasCached {
			return cached, nil
		}
		return entitlementsEntry{}, errs.New(errs.Unavailable, "tenant registry unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	fetched, notModified, err := r.fetch(ctx, id, cached.etag)
	if err != nil {
		r.breaker.recordFailure()
		r.logger.WarnContext(ctx, "tenant entitlements lookup failed", "tenant_id", id.String(), "serving_cached", hasCached, "error", err)
		if hasCached {
			return cached, nil
		}
		return entitlementsEntry{}, errs.Wrap(errs.Unavailable, err, "tenant registry unavailable")
	}
	r.breaker.recordSuccess()
	return r.store(id, fetched, notModified), nil
}

func (r *EntitlementsResolver) store(id ids.UUID, fetched entitlementsEntry, notModified bool) entitlementsEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, ok := r.entries[id]
	if notModified {
		if ok && current.etag == fetched.etag {
			current.expiresAt = fetched.expiresAt
			r.entries[id] = current
		}
		return current
	}
	if ok && current.found && fetched.found && current.version > fetched.version {
		return current
	}
	r.entries[id] = fetched
	return fetched
}

func (r *EntitlementsResolver) fetch(ctx context.Context, id ids.UUID, etag string) (entitlementsEntry, bool, error) {
	resp, err := r.requestEntitlements(ctx, id, etag)
	if err == nil && resp.StatusCode() == http.StatusUnauthorized {
		r.tokens.Invalidate()
		resp, err = r.requestEntitlements(ctx, id, etag)
	}
	if err != nil {
		return entitlementsEntry{}, false, err
	}
	now := r.clock.Now()
	switch resp.StatusCode() {
	case http.StatusOK:
		if resp.JSON200 == nil {
			return entitlementsEntry{}, false, fmt.Errorf("%w: 200 without an entitlements body", errUnexpectedStatus)
		}
		view := resp.JSON200
		if ids.UUID(view.TenantId) != id {
			return entitlementsEntry{}, false, fmt.Errorf("%w: answered tenant %s", errUnexpectedStatus, ids.UUID(view.TenantId))
		}
		expiresAt := now.Add(readTTL(resp.HTTPResponse.Header, r.cfg.DefaultTTL))
		return buildEntitlementsEntry(id, view.Status, view.Entitlements, view.Version, resp.HTTPResponse.Header.Get("ETag"), expiresAt), false, nil
	case http.StatusNotModified:
		if etag == "" {
			return entitlementsEntry{}, false, fmt.Errorf("%w: 304 without If-None-Match", errUnexpectedStatus)
		}
		return entitlementsEntry{etag: etag, expiresAt: now.Add(readTTL(resp.HTTPResponse.Header, r.cfg.DefaultTTL))}, true, nil
	case http.StatusNotFound:
		return entitlementsEntry{expiresAt: now.Add(r.cfg.NegativeTTL)}, false, nil
	default:
		return entitlementsEntry{}, false, fmt.Errorf("%w: status %d", errUnexpectedStatus, resp.StatusCode())
	}
}

func (r *EntitlementsResolver) requestEntitlements(ctx context.Context, id ids.UUID, etag string) (*tenantsrest.GetTenantEntitlementsResponse, error) {
	params := &tenantsrest.GetTenantEntitlementsParams{}
	if etag != "" {
		params.IfNoneMatch = &etag
	}
	return r.client.GetTenantEntitlementsWithResponse(ctx, tenantsrest.TenantId(id), params)
}

func (r *EntitlementsResolver) authorize(ctx context.Context, req *http.Request) error {
	token, err := r.tokens.Token(ctx)
	if err != nil {
		return fmt.Errorf("hashira: operator token: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return nil
}

func (r *EntitlementsResolver) logBreakerChange(from, to breakerState) {
	r.logger.Warn("tenant registry breaker changed", "from", from.String(), "to", to.String())
}

type entitlementsEntry struct {
	value     Entitlements
	found     bool
	suspended bool
	version   int64
	etag      string
	expiresAt time.Time
}

func buildEntitlementsEntry(id ids.UUID, status tenantsrest.TenantStatus, e tenantsrest.Entitlements, version int64, etag string, expiresAt time.Time) entitlementsEntry {
	return entitlementsEntry{
		value: Entitlements{
			TenantID:  id,
			Modules:   slices.Clone(e.Modules),
			RateLimit: Plan{Name: e.RateLimit.Plan, RequestsPerSecond: e.RateLimit.RequestsPerSecond, Burst: e.RateLimit.Burst},
			Version:   version,
		},
		found:     true,
		suspended: status != tenantsrest.Active,
		version:   version,
		etag:      etag,
		expiresAt: expiresAt,
	}
}

func (e entitlementsEntry) isFresh(now time.Time) bool { return now.Before(e.expiresAt) }

func (e entitlementsEntry) toResult() (Entitlements, error) {
	switch {
	case !e.found:
		return Entitlements{}, errs.New(errs.TenantNotResolved, "unknown tenant")
	case e.suspended:
		return Entitlements{}, errs.New(errs.TenantNotResolved, "tenant is suspended")
	default:
		return e.value, nil
	}
}
