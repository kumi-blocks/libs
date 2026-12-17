package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

// ProofSigner signs the DPoP proofs (RFC 9449) of a client that holds its tokens on a server, such as the console
// BFF (ADR 24). The key is ES256 and never leaves the process that signs.
type ProofSigner struct {
	key        *ecdsa.PrivateKey
	signer     jose.Signer
	thumbprint string
	clock      clock.Clock
}

type ProofSignerOption func(*ProofSigner)

func WithProofSignerClock(c clock.Clock) ProofSignerOption {
	return func(s *ProofSigner) { s.clock = c }
}

// GenerateProofKey is a new P-256 key for one client session.
func GenerateProofKey() (*ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("auth: generate DPoP key: %w", err)
	}
	return key, nil
}

// EncodeProofKey is the key in PKCS#8 DER, to be stored encrypted.
func EncodeProofKey(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("auth: encode DPoP key: %w", err)
	}
	return der, nil
}

// DecodeProofKey reads a key EncodeProofKey wrote.
func DecodeProofKey(der []byte) (*ecdsa.PrivateKey, error) {
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("auth: decode DPoP key: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("auth: the DPoP key must be a P-256 key")
	}
	return key, nil
}

func NewProofSigner(key *ecdsa.PrivateKey, opts ...ProofSignerOption) (*ProofSigner, error) {
	if key == nil || key.Curve != elliptic.P256() {
		return nil, errors.New("auth: the DPoP key must be a P-256 key")
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.ES256, Key: key},
		(&jose.SignerOptions{EmbedJWK: true}).WithType(ProofType),
	)
	if err != nil {
		return nil, fmt.Errorf("auth: new DPoP signer: %w", err)
	}
	sum, err := (&jose.JSONWebKey{Key: &key.PublicKey}).Thumbprint(crypto.SHA256)
	if err != nil {
		return nil, fmt.Errorf("auth: DPoP key thumbprint: %w", err)
	}
	s := &ProofSigner{key: key, signer: signer, thumbprint: base64.RawURLEncoding.EncodeToString(sum), clock: clock.System()}
	for _, opt := range opts {
		opt(s)
	}
	return s, nil
}

// ReadThumbprint is the cnf.jkt of the tokens bound to the key (RFC 7638).
func (s *ProofSigner) ReadThumbprint() string { return s.thumbprint }

// SignProof is a fresh proof of method on uri. The query and fragment of uri are left out of htu. accessToken is
// empty at the token endpoint, where the proof has no ath.
func (s *ProofSigner) SignProof(method, uri, accessToken string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return "", fmt.Errorf("auth: the DPoP htu must be an absolute URI: %q", uri)
	}
	claims := map[string]any{
		"jti": ids.NewV7().String(),
		"htm": method,
		"htu": u.Scheme + "://" + u.Host + u.EscapedPath(),
		"iat": s.clock.Now().Unix(),
	}
	if accessToken != "" {
		hash := sha256.Sum256([]byte(accessToken))
		claims["ath"] = base64.RawURLEncoding.EncodeToString(hash[:])
	}
	proof, err := jwt.Signed(s.signer).Claims(claims).Serialize()
	if err != nil {
		return "", fmt.Errorf("auth: sign DPoP proof: %w", err)
	}
	return proof, nil
}
