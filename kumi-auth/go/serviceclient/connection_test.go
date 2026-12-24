package serviceclient

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const testApp = "kura-connection"

// tokenEndpoint answers a token named after the app that asks and how many it got.
type tokenEndpoint struct {
	*httptest.Server

	tokenType string
	refused   atomic.Bool

	mu     sync.Mutex
	issued map[string]int
	proofs []string
	held   map[string]chan struct{}
}

func startTokenEndpoint(t *testing.T) *tokenEndpoint {
	t.Helper()
	e := &tokenEndpoint{tokenType: "DPoP", issued: map[string]int{}, held: map[string]chan struct{}{}}
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clientID := r.FormValue("client_id")
		e.mu.Lock()
		e.issued[clientID]++
		e.proofs = append(e.proofs, r.Header.Get("DPoP"))
		held := e.held[clientID]
		e.mu.Unlock()
		if held != nil {
			<-held
		}
		if e.refused.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"invalid_client"}`)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"`+clientID+`","token_type":"`+e.tokenType+`","expires_in":300}`)
	}))
	t.Cleanup(e.Close)
	return e
}

func (e *tokenEndpoint) countIssued(clientID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.issued[clientID]
}

// hold makes the endpoint wait before it answers clientID, until release.
func (e *tokenEndpoint) hold(t *testing.T, clientID string) (release func()) {
	t.Helper()
	gate := make(chan struct{})
	e.mu.Lock()
	e.held[clientID] = gate
	e.mu.Unlock()
	release = sync.OnceFunc(func() {
		e.mu.Lock()
		delete(e.held, clientID)
		e.mu.Unlock()
		close(gate)
	})
	t.Cleanup(release)
	return release
}

func newConnectionClient(t *testing.T, e *tokenEndpoint) (*Client, *clock.Fake) {
	t.Helper()
	ring, _, now := newRing(t)
	client, err := NewClient(Config{TenantApp: testApp, Issuer: testIssuer, TokenURL: e.URL + "/token", TokenProofURL: testIssuer + "/token",
		Audience: "mamori", Scopes: []string{"mamori:decisions:write"}, DPoP: true}, ring, WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatal(err)
	}
	return client, now
}

func inTenant(t *testing.T) (ctx context.Context, clientID string) {
	t.Helper()
	id := ids.NewV7()
	return tenancy.WithTenant(t.Context(), tenancy.Tenant{ID: id}), id.String() + "." + testApp
}

