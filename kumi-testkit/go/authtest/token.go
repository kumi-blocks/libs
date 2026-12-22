package authtest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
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
)

type Issuer struct {
	key *ecdsa.PrivateKey
	kid string
}

type Token struct {
	TenantID  ids.UUID
	Scopes    []string
	Subject   string
	ClientID  string
	Issuer    string
	Audience  string
	IssuedAt  time.Time
	ExpiresAt time.Time
	// Name becomes the name claim (display name) when set.
	Name string
	// AuthMethods becomes the amr claim when set.
	AuthMethods []string
	// MFAPolicy becomes the kumi_mfa claim (auth.MFARequired or auth.MFAOptional) when set.
	MFAPolicy string
	// AuthTime becomes the auth_time claim when set: with mfa in AuthMethods and a recent AuthTime, a token passes fresh_mfa.
	AuthTime time.Time
	// Caller becomes the kumi_caller claim. Empty follows AuthMethods, as Kagi does: a person with them, else an app.
	// NoCaller signs a token without the claim.
	Caller auth.Caller
	// ProofKeyThumbprint binds the token to a DPoP key (cnf.jkt) when set.
	ProofKeyThumbprint string
}

// NoCaller is the Caller of a token without kumi_caller, as an issuer that does not know the claim signs it.
const NoCaller auth.Caller = "none"

var defaultIssuer = sync.OnceValue(NewIssuer)

func NewIssuer() *Issuer {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(fmt.Sprintf("authtest: generate key: %v", err))
	}
	return &Issuer{key: key, kid: BuildKeyID(&key.PublicKey)}
}

// BuildKeyID is the opaque kid of a key, fixed per key as an IdP publishes it: it does not carry the tenant.
func BuildKeyID(pub *ecdsa.PublicKey) string {
	raw, err := pub.Bytes()
	if err != nil {
		panic(fmt.Sprintf("authtest: encode key: %v", err))
	}
	sum := sha256.Sum256(raw)
	return "authtest-" + base64.RawURLEncoding.EncodeToString(sum[:])[:16]
}

func Default() *Issuer { return defaultIssuer() }

func (i *Issuer) ToJWK() jose.JSONWebKey {
	return jose.JSONWebKey{Key: &i.key.PublicKey, KeyID: i.kid, Algorithm: string(jose.ES256), Use: "sig"}
}

func (i *Issuer) ListJWKs() []jose.JSONWebKey {
	return []jose.JSONWebKey{i.ToJWK()}
}

func (i *Issuer) FindKey(ctx context.Context, kid string, alg jose.SignatureAlgorithm) (jose.JSONWebKey, error) {
	return auth.NewStaticKeySet(i.ToJWK()).FindKey(ctx, kid, alg)
}

// NewVerifier trusts the issuer key; auth.WithRevocations(registry) makes it reject tokens a test revoked.
func (i *Issuer) NewVerifier(opts ...auth.VerifierOption) *auth.Verifier {
	v, err := auth.NewVerifier(i, IssuerURL, Audience, 30*time.Second, opts...)
	if err != nil {
		panic(fmt.Sprintf("authtest: new verifier: %v", err))
	}
	return v
}

func (i *Issuer) SignToken(tok Token) string {
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: i.key, KeyID: i.kid}},
		(&jose.SignerOptions{}).WithType(auth.AccessTokenType),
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
	if !tok.IssuedAt.IsZero() {
		claims["iat"] = tok.IssuedAt.Unix()
	}
	if !tok.ExpiresAt.IsZero() {
		claims["exp"] = tok.ExpiresAt.Unix()
	}
	if !tok.TenantID.IsNil() {
		claims["tid"] = tok.TenantID.String()
	}
	if tok.Name != "" {
		claims["name"] = tok.Name
	}
	if len(tok.AuthMethods) > 0 {
		claims["amr"] = tok.AuthMethods
	}
	if caller := readCaller(tok); caller != NoCaller {
		claims[auth.CallerClaim] = string(caller)
	}
	if tok.MFAPolicy != "" {
		claims[auth.MFAPolicyClaim] = tok.MFAPolicy
	}
	if !tok.AuthTime.IsZero() {
		claims["auth_time"] = tok.AuthTime.Unix()
	}
	if tok.ProofKeyThumbprint != "" {
		claims["cnf"] = map[string]string{"jkt": tok.ProofKeyThumbprint}
	}
	return claims
}

func readCaller(tok Token) auth.Caller {
	switch {
	case tok.Caller != "":
		return tok.Caller
	case len(tok.AuthMethods) > 0:
		return auth.CallerPerson
	default:
		return auth.CallerApp
	}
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

func NewVerifier(opts ...auth.VerifierOption) *auth.Verifier { return Default().NewVerifier(opts...) }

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
