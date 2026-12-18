package authtest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

func TestSetTokenSignsTheTenantAndScopes(t *testing.T) {
	tenantID := ids.NewV7()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	SetToken(req, tenantID, "kura:transactions:write")

	scheme, token, _ := strings.Cut(req.Header.Get("Authorization"), " ")
	if scheme != "Bearer" {
		t.Fatalf("authorization = %q", req.Header.Get("Authorization"))
	}
	claims, err := NewVerifier().Verify(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.TenantID != tenantID || !slices.Equal(claims.Scopes, []string{"kura:transactions:write"}) {
		t.Fatalf("claims = %+v", claims)
	}
}

func TestAnotherIssuerIsNotTrusted(t *testing.T) {
	raw := NewIssuer().SignToken(Token{TenantID: ids.NewV7()})
	if _, err := NewVerifier().Verify(context.Background(), raw); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("want KUMI-0002, got %v", err)
	}
}

func TestSignTokenOverrides(t *testing.T) {
	issuer := Default()
	expired := issuer.SignToken(Token{TenantID: ids.NewV7(), ExpiresAt: time.Now().Add(-time.Hour)})
	wrongAudience := issuer.SignToken(Token{TenantID: ids.NewV7(), Audience: "other"})
	for name, raw := range map[string]string{"expired": expired, "wrong audience": wrongAudience} {
		if _, err := issuer.NewVerifier().Verify(context.Background(), raw); !errs.HasCode(err, errs.Unauthenticated) {
			t.Errorf("%s: want KUMI-0002, got %v", name, err)
		}
	}
}

func TestSignTokenCarriesTheName(t *testing.T) {
	issuer := Default()
	claims, err := issuer.NewVerifier().Verify(context.Background(), issuer.SignToken(Token{TenantID: ids.NewV7(), Name: "Ana Souza"}))
	if err != nil || claims.Name != "Ana Souza" {
		t.Fatalf("claims = %+v, %v", claims, err)
	}
}

func TestSetAuthEnvServesTheIssuerKey(t *testing.T) {
	SetAuthEnv(t)
	resp, err := http.Get(os.Getenv("AUTH_JWKS_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var keys jose.JSONWebKeySet
	if err = json.NewDecoder(resp.Body).Decode(&keys); err != nil || len(keys.Keys) != 1 || len(keys.Key(Default().kid)) != 1 {
		t.Fatalf("keys = %+v, err = %v", keys, err)
	}
	if os.Getenv("AUTH_ISSUER") != IssuerURL || os.Getenv("AUTH_AUDIENCE") != Audience || os.Getenv("AUTH_JWKS_MIN_REFRESH_WAIT") != "0s" {
		t.Fatal("issuer or audience not set")
	}
}

func TestEveryTenantIsSignedWithTheSameOpaqueKid(t *testing.T) {
	issuer := NewIssuer()
	if issuer.kid != BuildKeyID(&issuer.key.PublicKey) || !strings.HasPrefix(issuer.kid, "authtest-") || issuer.kid == NewIssuer().kid {
		t.Fatalf("kid = %s", issuer.kid)
	}
	verifier := issuer.NewVerifier()
	for _, tenantID := range []ids.UUID{ids.NewV7(), ids.NewV7()} {
		claims, err := verifier.Verify(context.Background(), issuer.SignToken(Token{TenantID: tenantID}))
		if err != nil || claims.TenantID != tenantID {
			t.Fatalf("claims = %+v, err = %v", claims, err)
		}
	}
}

func TestFindKeyAnswersOnlyTheIssuerKid(t *testing.T) {
	issuer := Default()
	if _, err := issuer.FindKey(context.Background(), "authtest", jose.ES256); err == nil {
		t.Error("want no key for another kid")
	}
	if _, err := issuer.FindKey(context.Background(), issuer.kid, jose.EdDSA); err == nil {
		t.Error("want no key for EdDSA")
	}
	if key, err := issuer.FindKey(context.Background(), issuer.kid, jose.ES256); err != nil || key.Key == nil {
		t.Fatalf("key = %+v, err = %v", key, err)
	}
}

type revokedBefore time.Time

func (r revokedBefore) IsRevoked(c auth.Claims) bool { return c.IssuedAt.Before(time.Time(r)) }

func TestVerifierRejectsRevokedTokens(t *testing.T) {
	verifier := NewVerifier(auth.WithRevocations(revokedBefore(time.Now().Add(-time.Minute))))
	tenantID := ids.NewV7()
	revoked := Default().SignToken(Token{TenantID: tenantID, IssuedAt: time.Now().Add(-2 * time.Minute)})
	if _, err := verifier.Verify(context.Background(), revoked); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("want KUMI-0002, got %v", err)
	}
	if _, err := verifier.Verify(context.Background(), BuildToken(tenantID)); err != nil {
		t.Fatal(err)
	}
}
