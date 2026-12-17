package license_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
)

func TestTrustedKeyRoundTrips(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := license.BuildTrustedKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}

	keys, err := license.ParseTrustedKeys([]byte(`{"keys":[` + string(entry) + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 {
		t.Fatalf("keys = %v", keys)
	}
	for _, pub := range keys {
		if !pub.Equal(&key.PublicKey) {
			t.Fatal("parsed key differs")
		}
	}
}

func TestParseTrustedKeysRejectsBadEntries(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := license.BuildTrustedKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	renamed := strings.Replace(string(entry), `"kid":"`, `"kid":"x`, 1)

	cases := map[string]string{
		"not json":     `nope`,
		"wrong curve":  `{"keys":[{"kid":"a","kty":"EC","crv":"P-384","x":"","y":""}]}`,
		"bad point":    `{"keys":[{"kid":"a","kty":"EC","crv":"P-256","x":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","y":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}]}`,
		"short point":  `{"keys":[{"kid":"a","kty":"EC","crv":"P-256","x":"AA","y":"AA"}]}`,
		"kid mismatch": `{"keys":[` + renamed + `]}`,
		"listed twice": `{"keys":[` + string(entry) + `,` + string(entry) + `]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := license.ParseTrustedKeys([]byte(raw)); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestEmbeddedKeysParse(t *testing.T) {
	if _, err := license.LoadEmbeddedKeys(); err != nil {
		t.Fatal(err)
	}
}
