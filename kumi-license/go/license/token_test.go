package license_test

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
	"github.com/kumi-blocks/libs/kumi-license/go/license/licensetest"
)

var (
	notBefore = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	expiresAt = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
)

func TestIssuedLicenseVerifiesOffline(t *testing.T) {
	issuer := licensetest.NewIssuer(t)
	want := licensetest.BuildLicense([]string{"kura", "nagare"}, notBefore, expiresAt)
	want.RegistrySHA256 = license.HashRegistry([]byte("[]\n"))
	want.ContractedVolume = map[string]int64{"kura.postings": 100000}

	got, err := issuer.BuildVerifier(t).Verify(issuer.Issue(t, want))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID || !got.Covers("nagare") || got.Covers("kanri") || got.RegistrySHA256 != want.RegistrySHA256 || got.KeyID != issuer.KeyID() || !got.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("license = %+v", got)
	}
}

func TestVerifierRejectsTamperedOrForeignLicenses(t *testing.T) {
	issuer := licensetest.NewIssuer(t)
	verifier := issuer.BuildVerifier(t)
	raw := issuer.Issue(t, licensetest.BuildLicense([]string{"kura"}, notBefore, expiresAt))
	parts := strings.Split(strings.TrimSpace(string(raw)), ".")
	longer := base64.RawURLEncoding.EncodeToString([]byte(`{"license_id":"lic-test","customer":"acme","deployment_id":"acme-prod","products":["kura"],"not_before":"2026-01-01T00:00:00Z","expires_at":"2099-01-01T00:00:00Z"}`))
	foreign := licensetest.NewIssuer(t).Issue(t, licensetest.BuildLicense([]string{"kura"}, notBefore, expiresAt))
	sign := func(head string) []byte {
		return []byte(base64.RawURLEncoding.EncodeToString([]byte(head)) + "." + parts[1] + "." + parts[2])
	}

	cases := map[string][]byte{
		"extended expiry":  []byte(parts[0] + "." + longer + "." + parts[2]),
		"foreign key":      foreign,
		"not a jws":        []byte("license"),
		"bad signature":    []byte(parts[0] + "." + parts[1] + ".AAAA"),
		"bad header":       []byte("%%%." + parts[1] + "." + parts[2]),
		"alg none":         sign(`{"alg":"none","kid":"` + issuer.KeyID() + `","typ":"kumi-license+jwt"}`),
		"token type":       sign(`{"alg":"ES256","kid":"` + issuer.KeyID() + `","typ":"at+jwt"}`),
		"unknown kid":      sign(`{"alg":"ES256","kid":"other","typ":"kumi-license+jwt"}`),
		"payload not json": []byte(parts[0] + "." + base64.RawURLEncoding.EncodeToString([]byte("x")) + "." + parts[2]),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := verifier.Verify(raw); !errors.Is(err, license.ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestIssueRejectsIncompleteLicense(t *testing.T) {
	issuer := licensetest.NewIssuer(t)

	_, err := license.Issue(context.Background(), issuer, license.License{NotBefore: expiresAt, ExpiresAt: notBefore, WarnDays: -1, RegistrySHA256: strings.Repeat("A", 64)})

	for _, want := range []string{"license_id", "customer", "deployment_id", "products", "registry_sha256", "expires_at", "warn_days"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want %s", err, want)
		}
	}
	if _, err := license.Issue(context.Background(), nil, license.License{}); err == nil {
		t.Fatal("issued without a signer")
	}
}

type shortSigner struct{}

func (shortSigner) KeyID() string { return "k" }

func (shortSigner) Sign(context.Context, []byte) ([]byte, error) { return []byte("der"), nil }

type failingSigner struct{}

func (failingSigner) KeyID() string { return "k" }

func (failingSigner) Sign(context.Context, []byte) ([]byte, error) {
	return nil, errors.New("kms down")
}

func TestIssueRejectsSignerFailures(t *testing.T) {
	l := licensetest.BuildLicense([]string{"kura"}, notBefore, expiresAt)

	if _, err := license.Issue(context.Background(), shortSigner{}, l); err == nil || !strings.Contains(err.Error(), "raw ES256") {
		t.Fatalf("short signature: %v", err)
	}
	if _, err := license.Issue(context.Background(), failingSigner{}, l); err == nil || !strings.Contains(err.Error(), "kms down") {
		t.Fatalf("failing signer: %v", err)
	}
}

func TestNewVerifierNeedsAKey(t *testing.T) {
	if _, err := license.NewVerifier(nil); err == nil {
		t.Fatal("verifier without keys")
	}
}

func TestHashRegistryIsTheSHA256OfTheExactBytes(t *testing.T) {
	const want = "37517e5f3dc66819f61f5a7bb8ace1921282415f10551d2defa5c3eb0985b570"
	if got := license.HashRegistry([]byte("[]\n")); got != want {
		t.Fatalf("hash = %s, want %s", got, want)
	}
	if license.HashRegistry([]byte("[]\n ")) == want {
		t.Fatal("one more space has the same hash")
	}
}

func TestAReserveKeyInTheListIsTrustedAndAnotherKeyIsNot(t *testing.T) {
	current, reserve, outsider := licensetest.NewIssuer(t), licensetest.NewIssuer(t), licensetest.NewIssuer(t)
	l := licensetest.BuildLicense([]string{"kura"}, notBefore, expiresAt)
	parse := func(issuers ...*licensetest.Issuer) *license.Verifier {
		entries := make([]string, 0, len(issuers))
		for _, issuer := range issuers {
			entry, err := license.BuildTrustedKey(issuer.BuildTrustedKeys()[issuer.KeyID()])
			if err != nil {
				t.Fatal(err)
			}
			entries = append(entries, string(entry))
		}
		trusted, err := license.ParseTrustedKeys([]byte(`{"keys": [` + strings.Join(entries, ",") + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		verifier, err := license.NewVerifier(trusted)
		if err != nil {
			t.Fatal(err)
		}
		return verifier
	}

	both := parse(current, reserve)
	for _, issuer := range []*licensetest.Issuer{current, reserve} {
		if got, err := both.Verify(issuer.Issue(t, l)); err != nil || got.KeyID != issuer.KeyID() {
			t.Fatalf("license = %+v, %v", got, err)
		}
	}
	if _, err := both.Verify(outsider.Issue(t, l)); !errors.Is(err, license.ErrInvalid) {
		t.Fatalf("key outside the list: %v", err)
	}
	if _, err := parse(current).Verify(reserve.Issue(t, l)); !errors.Is(err, license.ErrInvalid) {
		t.Fatalf("reserve key before it is in the list: %v", err)
	}
}