func readProof(t *testing.T, raw string) map[string]any {
	t.Helper()
	proof, err := jwt.ParseSigned(raw, auth.ProofAlgorithms)
	if err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{}
	if err = proof.Claims(proof.Headers[0].JSONWebKey, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

func TestEachTenantHasItsOwnToken(t *testing.T) {
	e := startTokenEndpoint(t)
	client, _ := newConnectionClient(t, e)
	acme, acmeID := inTenant(t)
	other, otherID := inTenant(t)
	for range 2 {
		for ctx, want := range map[context.Context]string{acme: acmeID, other: otherID} {
			if token, err := client.ReadToken(ctx); err != nil || token != want {
				t.Fatalf("token = %q, %v, want %s", token, err, want)
			}
		}
	}
	if e.countIssued(acmeID) != 1 || e.countIssued(otherID) != 1 {
		t.Fatalf("issued = %v", e.issued)
	}
	if _, err := client.ReadToken(t.Context()); !errs.HasCode(err, errs.TenantNotResolved) {
		t.Fatalf("without a tenant: %v", err)
	}
}

func TestATenantThatWaitsForKagiDelaysNobodyElse(t *testing.T) {
	e := startTokenEndpoint(t)
	client, _ := newConnectionClient(t, e)
	slow, slowID := inTenant(t)
	fast, fastID := inTenant(t)
	release := e.hold(t, slowID)
	answered := make(chan error, 10)
	for range cap(answered) {
		go func() {
			_, err := client.ReadToken(slow)
			answered <- err
		}()
	}
	if token, err := client.ReadToken(fast); err != nil || token != fastID {
		t.Fatalf("token = %q, %v", token, err)
	}
	hurried, cancel := context.WithTimeout(slow, 10*time.Millisecond)
	defer cancel()
	if _, err := client.ReadToken(hurried); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a caller out of time: %v", err)
	}
	release()
	for range cap(answered) {
		if err := <-answered; err != nil {
			t.Fatal(err)
		}
	}
	if got := e.countIssued(slowID); got != 1 {
		t.Fatalf("Kagi was asked %d times, want once for all", got)
	}
}

func TestASlowKagiDelaysNobodyWithAValidToken(t *testing.T) {
	e := startTokenEndpoint(t)
	client, now := newConnectionClient(t, e)
	ctx, clientID := inTenant(t)
	if _, err := client.ReadToken(ctx); err != nil {
		t.Fatal(err)
	}
	now.Advance(271 * time.Second)
	e.hold(t, clientID)
	hurried, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for range 100 {
		if token, err := client.ReadToken(hurried); err != nil || token != clientID {
			t.Fatalf("token = %q, %v", token, err)
		}
	}
}

func TestKagiIsNotAskedAgainRightAfterARefusal(t *testing.T) {
	e := startTokenEndpoint(t)
	client, now := newConnectionClient(t, e)
	ctx, clientID := inTenant(t)
	e.refused.Store(true)
	for range 5 {
		if _, err := client.ReadToken(ctx); err == nil || !strings.Contains(err.Error(), "invalid_client") {
			t.Fatalf("got %v", err)
		}
	}
	if got := e.countIssued(clientID); got != 1 {
		t.Fatalf("Kagi was asked %d times", got)
	}
	e.refused.Store(false)
	now.Advance(retryWait)
	if _, err := client.ReadToken(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestEachRequestProvesTheKeyOfTheToken(t *testing.T) {
	e := startTokenEndpoint(t)
	client, now := newConnectionClient(t, e)
	proofs, err := auth.NewProofVerifier(auth.ProofConfig{}, auth.WithProofClock(now))
	if err != nil {
		t.Fatal(err)
	}
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, isBound := strings.CutPrefix(r.Header.Get("Authorization"), "DPoP ")
		if checkErr := proofs.Check(r, token, client.proofs.ReadThumbprint()); !isBound || checkErr != nil {
			t.Errorf("%q: %v", r.Header.Get("Authorization"), checkErr)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer service.Close()
	calls, err := client.NewHTTPClient(service.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ := inTenant(t)
	for range 2 {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, service.URL+"/mamori/v1/decisions?x=1", strings.NewReader("{}"))
		if reqErr != nil {
			t.Fatal(reqErr)
		}
		resp, callErr := calls.Do(req)
		if callErr != nil {
			t.Fatal(callErr)
		}
		_ = resp.Body.Close()
	}
	claims := readProof(t, e.proofs[0])
	if claims["htu"] != testIssuer+"/token" || claims["htm"] != http.MethodPost || claims["ath"] != nil {
		t.Fatalf("the proof for Kagi = %v", claims)
	}
}

func TestATokenThatIsNotBoundIsRefused(t *testing.T) {
	e := startTokenEndpoint(t)
	e.tokenType = "Bearer"
	client, _ := newConnectionClient(t, e)
	ctx, _ := inTenant(t)
	if _, err := client.ReadToken(ctx); err == nil || !strings.Contains(err.Error(), "not one bound to the DPoP key") {
		t.Fatalf("got %v", err)
	}
}

func TestAClientIsOfOneAppOrOfTheTenants(t *testing.T) {
	ring, _, _ := newRing(t)
	cfg := Config{ClientID: "a", TenantApp: "b", Issuer: "c", TokenURL: "d", Audience: "e", Scopes: []string{"f"}}
	if _, err := NewClient(cfg, ring); err == nil {
		t.Fatal("both the client id and the tenant app")
	}
}
