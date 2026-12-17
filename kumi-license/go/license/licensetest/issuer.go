package licensetest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-keys/go/keys"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
)

type Issuer struct {
	key *ecdsa.PrivateKey
	kid string
}

func NewIssuer(t testing.TB) *Issuer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kid, err := keys.BuildKeyID(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return &Issuer{key: key, kid: kid}
}

func (i *Issuer) KeyID() string { return i.kid }

func (i *Issuer) Sign(_ context.Context, input []byte) ([]byte, error) {
	digest := sha256.Sum256(input)
	r, s, err := ecdsa.Sign(rand.Reader, i.key, digest[:])
	if err != nil {
		return nil, err
	}
	return keys.EncodeES256Signature(r, s)
}

func (i *Issuer) BuildTrustedKeys() license.TrustedKeys {
	return license.TrustedKeys{i.kid: &i.key.PublicKey}
}

func (i *Issuer) BuildVerifier(t testing.TB) *license.Verifier {
	t.Helper()
	v, err := license.NewVerifier(i.BuildTrustedKeys())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (i *Issuer) Issue(t testing.TB, l license.License) []byte {
	t.Helper()
	raw, err := license.Issue(context.Background(), i, l)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func BuildLicense(products []string, notBefore, expiresAt time.Time) license.License {
	return license.License{
		ID:           "lic-test",
		Customer:     "acme",
		DeploymentID: "acme-prod",
		Products:     products,
		NotBefore:    notBefore,
		ExpiresAt:    expiresAt,
	}
}
