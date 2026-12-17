package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

type jwksServer struct {
	mu     sync.Mutex
	keys   []jose.JSONWebKey
	status int
	hits   atomic.Int32
	server *httptest.Server
}

func newJWKSServer(t *testing.T, keys ...jose.JSONWebKey) *jwksServer {
	t.Helper()
	s := &jwksServer{keys: keys, status: http.StatusOK}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.status != http.StatusOK {
			w.WriteHeader(s.status)
			return
		}
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: s.keys})
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *jwksServer) setKeys(keys ...jose.JSONWebKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys = keys
}

func (s *jwksServer) setStatus(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
}

func TestRemoteKeySetCachesAndRefreshesOnUnknownKid(t *testing.T) {
	first := newES256Signer(t, testKeyID(1))
	second := newES256Signer(t, testKeyID(2))
	srv := newJWKSServer(t, first.toJWK())
	fake := clock.NewFake(testNow)
	keys := NewRemoteKeySet(srv.server.URL, WithClock(fake), WithRefresh(10*time.Minute, 30*time.Second))
	v := newTestVerifier(t, keys)
	ctx := context.Background()

	for range 3 {
		if _, err := v.Verify(ctx, first.sign(t, defaultSpec())); err != nil {
			t.Fatal(err)
		}
	}
	if hits := srv.hits.Load(); hits != 1 {
		t.Fatalf("hits = %d, want the keys cached", hits)
	}

	srv.setKeys(first.toJWK(), second.toJWK())
	if _, err := v.Verify(ctx, second.sign(t, defaultSpec())); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("refresh before the min wait must not happen, got %v", err)
	}
	fake.Advance(31 * time.Second)
	if _, err := v.Verify(ctx, second.sign(t, defaultSpec())); err != nil {
		t.Fatalf("rotated key: %v", err)
	}
	if hits := srv.hits.Load(); hits != 2 {
		t.Fatalf("hits = %d", hits)
	}
}

func TestRemoteKeySetRefreshesWhenStaleAndKeepsKeysOnFailure(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	srv := newJWKSServer(t, signer.toJWK())
	fake := clock.NewFake(testNow)
	keys := NewRemoteKeySet(srv.server.URL, WithClock(fake), WithRefresh(time.Minute, time.Second), WithHTTPClient(srv.server.Client()))
	ctx := context.Background()
	if _, err := keys.FindKey(ctx, testKeyID(1), jose.ES256); err != nil {
		t.Fatal(err)
	}
	srv.setStatus(http.StatusInternalServerError)
	fake.Advance(2 * time.Minute)
	if _, err := keys.FindKey(ctx, testKeyID(1), jose.ES256); err != nil {
		t.Fatalf("cached key must survive a failed refresh: %v", err)
	}
	if hits := srv.hits.Load(); hits != 2 {
		t.Fatalf("hits = %d, want a refresh when stale", hits)
	}
}

func TestRemoteKeySetUnavailableBecomes503(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	srv := newJWKSServer(t)
	srv.setStatus(http.StatusServiceUnavailable)
	keys := NewRemoteKeySet(srv.server.URL, WithClock(clock.NewFake(testNow)))
	v := newTestVerifier(t, keys)
	_, err := v.Verify(context.Background(), signer.sign(t, defaultSpec()))
	if !errs.HasCode(err, errs.Unavailable) {
		t.Fatalf("want KUMI-0015, got %v", err)
	}
}

func TestRemoteKeySetRejectsBadDocuments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{not json"))
	}))
	defer srv.Close()
	for _, url := range []string{srv.URL, "http://127.0.0.1:1/jwks", "://bad"} {
		keys := NewRemoteKeySet(url)
		if _, err := keys.FindKey(context.Background(), testKeyID(1), jose.ES256); !errors.Is(err, ErrKeysUnavailable) {
			t.Errorf("%s: want ErrKeysUnavailable, got %v", url, err)
		}
	}
}

func TestStaticKeySetNeedsKid(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	if _, err := NewStaticKeySet(signer.toJWK()).FindKey(context.Background(), "", jose.ES256); err == nil {
		t.Fatal("want error without kid")
	}
}

func TestMatchesAlgorithmRejectsOtherKeyTypes(t *testing.T) {
	if matchesAlgorithm(jose.JSONWebKey{Key: []byte("secret")}, jose.ES256) {
		t.Fatal("symmetric key accepted")
	}
	ec := newES256Signer(t, testKeyID(1))
	if matchesAlgorithm(ec.toJWK(), jose.EdDSA) {
		t.Fatal("ecdsa key accepted for EdDSA")
	}
	ed := newEd25519Signer(t, testKeyID(2))
	if matchesAlgorithm(ed.toJWK(), jose.EdDSA) || matchesAlgorithm(ed.toJWK(), jose.ES256) {
		t.Fatal("ed25519 key accepted")
	}
}

