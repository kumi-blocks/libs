// Package serviceclient is how a service of Kumi proves who it is to Kagi and calls another service: it signs a
// private_key_jwt (RFC 7523) with a ring of kumi-keys, publishes the public part as a JWKS, and gets the access token
// that carries kumi_caller service:<name> (ADR 42 section 3).
package serviceclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-keys/go/keys"
)

const (
	assertionLifetime = time.Minute
	versionsCacheTime = time.Minute
	// PublishDelay is how long a new key is only published before the ring signs with it: every replica of the service
	// serves it by then, and Kagi asks the JWKS again for a kid it does not know.
	PublishDelay = 5 * time.Minute
)

// Ring signs the client assertions of a service and publishes the keys that verify them. To rotate, add a version to
// the ring: it is published at once, signs after PublishDelay, and the old one may leave the ring once its last
// assertion and the JWKS cache of Kagi expired.
type Ring struct {
	name   string
	signer keys.Signer
	clock  clock.Clock

	mu       sync.Mutex
	versions []keys.SigningKeyVersion
	readAt   time.Time
}

type RingOption func(*Ring)

func WithRingClock(c clock.Clock) RingOption {
	return func(r *Ring) { r.clock = c }
}

func NewRing(signer keys.Signer, name string, opts ...RingOption) (*Ring, error) {
	if signer == nil || name == "" {
		return nil, errors.New("serviceclient: the ring needs a signer and a name")
	}
	r := &Ring{name: name, signer: signer, clock: clock.System()}
	for _, opt := range opts {
		opt(r)
	}
	return r, nil
}

// Ensure creates the ring on the first start, where the key provider allows it.
func (r *Ring) Ensure(ctx context.Context) error { return r.signer.EnsureRing(ctx, r.name, keys.ES256) }

// SignAssertion signs a client assertion of clientID for audience, the issuer or the token endpoint of Kagi. extra are
// more claims; they never replace the ones of the assertion.
func (r *Ring) SignAssertion(ctx context.Context, clientID string, audience []string, extra map[string]any) (string, error) {
	version, err := r.readSigningVersion(ctx)
	if err != nil {
		return "", err
	}
	now := r.clock.Now()
	claims := maps.Clone(extra)
	if claims == nil {
		claims = map[string]any{}
	}
	maps.Copy(claims, map[string]any{"iss": clientID, "sub": clientID, "aud": audience, "jti": ids.NewV7().String(),
		"iat": now.Unix(), "exp": now.Add(assertionLifetime).Unix()})
	head, err := json.Marshal(map[string]string{"alg": string(keys.ES256), "kid": version.KID, "typ": "JWT"})
	if err != nil {
		return "", fmt.Errorf("serviceclient: %w", err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("serviceclient: %w", err)
	}
	input := base64.RawURLEncoding.EncodeToString(head) + "." + base64.RawURLEncoding.EncodeToString(payload)
	signature, err := r.signer.Sign(ctx, r.name, version.KID, []byte(input))
	if err != nil {
		return "", fmt.Errorf("serviceclient: sign with the ring %s: %w", r.name, err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// readSigningVersion answers the newest key published for PublishDelay, else the oldest one.
func (r *Ring) readSigningVersion(ctx context.Context) (keys.SigningKeyVersion, error) {
	versions, err := r.listVersions(ctx)
	if err != nil {
		return keys.SigningKeyVersion{}, err
	}
	published := r.clock.Now().Add(-PublishDelay)
	for _, version := range slices.Backward(versions) {
		if !version.CreatedAt.After(published) {
			return version, nil
		}
	}
	return versions[0], nil
}

// listVersions answers the keys from the oldest to the newest, never none.
func (r *Ring) listVersions(ctx context.Context) ([]keys.SigningKeyVersion, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.versions) > 0 && r.clock.Now().Sub(r.readAt) < versionsCacheTime {
		return r.versions, nil
	}
	versions, err := r.signer.ListVersions(ctx, r.name)
	if err != nil {
		return nil, fmt.Errorf("serviceclient: read the ring %s: %w", r.name, err)
	}
	if len(versions) == 0 {
		return nil, fmt.Errorf("serviceclient: the ring %s has no key", r.name)
	}
	slices.SortStableFunc(versions, func(a, b keys.SigningKeyVersion) int { return a.CreatedAt.Compare(b.CreatedAt) })
	r.versions, r.readAt = versions, r.clock.Now()
	return versions, nil
}

// ListKeys is the JWKS Kagi reads to trust the assertions.
func (r *Ring) ListKeys(ctx context.Context) (jose.JSONWebKeySet, error) {
	versions, err := r.listVersions(ctx)
	if err != nil {
		return jose.JSONWebKeySet{}, err
	}
	set := jose.JSONWebKeySet{Keys: make([]jose.JSONWebKey, 0, len(versions))}
	for _, version := range versions {
		set.Keys = append(set.Keys, jose.JSONWebKey{Key: version.PublicKey, KeyID: version.KID, Algorithm: string(keys.ES256), Use: "sig"})
	}
	return set, nil
}

// NewJWKSHandler serves ListKeys. The route takes no token: it goes outside the middleware.
func (r *Ring) NewJWKSHandler(logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		set, err := r.ListKeys(req.Context())
		if err != nil {
			logger.ErrorContext(req.Context(), "client keys unavailable", "error", err)
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/jwk-set+json")
		w.Header().Set("Cache-Control", "public, max-age=60")
		if err := json.NewEncoder(w).Encode(set); err != nil {
			logger.WarnContext(req.Context(), "write response failed", "error", err)
		}
	})
}
