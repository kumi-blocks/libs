package auth

import (
	"context"
	"errors"
	"fmt"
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
	TenantID ids.UUID
	Subject  string
	ClientID string
	Scopes   []string
	// AuthMethods is the amr claim (RFC 8176): how the subject authenticated, for example pwd and mfa.
	AuthMethods []string
	// MFAPolicy is the kumi_mfa claim: the tenant's second factor policy, MFARequired or MFAOptional. Empty means required.
	MFAPolicy string
	// AuthTime is the auth_time claim: when the person last authenticated, kept across refreshes. Zero when absent.
	AuthTime  time.Time
	Issuer    string
	IssuedAt  time.Time
	ExpiresAt time.Time
	// Caller is the kumi_caller claim: the kind of caller Kagi issued the token to (ADR 42). Empty when the token has none
	// or one this version does not know.
	Caller Caller
	// Name is the optional display name of the subject, for the audit trail; it may be personal data.
	Name string
	// TokenID is the jti claim.
	TokenID string

	recentlyAuthenticated bool
}

type tokenClaims struct {
	jwt.Claims
	TenantID string   `json:"tid"`
	Scope    string   `json:"scope"`
	ClientID string   `json:"client_id"`
	AMR      []string `json:"amr"`
	MFA      string   `json:"kumi_mfa"`
	Name     string   `json:"name"`
	Caller   string   `json:"kumi_caller"`

	AuthTime *jwt.NumericDate `json:"auth_time"`
}

type Verifier struct {
	keys        KeySet
	issuer      string
	audience    string
	leeway      time.Duration
	clock       clock.Clock
	revocations Revocations
	proofs      *ProofVerifier
	proxies     *TrustedProxies
}

type Revocations interface {
	IsRevoked(c Claims) bool
}

type VerifierOption func(*Verifier)

func WithVerifierClock(c clock.Clock) VerifierOption {
	return func(v *Verifier) { v.clock = c }
}

func WithRevocations(r Revocations) VerifierOption {
	return func(v *Verifier) { v.revocations = r }
}

// WithProofs sets how the middleware checks the DPoP proofs of the tokens this Verifier takes.
func WithProofs(p *ProofVerifier) VerifierOption {
	return func(v *Verifier) { v.proofs = p }
}

// WithTrustedProxies makes the middleware read X-Forwarded-For only past these proxies. Without it the middleware
// takes the last entry, the one the edge appended (ADR 01).
func WithTrustedProxies(p TrustedProxies) VerifierOption {
	return func(v *Verifier) { v.proxies = &p }
}

func NewVerifier(keys KeySet, issuer, audience string, leeway time.Duration, opts ...VerifierOption) (*Verifier, error) {
	if keys == nil || issuer == "" || audience == "" {
		return nil, errors.New("auth: verifier needs keys, issuer and audience")
	}
	v := &Verifier{keys: keys, issuer: issuer, audience: audience, leeway: leeway, clock: clock.System()}
	for _, opt := range opts {
		opt(v)
	}
	return v, nil
}

func NewVerifierFromConfig(cfg Config, opts ...RemoteOption) (*Verifier, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	remoteOpts := append([]RemoteOption{WithRefresh(cfg.JWKSRefreshEvery, cfg.JWKSMinRefreshWait)}, opts...)
	return NewVerifierWithKeys(NewRemoteKeySet(cfg.JWKSURL, remoteOpts...), cfg)
}

// NewVerifierWithKeys applies every setting of cfg but the JWKS ones: the keys are the caller's.
func NewVerifierWithKeys(keys KeySet, cfg Config, opts ...VerifierOption) (*Verifier, error) {
	proofs, err := NewProofVerifier(cfg.ReadProofConfig())
	if err != nil {
		return nil, err
	}
	proxies, err := ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("AUTH_TRUSTED_PROXIES: %w", err)
	}
	return NewVerifier(keys, cfg.Issuer, cfg.Audience, cfg.Leeway, append([]VerifierOption{WithProofs(proofs), WithTrustedProxies(proxies)}, opts...)...)
}

// Verify checks a token that the caller presents without a request, such as a gRPC call. A DPoP-bound token is
// refused here: only VerifyRequest can check its proof.
func (v *Verifier) Verify(ctx context.Context, raw string) (Claims, error) {
	claims, jkt, err := v.verifyToken(ctx, raw)
	if err != nil {
		return Claims{}, err
	}
	if jkt != "" {
		return Claims{}, refuseToken("a DPoP-bound token needs a DPoP proof of the request")
	}
	return claims, nil
}

