package guard

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-auth/go/revocation"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"github.com/kumi-blocks/libs/kumi-testkit/go/authtest"
)

const testPath = "/kura/v1/transactions"

var quiet = slog.New(slog.DiscardHandler)

type issuerKeys struct{ *authtest.Issuer }

func (issuerKeys) Refresh(context.Context) error { return nil }

func buildConfig(brokers ...string) Config {
	return Config{Auth: auth.Config{Issuer: authtest.IssuerURL, Audience: authtest.Audience}, Brokers: brokers}
}

func newServer(t *testing.T, g *Guard) http.Handler {
	t.Helper()
	policy, err := auth.NewRoutePolicy(map[string]auth.Scope{"POST " + testPath: {
		Name: "kura:transactions:write", Callers: []auth.Caller{auth.CallerPerson, auth.CallerApp}, Tenant: auth.ReachOwn,
	}})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("POST "+testPath, auth.NewMiddleware(g.Verifier(), policy, tenancy.IDResolver{}, quiet)(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))
	return mux
}

func post(server http.Handler, tenantID ids.UUID) int {
	r := httptest.NewRequest(http.MethodPost, testPath, nil)
	r.Host = "api.kumi.test"
	authtest.SetBoundToken(r, tenantID, "kura:transactions:write")
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, r)
	return rec.Code
}

func TestAServiceWithoutBrokersIsRefused(t *testing.T) {
	keys := WithKeySet(issuerKeys{authtest.Default()})
	if _, err := New(buildConfig(), quiet, keys); err == nil {
		t.Fatal("a guard without brokers was built")
	}
	for name, cfg := range map[string]Config{
		"brokers of the service":    buildConfig("127.0.0.1:1"),
		"brokers of the revocation": {Auth: buildConfig().Auth, Revocation: revocation.Config{Brokers: []string{"127.0.0.1:1"}}},
	} {
		g, err := New(cfg, quiet, keys)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err = g.Ready(t.Context()); !errors.Is(err, revocation.ErrNotCaughtUp) {
			t.Errorf("%s: ready before it read the revocations: %v", name, err)
		}
	}
}

func TestTheSettingsOfTheConfigReachTheMiddleware(t *testing.T) {
	for origin, want := range map[string]int{
		"":                       http.StatusNoContent,
		"http://api.kumi.test":   http.StatusNoContent,
		"http://other.kumi.test": http.StatusUnauthorized,
	} {
		cfg := buildConfig("127.0.0.1:1")
		if origin != "" {
			cfg.Auth.DPoPOrigins = []string{origin}
		}
		g, err := New(cfg, quiet, WithKeySet(issuerKeys{authtest.Default()}))
		if err != nil {
			t.Fatal(err)
		}
		if got := post(newServer(t, g), ids.NewV7()); got != want {
			t.Errorf("origins %q: status = %d, want %d", origin, got, want)
		}
	}
}

func TestTheRemoteKeysNeedAWholeConfig(t *testing.T) {
	if _, err := New(buildConfig("127.0.0.1:1"), quiet); err == nil {
		t.Fatal("a guard without AUTH_JWKS_URL was built")
	}
}
