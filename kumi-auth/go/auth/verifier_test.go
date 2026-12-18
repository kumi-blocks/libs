package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

func TestVerifyExposesIssuerExpiryNameAndTokenID(t *testing.T) {
	ec := newES256Signer(t, testKeyID(2))
	v := newTestVerifier(t, NewStaticKeySet(ec.toJWK()))
	spec := defaultSpec()
	spec.name = "Ana Lima"
	spec.jti = "token-1"
	claims, err := v.Verify(context.Background(), ec.sign(t, spec))
	if err != nil {
		t.Fatal(err)
	}
	if claims.Name != "Ana Lima" || claims.TokenID != "token-1" || claims.Issuer != testIssuer || !claims.ExpiresAt.Equal(testNow.Add(time.Hour)) {
		t.Fatalf("claims = %+v", claims)
	}
	claims, err = v.Verify(context.Background(), ec.sign(t, defaultSpec()))
	if err != nil {
		t.Fatal(err)
	}
	if claims.Name != "" || claims.TokenID != "" {
		t.Fatalf("claims without name and jti = %+v", claims)
	}
}

func TestVerifyRejectsKeyOfAnotherAlgorithm(t *testing.T) {
	ec := newES256Signer(t, testKeyID(1))
	jwk := ec.toJWK()
	jwk.Algorithm = string(jose.EdDSA)
	v := newTestVerifier(t, NewStaticKeySet(jwk))
	if _, err := v.Verify(context.Background(), ec.sign(t, defaultSpec())); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("want KUMI-0002, got %v", err)
	}
}

func TestVerifyRejectsEncryptionKeys(t *testing.T) {
	ed := newES256Signer(t, testKeyID(1))
	jwk := ed.toJWK()
	jwk.Use = "enc"
	v := newTestVerifier(t, NewStaticKeySet(jwk))
	if _, err := v.Verify(context.Background(), ed.sign(t, defaultSpec())); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("want KUMI-0002, got %v", err)
	}
}

func TestVerifyRejectsMultipleSignatures(t *testing.T) {
	ed := newES256Signer(t, testKeyID(1))
	signer, err := jose.NewMultiSigner([]jose.SigningKey{
		{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: ed.key, KeyID: testKeyID(1)}},
		{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: ed.key, KeyID: testKeyID(1)}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := signer.Sign([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw := obj.FullSerialize()
	v := newTestVerifier(t, NewStaticKeySet(ed.toJWK()))
	if _, err := v.Verify(context.Background(), raw); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("want KUMI-0002, got %v", err)
	}
}

type revokedSubject string

func (r revokedSubject) IsRevoked(c Claims) bool { return c.Subject == string(r) }

func TestVerifyRejectsRevokedTokens(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	v, err := NewVerifier(NewStaticKeySet(signer.toJWK()), testIssuer, testAudience, testLeeway, WithVerifierClock(clock.NewFake(testNow)), WithRevocations(revokedSubject("user-revoked")))
	if err != nil {
		t.Fatal(err)
	}
	revoked := defaultSpec()
	revoked.subject = "user-revoked"
	_, err = v.Verify(context.Background(), signer.sign(t, revoked))
	if e, ok := errs.As(err); !ok || e.Code() != errs.Unauthenticated.Code || e.Detail() != "token revoked" {
		t.Fatalf("want KUMI-0002 token revoked, got %v", err)
	}
	claims, err := v.Verify(context.Background(), signer.sign(t, defaultSpec()))
	if err != nil || !claims.IssuedAt.Equal(testNow) {
		t.Fatalf("claims = %+v, err = %v", claims, err)
	}
}

func TestNewVerifierNeedsKeysIssuerAndAudience(t *testing.T) {
	keys := NewStaticKeySet()
	for _, tc := range []struct {
		keys          KeySet
		issuer, audie string
	}{{nil, "i", "a"}, {keys, "", "a"}, {keys, "i", ""}} {
		if _, err := NewVerifier(tc.keys, tc.issuer, tc.audie, 0); err == nil {
			t.Errorf("want error for %+v", tc)
		}
	}
}

func TestReadTIDNeedsVerifiedClaims(t *testing.T) {
	if _, ok := ReadTID(context.Background()); ok {
		t.Fatal("tid without claims")
	}
	ctx := WithClaims(context.Background(), Claims{TenantID: testTenant})
	if tid, ok := ReadTID(ctx); !ok || tid != testTenant.String() {
		t.Fatalf("tid = %q, %v", tid, ok)
	}
}

func signHS256(t *testing.T, secret []byte, kid string) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.HS256, Key: secret}, (&jose.SignerOptions{}).WithHeader("kid", kid))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(buildClaims(defaultSpec())).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func tamperPayload(t *testing.T, raw string) string {
	t.Helper()
	parts := strings.Split(raw, ".")
	spec := defaultSpec()
	spec.tid = "01990000-0000-7000-8000-00000000000b"
	payload := base64.RawURLEncoding.EncodeToString(mustMarshal(t, buildClaims(spec)))
	return parts[0] + "." + payload + "." + parts[2]
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
