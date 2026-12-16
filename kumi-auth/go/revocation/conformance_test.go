package revocation

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"go.yaml.in/yaml/v3"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

type conformanceSuite struct {
	Now        time.Time `yaml:"now"`
	Issuer     string    `yaml:"issuer"`
	Audience   string    `yaml:"audience"`
	Leeway     string    `yaml:"leeway"`
	JWKS       string    `yaml:"jwks"`
	Revocation struct {
		Lookback string `yaml:"lookback"`
		Entries  []struct {
			TenantID  string    `yaml:"tenant_id"`
			Subject   string    `yaml:"subject"`
			ClientID  string    `yaml:"client_id"`
			NotBefore time.Time `yaml:"not_before"`
		} `yaml:"entries"`
		Tokens []struct {
			Name   string `yaml:"name"`
			Token  string `yaml:"token"`
			Expect struct {
				Code     string   `yaml:"code"`
				TID      string   `yaml:"tid"`
				Subject  string   `yaml:"sub"`
				ClientID string   `yaml:"client_id"`
				Scopes   []string `yaml:"scopes"`
			} `yaml:"expect"`
		} `yaml:"tokens"`
	} `yaml:"revocation"`
}

func TestConformanceRevocations(t *testing.T) {
	suite := loadConformanceSuite(t)
	fake := clock.NewFake(suite.Now)
	v, err := auth.NewVerifier(buildKeySet(t, suite.JWKS), suite.Issuer, suite.Audience, parseDuration(t, suite.Leeway), auth.WithVerifierClock(fake), auth.WithRevocations(buildRegistry(t, suite, fake)))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range suite.Revocation.Tokens {
		t.Run(tc.Name, func(t *testing.T) {
			claims, err := v.Verify(context.Background(), tc.Token)
			if tc.Expect.Code != "" {
				if e, ok := errs.As(err); !ok || string(e.Code()) != tc.Expect.Code {
					t.Fatalf("want %s, got %v", tc.Expect.Code, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if claims.TenantID.String() != tc.Expect.TID || claims.Subject != tc.Expect.Subject || claims.ClientID != tc.Expect.ClientID || !slices.Equal(claims.Scopes, tc.Expect.Scopes) {
				t.Fatalf("claims = %+v, want %+v", claims, tc.Expect)
			}
		})
	}
}

func loadConformanceSuite(t *testing.T) conformanceSuite {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "conformance", "tokens.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var suite conformanceSuite
	if err = yaml.Unmarshal(raw, &suite); err != nil {
		t.Fatal(err)
	}
	if len(suite.Revocation.Entries) == 0 || len(suite.Revocation.Tokens) == 0 {
		t.Fatal("empty revocation suite")
	}
	return suite
}

func buildKeySet(t *testing.T, jwks string) *auth.StaticKeySet {
	t.Helper()
	var keys jose.JSONWebKeySet
	if err := json.Unmarshal([]byte(jwks), &keys); err != nil {
		t.Fatal(err)
	}
	return auth.NewStaticKeySet(keys.Keys...)
}

func buildRegistry(t *testing.T, suite conformanceSuite, c clock.Clock) *Registry {
	t.Helper()
	registry := NewRegistry(parseDuration(t, suite.Revocation.Lookback), WithClock(c))
	for _, entry := range suite.Revocation.Entries {
		tenantID, err := ids.Parse(entry.TenantID)
		if err != nil {
			t.Fatal(err)
		}
		registry.Record(Revocation{TenantID: tenantID, Subject: entry.Subject, ClientID: entry.ClientID, NotBefore: entry.NotBefore})
	}
	return registry
}

func parseDuration(t *testing.T, raw string) time.Duration {
	t.Helper()
	d, err := time.ParseDuration(raw)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
