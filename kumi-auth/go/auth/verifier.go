package auth

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

type Claims struct {
	TenantID  ids.UUID
	Subject   string
	ClientID  string
	Scopes    []string
	Issuer    string
	ExpiresAt time.Time
}

type Verifier struct {
	keys          KeySet
	issuer        string
	audience      string
	leeway        time.Duration
	clock         clock.Clock
	profile       Profile
	tenantClaim   string
	scopeClaims   []string
	scopePrefix   string
	singleTenant  ids.UUID
	sharedTenancy bool
}

type VerifierOption func(*Verifier)

func WithVerifierClock(c clock.Clock) VerifierOption {
	return func(v *Verifier) { v.clock = c }
}

// WithExternalIssuer trusts a token issuer other than Kagi: an opaque kid, the tenant and scopes from configurable
// claims and RSA keys (ADR-0024). The kid to tenant binding of the kumi profile does not apply.
func WithExternalIssuer(tenantClaim string, scopeClaims []string, scopePrefix string) VerifierOption {
	return func(v *Verifier) {
		v.profile = ProfileExternal
		v.tenantClaim = cmp.Or(strings.TrimSpace(tenantClaim), DefaultTenantClaim)
		if claims := trimClaimNames(scopeClaims); len(claims) > 0 {
			v.scopeClaims = claims
		}
		v.scopePrefix = scopePrefix
	}
}

// WithSingleTenant assigns tokens of an external issuer without a tenant claim to the only tenant of a single mode
// deployment, and rejects tokens that name another tenant. It changes nothing in the kumi profile.
func WithSingleTenant(id ids.UUID) VerifierOption {
	return func(v *Verifier) { v.singleTenant = id }
}

// WithExternalSharedTenancy accepts an external issuer in shared tenancy, trusting it for every tenant of the block.
func WithExternalSharedTenancy() VerifierOption {
	return func(v *Verifier) { v.sharedTenancy = true }
}

func trimClaimNames(names []string) []string {
	var trimmed []string
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			trimmed = append(trimmed, name)
		}
	}
	return trimmed
}

func NewVerifier(keys KeySet, issuer, audience string, leeway time.Duration, opts ...VerifierOption) (*Verifier, error) {
	if keys == nil || issuer == "" {
		return nil, errors.New("auth: verifier needs keys, issuer and audience")
	}
	v := &Verifier{
		keys:        keys,
		issuer:      issuer,
		audience:    audience,
		leeway:      leeway,
		clock:       clock.System(),
		profile:     ProfileKumi,
		tenantClaim: DefaultTenantClaim,
		scopeClaims: []string{DefaultScopeClaim},
	}
	for _, opt := range opts {
		opt(v)
	}
	if err := v.validate(); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *Verifier) validate() error {
	external := v.profile == ProfileExternal
	switch {
	case v.audience == "" && (!external || v.scopePrefix == ""):
		return errors.New("auth: verifier needs keys, issuer and audience")
	case v.sharedTenancy && !external:
		return errors.New("auth: external shared tenancy needs the external profile")
	case v.sharedTenancy && !v.singleTenant.IsNil():
		return errors.New("auth: a single tenant and external shared tenancy exclude each other")
	case external && v.singleTenant.IsNil() && !v.sharedTenancy:
		return errors.New("auth: AUTH_PROFILE=external needs TENANCY_MODE=single or AUTH_EXTERNAL_SHARED_TENANCY=true")
	}
	return nil
}

func NewVerifierFromConfig(cfg Config, opts ...RemoteOption) (*Verifier, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	remoteOpts := append([]RemoteOption{WithRefresh(cfg.JWKSRefreshEvery, cfg.JWKSMinRefreshWait)}, opts...)
	keys := NewRemoteKeySet(cfg.JWKSURL, remoteOpts...)
	return NewVerifier(keys, cfg.Issuer, cfg.Audience, cfg.Leeway, cfg.BuildVerifierOptions()...)
}

func (v *Verifier) Verify(ctx context.Context, raw string) (Claims, error) {
	token, err := jwt.ParseSigned(raw, v.listAlgorithms())
	if err != nil {
		return Claims{}, errs.Wrap(errs.Unauthenticated, err, "malformed token or algorithm not allowed")
	}
	if len(token.Headers) != 1 {
		return Claims{}, errs.New(errs.Unauthenticated, "token must have exactly one signature")
	}
	header := token.Headers[0]
	key, err := v.keys.FindKey(ctx, header.KeyID, jose.SignatureAlgorithm(header.Algorithm))
	if errors.Is(err, ErrKeysUnavailable) {
		return Claims{}, errs.Wrap(errs.Unavailable, err, "token signing keys are unavailable")
	}
	if err != nil {
		return Claims{}, errs.Wrap(errs.Unauthenticated, err, "unknown signing key")
	}
	var registered jwt.Claims
	var extra map[string]any
	if err = token.Claims(key, &registered, &extra); err != nil {
		return Claims{}, errs.Wrap(errs.Unauthenticated, err, "invalid signature")
	}
	verified, err := v.checkClaims(registered, extra)
	if err != nil {
		return Claims{}, err
	}
	if v.profile == ProfileKumi {
		if owner, ok := ParseKeyIDTenant(header.KeyID); !ok || owner != verified.TenantID {
			return Claims{}, errs.New(errs.Unauthenticated, "token kid does not belong to its tid")
		}
	}
	return verified, nil
}

