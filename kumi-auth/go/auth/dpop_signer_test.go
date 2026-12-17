package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

func newTestProofSigner(t *testing.T) *ProofSigner {
	t.Helper()
	key, err := GenerateProofKey()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := NewProofSigner(key, WithProofSignerClock(clock.NewFake(testNow)))
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func TestASignedProofPassesTheVerifier(t *testing.T) {
	signer := newTestProofSigner(t)
	verifier, err := NewProofVerifier(ProofConfig{Origins: []string{testOrigin}}, WithProofClock(clock.NewFake(testNow)))
	if err != nil {
		t.Fatal(err)
	}
	proof, err := signer.SignProof(http.MethodPost, testOrigin+moneyPath+"?dry_run=true#x", "the-token")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, moneyPath+"?dry_run=true", nil)
	r.Header.Set("DPoP", proof)
	if err = verifier.Check(r, "the-token", signer.ReadThumbprint()); err != nil {
		t.Fatalf("Check = %v", err)
	}
	if err = verifier.Check(r, "the-token", signer.ReadThumbprint()); err == nil {
		t.Fatal("the same proof was accepted twice")
	}
}

func TestAProofForTheTokenEndpointHasNoAth(t *testing.T) {
	proof, err := newTestProofSigner(t).SignProof(http.MethodPost, "https://auth.kumi.test/api/login/oauth/access_token", "")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jwt.ParseSigned(proof, ProofAlgorithms)
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err = parsed.UnsafeClaimsWithoutVerification(&claims); err != nil {
		t.Fatal(err)
	}
	if _, ok := claims["ath"]; ok {
		t.Errorf("claims = %v, want no ath", claims)
	}
	if claims["htu"] != "https://auth.kumi.test/api/login/oauth/access_token" || claims["htm"] != http.MethodPost {
		t.Errorf("claims = %v", claims)
	}
}

func TestTheProofKeySurvivesEncoding(t *testing.T) {
	key, err := GenerateProofKey()
	if err != nil {
		t.Fatal(err)
	}
	der, err := EncodeProofKey(key)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeProofKey(der)
	if err != nil {
		t.Fatal(err)
	}
	if !decoded.Equal(key) {
		t.Fatal("decoded key differs")
	}
	if _, err = DecodeProofKey([]byte("garbage")); err == nil {
		t.Fatal("garbage decoded")
	}
}

func TestSignProofRefusesARelativeURI(t *testing.T) {
	if _, err := newTestProofSigner(t).SignProof(http.MethodGet, "/kura/v1/ledgers", "t"); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("err = %v", err)
	}
}