func TestNewVerifierFromConfig(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	srv := newJWKSServer(t, signer.toJWK())
	cfg := Config{JWKSURL: srv.server.URL, Issuer: testIssuer, Audience: testAudience, Leeway: testLeeway, JWKSRefreshEvery: time.Minute, JWKSMinRefreshWait: time.Second}
	v, err := NewVerifierFromConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	spec := defaultSpec()
	expiry := time.Now().Add(time.Hour)
	spec.expiry = &expiry
	if _, err := v.Verify(context.Background(), signer.sign(t, spec)); err != nil {
		t.Fatal(err)
	}
	if _, err := NewVerifierFromConfig(Config{}); err == nil {
		t.Fatal("want error for empty config")
	}
}

func TestConfigValidate(t *testing.T) {
	ok := Config{JWKSURL: "http://x", Issuer: "i", Audience: "a", Leeway: time.Second}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, leeway := range []time.Duration{-time.Second, 10 * time.Minute} {
		bad := ok
		bad.Leeway = leeway
		if err := bad.Validate(); err == nil {
			t.Errorf("leeway %s accepted", leeway)
		}
	}
	if err := (Config{}).Validate(); err == nil {
		t.Fatal("empty config accepted")
	}
}

func TestRemoteKeySetRetriesTheFirstFetchSoon(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	srv := newJWKSServer(t, signer.toJWK())
	srv.setStatus(http.StatusServiceUnavailable)
	fake := clock.NewFake(testNow)
	keys := NewRemoteKeySet(srv.server.URL, WithClock(fake), WithRefresh(time.Hour, time.Minute))
	ctx := context.Background()
	if _, err := keys.FindKey(ctx, testKeyID(1), jose.ES256); !errors.Is(err, ErrKeysUnavailable) {
		t.Fatalf("want unavailable, got %v", err)
	}
	srv.setStatus(http.StatusOK)
	if _, err := keys.FindKey(ctx, testKeyID(1), jose.ES256); !errors.Is(err, ErrKeysUnavailable) {
		t.Fatalf("retry within a second must wait, got %v", err)
	}
	fake.Advance(time.Second)
	if _, err := keys.FindKey(ctx, testKeyID(1), jose.ES256); err != nil {
		t.Fatalf("first fetch must be retried after a second: %v", err)
	}
}

func TestRemoteKeySetInvalidateDropsTheCachedKeys(t *testing.T) {
	old := newES256Signer(t, testKeyID(1))
	srv := newJWKSServer(t, old.toJWK())
	fake := clock.NewFake(testNow)
	keys := NewRemoteKeySet(srv.server.URL, WithClock(fake), WithRefresh(time.Hour, time.Hour))
	v := newTestVerifier(t, keys)
	ctx := context.Background()
	if _, err := v.Verify(ctx, old.sign(t, defaultSpec())); err != nil {
		t.Fatal(err)
	}
	srv.setKeys(newES256Signer(t, testKeyID(2)).toJWK())
	if _, err := v.Verify(ctx, old.sign(t, defaultSpec())); err != nil {
		t.Fatalf("cached key must still work before the rotation event: %v", err)
	}
	keys.Invalidate()
	if _, err := v.Verify(ctx, old.sign(t, defaultSpec())); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("removed key must be rejected right after invalidation, got %v", err)
	}
	if hits := srv.hits.Load(); hits != 2 {
		t.Fatalf("hits = %d, want a fetch right after invalidation", hits)
	}
}

func TestRemoteKeySetRefreshKeepsLookupsOffTheNetwork(t *testing.T) {
	first := newES256Signer(t, testKeyID(1))
	second := newES256Signer(t, testKeyID(2))
	srv := newJWKSServer(t, first.toJWK())
	fake := clock.NewFake(testNow)
	keys := NewRemoteKeySet(srv.server.URL, WithClock(fake), WithRefresh(time.Minute, 30*time.Second))
	ctx := context.Background()
	if err := keys.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	srv.setKeys(first.toJWK(), second.toJWK())
	if err := keys.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.FindKey(ctx, testKeyID(1), jose.ES256); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.FindKey(ctx, testKeyID(2), jose.ES256); err != nil {
		t.Fatal(err)
	}
	if hits := srv.hits.Load(); hits != 2 {
		t.Fatalf("hits = %d, want only the two refreshes", hits)
	}
	srv.setStatus(http.StatusInternalServerError)
	if err := keys.Refresh(ctx); err == nil {
		t.Fatal("want the failed refresh reported")
	}
	if _, err := keys.FindKey(ctx, testKeyID(1), jose.ES256); err != nil {
		t.Fatalf("keys dropped after a failed refresh: %v", err)
	}
}
