package authtest

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	IssuerURL = "https://issuer.kumi.test"
	Audience  = "kumi-test"
	keyID     = "authtest"
)

type Issuer struct {
	key     ed25519.PrivateKey
	pub     ed25519.PublicKey
	kid     string
	tenants sync.Map
}

type Token struct {
	TenantID  ids.UUID
	Scopes    []string
	Subject   string
	ClientID  string
	Issuer    string
	Audience  string
	ExpiresAt time.Time
}

var defaultIssuer = sync.OnceValue(NewIssuer)

func NewIssuer() *Issuer {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(fmt.Sprintf("authtest: generate key: %v", err))
	}
	return &Issuer{key: key, pub: pub, kid: keyID}
}

func Default() *Issuer { return defaultIssuer() }

func (i *Issuer) ToJWK() jose.JSONWebKey {
	return jose.JSONWebKey{Key: i.pub, KeyID: i.kid, Algorithm: string(jose.EdDSA), Use: "sig"}
}

// ToTenantJWK is the issuer key as published for one tenant: the kid carries the tenant, as Kagi's do.
func (i *Issuer) ToTenantJWK(tenantID ids.UUID) jose.JSONWebKey {
	jwk := i.ToJWK()
	jwk.KeyID = auth.BuildKeyID(tenantID, 1)
	return jwk
}

// ListJWKs is the issuer key under the kid of every tenant it has signed for.
func (i *Issuer) ListJWKs() []jose.JSONWebKey {
	var keys []jose.JSONWebKey
	i.tenants.Range(func(id, _ any) bool {
		keys = append(keys, i.ToTenantJWK(id.(ids.UUID)))
		return true
	})
	return keys
}

// FindKey answers for any tenant kid, so tokens for tenants created during a test verify without a refetch.
func (i *Issuer) FindKey(_ context.Context, kid string, alg jose.SignatureAlgorithm) (jose.JSONWebKey, error) {
	tenantID, ok := auth.ParseKeyIDTenant(kid)
	if !ok || alg != jose.EdDSA {
		return jose.JSONWebKey{}, auth.ErrUnknownKey
	}
	return i.ToTenantJWK(tenantID), nil
}

func (i *Issuer) NewVerifier() *auth.Verifier {
	v, err := auth.NewVerifier(i, IssuerURL, Audience, 30*time.Second)
	if err != nil {
		panic(fmt.Sprintf("authtest: new verifier: %v", err))
	}
	return v
}

func (i *Issuer) SignToken(tok Token) string {
	kid := i.kid
	if !tok.TenantID.IsNil() {
		kid = auth.BuildKeyID(tok.TenantID, 1)
		i.tenants.Store(tok.TenantID, struct{}{})
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.EdDSA, Key: jose.JSONWebKey{Key: i.key, KeyID: kid}},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		panic(fmt.Sprintf("authtest: new signer: %v", err))
	}
	raw, err := jwt.Signed(signer).Claims(buildClaims(tok)).Serialize()
	if err != nil {
		panic(fmt.Sprintf("authtest: sign token: %v", err))
	}
	return raw
}

func buildClaims(tok Token) map[string]any {
	now := time.Now()
	claims := map[string]any{
		"iss":       firstNonEmpty(tok.Issuer, IssuerURL),
		"aud":       firstNonEmpty(tok.Audience, Audience),
		"sub":       firstNonEmpty(tok.Subject, "authtest-user"),
		"client_id": firstNonEmpty(tok.ClientID, "authtest"),
		"iat":       now.Unix(),
		"exp":       now.Add(time.Hour).Unix(),
		"scope":     strings.Join(tok.Scopes, " "),
	}
	if !tok.ExpiresAt.IsZero() {
		claims["exp"] = tok.ExpiresAt.Unix()
	}
	if !tok.TenantID.IsNil() {
		claims["tid"] = tok.TenantID.String()
	}
	return claims
}

func firstNonEmpty(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func BuildToken(tenantID ids.UUID, scopes ...string) string {
	return Default().SignToken(Token{TenantID: tenantID, Scopes: scopes})
}

func SetToken(req *http.Request, tenantID ids.UUID, scopes ...string) {
	req.Header.Set("Authorization", "Bearer "+BuildToken(tenantID, scopes...))
}

func NewVerifier() *auth.Verifier { return Default().NewVerifier() }

func (i *Issuer) StartJWKS(t testing.TB) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body, err := json.Marshal(jose.JSONWebKeySet{Keys: i.ListJWKs()})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/.well-known/jwks.json"
}

func SetAuthEnv(t testing.TB) {
	t.Helper()
	t.Setenv("AUTH_JWKS_URL", Default().StartJWKS(t))
	t.Setenv("AUTH_ISSUER", IssuerURL)
	t.Setenv("AUTH_AUDIENCE", Audience)
	t.Setenv("AUTH_JWKS_MIN_REFRESH_WAIT", "0s")
}
