package authtest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

// ProofKey is a client's DPoP key (RFC 9449): it binds the tokens it signs proofs for.
type ProofKey struct {
	key *ecdsa.PrivateKey
}

var defaultProofKey = sync.OnceValue(NewProofKey)

func NewProofKey() *ProofKey {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(fmt.Sprintf("authtest: generate proof key: %v", err))
	}
	return &ProofKey{key: key}
}

func DefaultProofKey() *ProofKey { return defaultProofKey() }

// ToThumbprint is the cnf.jkt of the tokens bound to the key.
func (k *ProofKey) ToThumbprint() string {
	sum, err := (&jose.JSONWebKey{Key: &k.key.PublicKey}).Thumbprint(crypto.SHA256)
	if err != nil {
		panic(fmt.Sprintf("authtest: thumbprint: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(sum)
}

// SignProof is a fresh proof of req for the access token raw. The htu is req.URL when it is absolute, else the
// request's Host over http, as a server receives it.
func (k *ProofKey) SignProof(req *http.Request, raw string) string {
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.ES256, Key: k.key},
		(&jose.SignerOptions{EmbedJWK: true}).WithType(auth.ProofType),
	)
	if err != nil {
		panic(fmt.Sprintf("authtest: new proof signer: %v", err))
	}
	origin := "http://" + req.Host
	if req.URL.IsAbs() {
		origin = req.URL.Scheme + "://" + req.URL.Host
	}
	hash := sha256.Sum256([]byte(raw))
	proof, err := jwt.Signed(signer).Claims(map[string]any{
		"jti": ids.NewV7().String(),
		"htm": req.Method,
		"htu": origin + req.URL.EscapedPath(),
		"iat": time.Now().Unix(),
		"ath": base64.RawURLEncoding.EncodeToString(hash[:]),
	}).Serialize()
	if err != nil {
		panic(fmt.Sprintf("authtest: sign proof: %v", err))
	}
	return proof
}

// BuildBoundToken is a token of the default issuer bound to the default proof key.
func BuildBoundToken(tenantID ids.UUID, scopes ...string) string {
	return Default().SignToken(Token{TenantID: tenantID, Scopes: scopes, ProofKeyThumbprint: DefaultProofKey().ToThumbprint()})
}

// SetBoundToken authorizes req with a DPoP-bound token and its proof, which the money permissions require (ADR 16).
// Set it after the method, URL and Host of req are final: the proof signs them.
func SetBoundToken(req *http.Request, tenantID ids.UUID, scopes ...string) {
	raw := BuildBoundToken(tenantID, scopes...)
	req.Header.Set("Authorization", "DPoP "+raw)
	req.Header.Set("DPoP", DefaultProofKey().SignProof(req, raw))
}