func (v *Verifier) verifyToken(ctx context.Context, raw string) (Claims, string, error) {
	token, err := jwt.ParseSigned(raw, AllowedAlgorithms)
	if err != nil {
		return Claims{}, "", errs.Wrap(errs.Unauthenticated, err, "malformed token or algorithm not allowed")
	}
	if len(token.Headers) != 1 {
		return Claims{}, "", errs.New(errs.Unauthenticated, "token must have exactly one signature")
	}
	header := token.Headers[0]
	if !isAccessTokenType(header) {
		return Claims{}, "", errs.New(errs.Unauthenticated, "token typ must be at+jwt")
	}
	key, err := v.keys.FindKey(ctx, header.KeyID, jose.SignatureAlgorithm(header.Algorithm))
	if errors.Is(err, ErrKeysUnavailable) {
		return Claims{}, "", errs.Wrap(errs.Unavailable, err, "token signing keys are unavailable")
	}
	if err != nil {
		return Claims{}, "", errs.Wrap(errs.Unauthenticated, err, "unknown signing key")
	}
	var claims tokenClaims
	var binding confirmationClaims
	if err = token.Claims(key, &claims, &binding); err != nil {
		return Claims{}, "", errs.Wrap(errs.Unauthenticated, err, "invalid signature")
	}
	verified, err := v.checkClaims(claims)
	if err != nil {
		return Claims{}, "", err
	}
	if v.revocations != nil && v.revocations.IsRevoked(verified) {
		return Claims{}, "", errs.New(errs.Unauthenticated, "token revoked")
	}
	return verified, binding.readJKT(), nil
}

func (v *Verifier) VerifyAuthorization(ctx context.Context, header string) (Claims, error) {
	raw, err := readBearer(header)
	if err != nil {
		return Claims{}, err
	}
	return v.Verify(ctx, raw)
}

// AccessTokenType is the typ header of an access token (RFC 9068). It keeps id tokens and other JWTs signed with the
// same key from passing as access tokens.
const AccessTokenType = "at+jwt"

func isAccessTokenType(header jose.Header) bool {
	typ, _ := header.ExtraHeaders[jose.HeaderType].(string)
	typ = strings.ToLower(typ)
	return typ == AccessTokenType || typ == "application/"+AccessTokenType
}

func (v *Verifier) checkClaims(c tokenClaims) (Claims, error) {
	if c.Expiry == nil {
		return Claims{}, errs.New(errs.Unauthenticated, "token has no exp")
	}
	now := v.clock.Now()
	expected := jwt.Expected{Issuer: v.issuer, AnyAudience: jwt.Audience{v.audience}, Time: now}
	if err := c.ValidateWithLeeway(expected, v.leeway); err != nil {
		return Claims{}, errs.Wrap(errs.Unauthenticated, err, "token claims rejected")
	}
	if c.IssuedAt == nil {
		return Claims{}, errs.New(errs.Unauthenticated, "token has no iat")
	}
	if c.TenantID == "" {
		return Claims{}, errs.New(errs.Unauthenticated, "token has no tid")
	}
	tenantID, err := ids.Parse(c.TenantID)
	if err != nil || tenantID.IsNil() {
		return Claims{}, errs.New(errs.Unauthenticated, "token tid is not a tenant id")
	}
	verified := Claims{
		TenantID:    tenantID,
		Subject:     c.Subject,
		ClientID:    c.ClientID,
		Scopes:      strings.Fields(c.Scope),
		AuthMethods: c.AMR,
		MFAPolicy:   c.MFA,
		Issuer:      c.Issuer,
		IssuedAt:    c.IssuedAt.Time(),
		ExpiresAt:   c.Expiry.Time(),
		Name:        c.Name,
		TokenID:     c.ID,
	}
	if caller, parseErr := ParseCaller(c.Caller); parseErr == nil {
		verified.Caller = caller
	}
	if c.AuthTime != nil {
		verified.AuthTime = c.AuthTime.Time()
		age := now.Sub(verified.AuthTime)
		verified.recentlyAuthenticated = age >= -v.leeway && age <= FreshMFAMaxAge+v.leeway
	}
	return verified, nil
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

// AuthMethodMFA is the amr value of a subject that passed more than one authentication factor (RFC 8176).
const AuthMethodMFA = "mfa"

// HasMFA reports whether the token proves a multi-factor authentication.
func (c Claims) HasMFA() bool {
	return slices.Contains(c.AuthMethods, AuthMethodMFA)
}

const (
	// MFAPolicyClaim is the claim Kagi signs with the tenant's second factor policy (ADR 32).
	MFAPolicyClaim = "kumi_mfa"
	MFARequired    = "required"
	MFAOptional    = "optional"
)

// IsMFAOptional reports whether the tenant turned the second factor off. An absent or unknown value keeps it required.
func (c Claims) IsMFAOptional() bool {
	return c.MFAPolicy == MFAOptional
}

// HasFreshMFA reports whether the token proves a multi-factor authentication at most FreshMFAMaxAge old when the
// Verifier checked it, by its clock and leeway. Without auth_time, or with one in the future, it is not fresh.
func (c Claims) HasFreshMFA() bool {
	return c.HasMFA() && c.recentlyAuthenticated
}

// hasAuthMethods tells a person's token, which always carries amr, from an app's, which never does. Only a contract
// without callers still decides by it.
func (c Claims) hasAuthMethods() bool {
	return c.AuthMethods != nil
}

func (c Claims) passesStepUp(isPerson bool) bool {
	return !isPerson || c.HasMFA() || c.IsMFAOptional()
}
