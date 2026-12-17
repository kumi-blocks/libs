//go:build integration

package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	keycloakImage    = "quay.io/keycloak/keycloak:26.4.0"
	keycloakClient   = "kura-service"
	keycloakAudience = "kura"
)

type keycloak struct {
	baseURL string
}

func startKeycloak(t *testing.T) keycloak {
	t.Helper()
	ctx := context.Background()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        keycloakImage,
			Cmd:          []string{"start-dev", "--import-realm"},
			ExposedPorts: []string{"8080/tcp"},
			Files: []testcontainers.ContainerFile{
				{HostFilePath: "testdata/keycloak-byoc-realm.json", ContainerFilePath: "/opt/keycloak/data/import/byoc.json", FileMode: 0o644},
				{HostFilePath: "testdata/keycloak-other-realm.json", ContainerFilePath: "/opt/keycloak/data/import/other.json", FileMode: 0o644},
			},
			WaitingFor: wait.ForHTTP("/realms/other/.well-known/openid-configuration").WithPort("8080/tcp").WithStartupTimeout(3 * time.Minute),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := container.PortEndpoint(ctx, "8080/tcp", "http")
	if err != nil {
		t.Fatal(err)
	}
	return keycloak{baseURL: endpoint}
}

func (k keycloak) buildIssuer(realm string) string { return k.baseURL + "/realms/" + realm }

func (k keycloak) requestToken(t *testing.T, realm, scope string) string {
	t.Helper()
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {keycloakClient},
		"client_secret": {keycloakClient + "-test-secret"},
	}
	if scope != "" {
		form.Set("scope", scope)
	}
	resp, err := http.PostForm(k.buildIssuer(realm)+"/protocol/openid-connect/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error_description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || body.AccessToken == "" {
		t.Fatalf("token from realm %s: status %d %s", realm, resp.StatusCode, body.Error)
	}
	return body.AccessToken
}

func (k keycloak) buildVerifier(t *testing.T, realm string, opts ...VerifierOption) *Verifier {
	t.Helper()
	keys := NewRemoteKeySet(k.buildIssuer(realm) + "/protocol/openid-connect/certs")
	v, err := NewVerifier(keys, k.buildIssuer(realm), keycloakAudience, 30*time.Second, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestKeycloakTokensInSingleTenantMode(t *testing.T) {
	kc := startKeycloak(t)
	ctx := context.Background()
	v := kc.buildVerifier(t, "byoc", WithExternalIssuer("", nil, ""), WithSingleTenant(testTenant))

	raw := kc.requestToken(t, "byoc", "")
	parsed, err := jwt.ParseSigned(raw, ExternalAlgorithms)
	if err != nil {
		t.Fatal(err)
	}
	if header := parsed.Headers[0]; header.Algorithm != "RS256" || header.KeyID == "" {
		t.Fatalf("keycloak header = %+v", header)
	} else if _, ok := ParseKeyIDTenant(header.KeyID); ok {
		t.Fatalf("keycloak kid %q must not look like a kumi kid", header.KeyID)
	}

	claims, err := v.Verify(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if claims.TenantID != testTenant || claims.ClientID != keycloakClient || claims.Issuer != kc.buildIssuer("byoc") {
		t.Fatalf("claims = %+v", claims)
	}
	scoped := WithClaims(ctx, claims)
	if err = Require(scoped, "ledger:accounts:read"); err != nil {
		t.Fatalf("default client scope: %v", err)
	}
	if err = Require(scoped, "ledger:transactions:write"); !errs.HasCode(err, errs.InsufficientScope) {
		t.Fatalf("optional scope not requested: want KUMI-0004, got %v", err)
	}

	claims, err = v.Verify(ctx, kc.requestToken(t, "byoc", "ledger:transactions:write"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(claims.Scopes, "ledger:transactions:write") {
		t.Fatalf("requested scope missing: %v", claims.Scopes)
	}

	if _, err := v.Verify(ctx, kc.requestToken(t, "other", "")); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("token of another realm: want KUMI-0002, got %v", err)
	}

	strict := kc.buildVerifier(t, "byoc", WithSingleTenant(testTenant))
	if _, err := strict.Verify(ctx, kc.requestToken(t, "byoc", "")); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("kumi profile must keep rejecting external tokens: %v", err)
	}
}
