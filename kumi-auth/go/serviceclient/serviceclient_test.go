package serviceclient

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
	"github.com/kumi-blocks/libs/kumi-keys/go/keys/keystest"
)

const (
	testRing     = "kanri-client"
	testClientID = "platform.kanri"
	testIssuer   = "https://kagi.test"
)

var testNow = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func newRing(t *testing.T) (*Ring, *keystest.Fake, *clock.Fake) {
	t.Helper()
	fake, now := keystest.New(), clock.NewFake(testNow)
	fake.SetNow(now.Now)
	ring, err := NewRing(fake, testRing, WithRingClock(now))
	if err != nil {
		t.Fatal(err)
	}
	if err = ring.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}
	return ring, fake, now
}

func readJWKS(t *testing.T, ring *Ring) jose.JSONWebKeySet {
	t.Helper()
	rec := httptest.NewRecorder()
	ring.NewJWKSHandler(slog.New(slog.DiscardHandler)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/jwks", nil))
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(rec.Body.Bytes(), &set); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("jwks answered %d: %v", rec.Code, err)
	}
	return set
}

// verifyAssertion answers the claims and the kid of an assertion signed by a key of the JWKS.
func verifyAssertion(t *testing.T, set jose.JSONWebKeySet, raw string, now time.Time) (map[string]any, string) {
	t.Helper()
	token, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		t.Fatal(err)
	}
	kid := token.Headers[0].KeyID
	found := set.Key(kid)
	if len(found) != 1 {
		t.Fatalf("the JWKS has no key %s", kid)
	}
	var standard jwt.Claims
	claims := map[string]any{}
	if err = token.Claims(found[0].Key, &standard, &claims); err != nil {
		t.Fatal(err)
	}
	if err = standard.Validate(jwt.Expected{Issuer: testClientID, Subject: testClientID, AnyAudience: jwt.Audience{testIssuer}, Time: now}); err != nil {
		t.Fatal(err)
	}
	return claims, kid
}

func TestTheAssertionIsVerifiedByThePublishedKeys(t *testing.T) {
	ring, _, now := newRing(t)
	extra := map[string]any{"client_ip": "203.0.113.7", "sub": "somebody else"}
	first, err := ring.SignAssertion(t.Context(), testClientID, []string{testIssuer}, extra)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ring.SignAssertion(t.Context(), testClientID, []string{testIssuer}, nil)
	if err != nil {
		t.Fatal(err)
	}
	claims, _ := verifyAssertion(t, readJWKS(t, ring), first, now.Now())
	other, _ := verifyAssertion(t, readJWKS(t, ring), second, now.Now())
	if claims["client_ip"] != "203.0.113.7" || claims["jti"] == other["jti"] || extra["sub"] != "somebody else" {
		t.Fatalf("claims = %v", claims)
	}
}

func TestANewKeyIsPublishedBeforeItSigns(t *testing.T) {
	ring, fake, now := newRing(t)
	sign := func() string {
		raw, err := ring.SignAssertion(t.Context(), testClientID, []string{testIssuer}, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, kid := verifyAssertion(t, readJWKS(t, ring), raw, now.Now())
		return kid
	}
	old := sign()
	now.Advance(time.Hour)
	rotated, err := fake.Rotate(t.Context(), testRing)
	if err != nil {
		t.Fatal(err)
	}
	now.Advance(versionsCacheTime)
	if kid := sign(); kid != old || len(readJWKS(t, ring).Keys) != 2 {
		t.Fatalf("signed with %s before the JWKS spread", kid)
	}
	now.Advance(PublishDelay)
	if kid := sign(); kid != rotated.KID {
		t.Fatalf("still signs with %s", kid)
	}
}

func TestTheRingAnswersItsFailures(t *testing.T) {
	if _, err := NewRing(nil, testRing); err == nil {
		t.Error("a ring without a signer")
	}
	ring, fake, now := newRing(t)
	fake.SetUnavailable(true)
	if _, err := ring.SignAssertion(t.Context(), testClientID, []string{testIssuer}, nil); !errors.Is(err, keys.ErrUnavailable) {
		t.Errorf("sign: %v", err)
	}
	now.Advance(time.Hour)
	rec := httptest.NewRecorder()
	ring.NewJWKSHandler(slog.New(slog.DiscardHandler)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/jwks", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("jwks answered %d", rec.Code)
	}
}

type kagi struct {
	*httptest.Server

	issued atomic.Int64
	broken atomic.Bool
}

func startKagi(t *testing.T, ring *Ring, now *clock.Fake) *kagi {
	t.Helper()
	k := &kagi{}
	k.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if k.broken.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":"temporarily_unavailable"}`)
			return
		}
		if r.FormValue("grant_type") != "client_credentials" || r.FormValue("client_id") != testClientID || r.FormValue("client_secret") != "" ||
			r.FormValue("audience") != "kagi" || r.FormValue("scope") != "kagi:tenants:apply" || r.FormValue("client_assertion_type") != assertionType {
			t.Errorf("form = %v", r.Form)
		}
		verifyAssertion(t, readJWKS(t, ring), r.FormValue("client_assertion"), now.Now())
		_, _ = io.WriteString(w, `{"access_token":"token-`+strconv.FormatInt(k.issued.Add(1), 10)+`","expires_in":300}`)
	}))
	t.Cleanup(k.Close)
	return k
}

