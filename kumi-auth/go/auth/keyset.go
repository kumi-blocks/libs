package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

var AllowedAlgorithms = []jose.SignatureAlgorithm{jose.EdDSA, jose.ES256}

var (
	ErrUnknownKey      = errors.New("no key for kid")
	ErrKeysUnavailable = errors.New("signing keys unavailable")
)

const (
	maxJWKSBytes        = 1 << 20
	firstFetchRetryWait = time.Second
)

type KeySet interface {
	FindKey(ctx context.Context, kid string, alg jose.SignatureAlgorithm) (jose.JSONWebKey, error)
}

type StaticKeySet struct {
	keys jose.JSONWebKeySet
}

func NewStaticKeySet(keys ...jose.JSONWebKey) *StaticKeySet {
	return &StaticKeySet{keys: jose.JSONWebKeySet{Keys: keys}}
}

func (s *StaticKeySet) FindKey(_ context.Context, kid string, alg jose.SignatureAlgorithm) (jose.JSONWebKey, error) {
	return selectKey(s.keys, kid, alg)
}

type RemoteKeySet struct {
	url          string
	client       *http.Client
	clock        clock.Clock
	refreshEvery time.Duration
	minWait      time.Duration

	mu        sync.Mutex
	keys      jose.JSONWebKeySet
	fetchedAt time.Time
	triedAt   time.Time
	lastErr   error
}

type RemoteOption func(*RemoteKeySet)

func WithHTTPClient(c *http.Client) RemoteOption {
	return func(r *RemoteKeySet) { r.client = c }
}

func WithClock(c clock.Clock) RemoteOption {
	return func(r *RemoteKeySet) { r.clock = c }
}

func WithRefresh(every, minWait time.Duration) RemoteOption {
	return func(r *RemoteKeySet) {
		r.refreshEvery = every
		r.minWait = minWait
	}
}

func NewRemoteKeySet(url string, opts ...RemoteOption) *RemoteKeySet {
	r := &RemoteKeySet{
		url:          url,
		client:       &http.Client{Timeout: 5 * time.Second},
		clock:        clock.System(),
		refreshEvery: 10 * time.Minute,
		minWait:      30 * time.Second,
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

func (r *RemoteKeySet) FindKey(ctx context.Context, kid string, alg jose.SignatureAlgorithm) (jose.JSONWebKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock.Now()
	stale := r.fetchedAt.IsZero() || now.Sub(r.fetchedAt) >= r.refreshEvery
	if stale && r.canRetry(now) {
		r.refreshLocked(ctx, now)
	}
	key, err := selectKey(r.keys, kid, alg)
	if errors.Is(err, ErrUnknownKey) && r.canRetry(now) {
		r.refreshLocked(ctx, now)
		key, err = selectKey(r.keys, kid, alg)
	}
	if err != nil && r.fetchedAt.IsZero() {
		return jose.JSONWebKey{}, fmt.Errorf("%w: %w", ErrKeysUnavailable, r.lastErr)
	}
	return key, err
}

func (r *RemoteKeySet) Invalidate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.keys = jose.JSONWebKeySet{}
	r.fetchedAt = time.Time{}
	r.triedAt = time.Time{}
}

// Refresh fetches the JWKS without holding the lock, so lookups keep using the current keys while it runs.
// A gateway calls it in the background to keep the keys fresh and off the request path.
func (r *RemoteKeySet) Refresh(ctx context.Context) error {
	now := r.clock.Now()
	keys, err := r.fetchKeys(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.triedAt = now
	r.lastErr = err
	if err != nil {
		return err
	}
	r.keys = keys
	r.fetchedAt = now
	return nil
}

func (r *RemoteKeySet) canRetry(now time.Time) bool {
	wait := r.minWait
	if r.fetchedAt.IsZero() {
		wait = min(wait, firstFetchRetryWait)
	}
	return r.triedAt.IsZero() || now.Sub(r.triedAt) >= wait
}

func (r *RemoteKeySet) refreshLocked(ctx context.Context, now time.Time) {
	r.triedAt = now
	keys, err := r.fetchKeys(ctx)
	r.lastErr = err
	if err != nil {
		return
	}
	r.keys = keys
	r.fetchedAt = now
}

func (r *RemoteKeySet) fetchKeys(ctx context.Context) (jose.JSONWebKeySet, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return jose.JSONWebKeySet{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return jose.JSONWebKeySet{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return jose.JSONWebKeySet{}, fmt.Errorf("fetch jwks: status %d", resp.StatusCode)
	}
	var keys jose.JSONWebKeySet
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJWKSBytes)).Decode(&keys); err != nil {
		return jose.JSONWebKeySet{}, fmt.Errorf("decode jwks: %w", err)
	}
	return keys, nil
}

func selectKey(set jose.JSONWebKeySet, kid string, alg jose.SignatureAlgorithm) (jose.JSONWebKey, error) {
	if kid == "" {
		return jose.JSONWebKey{}, errors.New("token has no kid")
	}
	for _, key := range set.Key(kid) {
		if matchesAlgorithm(key, alg) {
			return key.Public(), nil
		}
	}
	return jose.JSONWebKey{}, fmt.Errorf("%w %q and alg %s", ErrUnknownKey, kid, alg)
}

func matchesAlgorithm(key jose.JSONWebKey, alg jose.SignatureAlgorithm) bool {
	if key.Use != "" && key.Use != "sig" {
		return false
	}
	if key.Algorithm != "" && key.Algorithm != string(alg) {
		return false
	}
	switch k := key.Public().Key.(type) {
	case ed25519.PublicKey:
		return alg == jose.EdDSA
	case *ecdsa.PublicKey:
		return (alg == jose.ES256 && k.Curve == elliptic.P256()) || (alg == jose.ES384 && k.Curve == elliptic.P384())
	case *rsa.PublicKey:
		return (alg == jose.RS256 || alg == jose.PS256) && k.N.BitLen() >= minRSAKeyBits
	default:
		return false
	}
}