func (v *Verifier) VerifyAuthorization(ctx context.Context, header string) (Claims, error) {
	raw, err := readBearer(header)
	if err != nil {
		return Claims{}, err
	}
	return v.Verify(ctx, raw)
}

func (v *Verifier) listAlgorithms() []jose.SignatureAlgorithm {
	if v.profile == ProfileExternal {
		return ExternalAlgorithms
	}
	return AllowedAlgorithms
}

func (v *Verifier) checkClaims(c jwt.Claims, extra map[string]any) (Claims, error) {
	if c.Expiry == nil {
		return Claims{}, errs.New(errs.Unauthenticated, "token has no exp")
	}
	expected := jwt.Expected{Issuer: v.issuer, Time: v.clock.Now()}
	if v.audience != "" {
		expected.AnyAudience = jwt.Audience{v.audience}
	}
	if err := c.ValidateWithLeeway(expected, v.leeway); err != nil {
		return Claims{}, errs.Wrap(errs.Unauthenticated, err, "token claims rejected")
	}
	tenantID, err := v.readTenant(extra)
	if err != nil {
		return Claims{}, err
	}
	scopes, err := v.readScopes(extra)
	if err != nil {
		return Claims{}, err
	}
	clientID, err := v.readClientID(extra)
	if err != nil {
		return Claims{}, err
	}
	return Claims{
		TenantID:  tenantID,
		Subject:   c.Subject,
		ClientID:  clientID,
		Scopes:    scopes,
		Issuer:    c.Issuer,
		ExpiresAt: c.Expiry.Time(),
	}, nil
}

func (v *Verifier) readTenant(extra map[string]any) (ids.UUID, error) {
	value, present := extra[v.tenantClaim]
	single := v.profile == ProfileExternal && !v.singleTenant.IsNil()
	if !present || value == "" {
		if single {
			return v.singleTenant, nil
		}
		return ids.UUID{}, errs.Newf(errs.Unauthenticated, "token has no %s", v.tenantClaim)
	}
	text, ok := value.(string)
	tenantID, err := ids.Parse(text)
	if !ok || err != nil || tenantID.IsNil() {
		return ids.UUID{}, errs.Newf(errs.Unauthenticated, "token %s is not a tenant id", v.tenantClaim)
	}
	if single && tenantID != v.singleTenant {
		return ids.UUID{}, errs.Newf(errs.Unauthenticated, "token %s is not the configured tenant", v.tenantClaim)
	}
	return tenantID, nil
}

func (v *Verifier) readScopes(extra map[string]any) ([]string, error) {
	var scopes []string
	for _, claim := range v.scopeClaims {
		values, err := v.readScopeClaim(claim, extra[claim])
		if err != nil {
			return nil, err
		}
		for _, value := range values {
			if scope, ok := v.stripScopePrefix(value); ok && !slices.Contains(scopes, scope) {
				scopes = append(scopes, scope)
			}
		}
	}
	return scopes, nil
}

func (v *Verifier) readScopeClaim(claim string, value any) ([]string, error) {
	switch value := value.(type) {
	case nil:
		return nil, nil
	case string:
		return strings.Fields(value), nil
	case []any:
		if v.profile != ProfileExternal {
			break
		}
		values := make([]string, 0, len(value))
		for _, item := range value {
			text, ok := item.(string)
			if !ok {
				return nil, errs.Newf(errs.Unauthenticated, "token %s has a value that is not a string", claim)
			}
			values = append(values, text)
		}
		return values, nil
	}
	return nil, errs.Newf(errs.Unauthenticated, "token %s is not a scope list", claim)
}

func (v *Verifier) stripScopePrefix(scope string) (string, bool) {
	if v.scopePrefix == "" {
		return scope, true
	}
	stripped, ok := strings.CutPrefix(scope, v.scopePrefix)
	return stripped, ok && stripped != ""
}

func (v *Verifier) readClientID(extra map[string]any) (string, error) {
	claims := []string{"client_id"}
	if v.profile == ProfileExternal {
		claims = append(claims, "azp", "appid")
	}
	for _, claim := range claims {
		switch value := extra[claim].(type) {
		case nil:
			continue
		case string:
			if value != "" {
				return value, nil
			}
		default:
			return "", errs.Newf(errs.Unauthenticated, "token %s is not a string", claim)
		}
	}
	return "", nil
}

type claimsKey struct{}

func WithClaims(ctx context.Context, c Claims) context.Context {
	return context.WithValue(ctx, claimsKey{}, c)
}

func FromContext(ctx context.Context) (Claims, bool) {
	c, ok := ctx.Value(claimsKey{}).(Claims)
	return c, ok
}

func ReadTID(ctx context.Context) (string, bool) {
	c, ok := FromContext(ctx)
	if !ok || c.TenantID.IsNil() {
		return "", false
	}
	return c.TenantID.String(), true
}