func newClient(t *testing.T) (*Client, *kagi, *clock.Fake) {
	t.Helper()
	ring, _, now := newRing(t)
	k := startKagi(t, ring, now)
	client, err := NewClient(Config{ClientID: testClientID, Issuer: testIssuer, TokenURL: k.URL, Audience: "kagi", Scopes: []string{"kagi:tenants:apply"}}, ring,
		WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatal(err)
	}
	return client, k, now
}

// waitForRenewal waits for what a renewal in the background leaves.
func waitForRenewal(t *testing.T, client *Client, isDone func(grant) bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !isDone(client.readGrant(testClientID)); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the renewal did not end")
		}
	}
}

func TestTheTokenIsKeptUntilShortlyBeforeItExpires(t *testing.T) {
	client, k, now := newClient(t)
	expect := func(want string) {
		t.Helper()
		if token, err := client.ReadToken(t.Context()); err != nil || token != want {
			t.Fatalf("token = %q, %v, want %s", token, err, want)
		}
	}
	expect("token-1")
	now.Advance(4 * time.Minute)
	expect("token-1")
	now.Advance(31 * time.Second)
	k.broken.Store(true)
	expect("token-1")
	waitForRenewal(t, client, func(g grant) bool { return g.failure != nil })
	k.broken.Store(false)
	waitForRenewal(t, client, func(g grant) bool {
		now.Advance(retryWait / 100)
		if _, err := client.ReadToken(t.Context()); err != nil {
			t.Fatal(err)
		}
		return g.token == "token-2"
	})
	expect("token-2")
	now.Advance(6 * time.Minute)
	k.broken.Store(true)
	if _, err := client.ReadToken(t.Context()); err == nil || !strings.Contains(err.Error(), "502: temporarily_unavailable") {
		t.Fatalf("an expired token with Kagi down: %v", err)
	}
}

func TestTheHTTPClientAuthorizesOnlyItsService(t *testing.T) {
	client, _, _ := newClient(t)
	var seen []string
	status := http.StatusUnauthorized
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		w.WriteHeader(status)
	}))
	defer service.Close()
	calls, err := client.NewHTTPClient(service.URL)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		resp, callErr := calls.Get(service.URL + "/v1/tenants/1")
		if callErr != nil {
			t.Fatal(callErr)
		}
		_ = resp.Body.Close()
		status = http.StatusNoContent
	}
	if len(seen) != 2 || seen[0] != "Bearer token-1" || seen[1] != "Bearer token-2" {
		t.Fatalf("authorization = %v", seen)
	}
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the token left for another service") }))
	defer other.Close()
	resp, err := calls.Get(other.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("a request to another origin passed")
	}
	if _, err := client.NewHTTPClient("kagi"); err == nil {
		t.Error("an origin without a scheme")
	}
}

func TestNewClientNeedsItsSettings(t *testing.T) {
	ring, _, _ := newRing(t)
	if _, err := NewClient(Config{}, ring); err == nil || !strings.Contains(err.Error(), "client id") || !strings.Contains(err.Error(), "scopes") {
		t.Fatalf("got %v", err)
	}
	if _, err := NewClient(Config{ClientID: "a", Issuer: "b", TokenURL: "c", Audience: "d", Scopes: []string{"e"}}, nil); err == nil {
		t.Fatal("a client without a ring")
	}
}
