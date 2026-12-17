package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

// ProofType is the typ header of a DPoP proof (RFC 9449).
const ProofType = "dpop+jwt"

const (
	DefaultProofWindow = 60 * time.Second
	maxProofWindow     = 5 * time.Minute
	maxProofIDLength   = 256
)

var ProofAlgorithms = []jose.SignatureAlgorithm{jose.ES256}

type ProofConfig struct {
	// Origins are the public origins the clients call, such as https://api.kumi.example. Empty, the origin of the
	// proof must carry the Host of the request.
	Origins []string
	// Window is how far the iat of a proof may be from the clock, both ways.
	Window time.Duration
}

// ProofVerifier checks the DPoP proof of a request against the access token it comes with. It remembers each proof
// for the time it is acceptable, so the same proof is refused the second time on this replica.
type ProofVerifier struct {
	origins map[string]bool
	window  time.Duration
	clock   clock.Clock
	replay  *replayCache
}

type ProofOption func(*ProofVerifier)

func WithProofClock(c clock.Clock) ProofOption {
	return func(p *ProofVerifier) { p.clock = c }
}

func NewProofVerifier(cfg ProofConfig, opts ...ProofOption) (*ProofVerifier, error) {
	window := cfg.Window
	if window == 0 {
		window = DefaultProofWindow
	}
	if window < 0 || window > maxProofWindow {
		return nil, fmt.Errorf("auth: the DPoP proof window must be between 0 and %s", maxProofWindow)
	}
	origins := map[string]bool{}
	for _, o := range cfg.Origins {
		origin, err := normalizeOrigin(strings.TrimSpace(o))
		if err != nil {
			return nil, fmt.Errorf("auth: DPoP origin %q: %w", o, err)
		}
		origins[origin] = true
	}
	p := &ProofVerifier{origins: origins, window: window, clock: clock.System()}
	for _, opt := range opts {
		opt(p)
	}
	p.replay = newReplayCache(2 * window)
	return p, nil
}

type confirmationClaims struct {
	Confirmation *struct {
		JKT string `json:"jkt"`
	} `json:"cnf"`
}

func (c confirmationClaims) readJKT() string {
	if c.Confirmation == nil {
		return ""
	}
	return c.Confirmation.JKT
}

type proofClaims struct {
	ID          string           `json:"jti"`
	Method      string           `json:"htm"`
	URI         string           `json:"htu"`
	IssuedAt    *jwt.NumericDate `json:"iat"`
	AccessToken string           `json:"ath"`
}

// Check verifies the proof of r for the access token raw, bound to the key whose thumbprint is jkt.
func (p *ProofVerifier) Check(r *http.Request, raw, jkt string) error {
	values := r.Header.Values("DPoP")
	if len(values) != 1 {
		return refuseProof("the request must carry exactly one DPoP proof")
	}
	proof, err := jwt.ParseSigned(values[0], ProofAlgorithms)
	if err != nil {
		return refuseProof("malformed DPoP proof or algorithm not allowed")
	}
	if len(proof.Headers) != 1 {
		return refuseProof("the DPoP proof must have exactly one signature")
	}
	header := proof.Headers[0]
	if typ, _ := header.ExtraHeaders[jose.HeaderType].(string); typ != ProofType {
		return refuseProof("the DPoP proof typ must be dpop+jwt")
	}
	key, err := readProofKey(header)
	if err != nil {
		return err
	}
	var claims proofClaims
	if err = proof.Claims(key.Key, &claims); err != nil {
		return refuseProof("invalid DPoP proof signature")
	}
	thumbprint, err := key.Thumbprint(crypto.SHA256)
	if err != nil {
		return refuseProof("the DPoP proof key has no thumbprint")
	}
	if subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(thumbprint)), []byte(jkt)) != 1 {
		return refuseProof("the DPoP proof key is not the key the token is bound to")
	}
	now := p.clock.Now()
	if err = p.checkClaims(r, raw, claims, now); err != nil {
		return err
	}
	if !p.replay.remember(jkt+"|"+claims.ID, now) {
		return refuseProof("the DPoP proof was already used")
	}
	return nil
}

func readProofKey(header jose.Header) (*jose.JSONWebKey, error) {
	key := header.JSONWebKey
	if key == nil || !key.Valid() || !key.IsPublic() {
		return nil, refuseProof("the DPoP proof must carry a public jwk")
	}
	public, ok := key.Key.(*ecdsa.PublicKey)
	if !ok || public.Curve != elliptic.P256() {
		return nil, refuseProof("the DPoP proof key must be a P-256 key")
	}
	return key, nil
}

func (p *ProofVerifier) checkClaims(r *http.Request, raw string, c proofClaims, now time.Time) error {
	if c.ID == "" || len(c.ID) > maxProofIDLength {
		return refuseProof("the DPoP proof must have a jti of at most 256 characters")
	}
	if c.Method != r.Method {
		return refuseProof("the DPoP proof htm is not the method of the request")
	}
	if err := p.checkURI(r, c.URI); err != nil {
		return err
	}
	if c.IssuedAt == nil {
		return refuseProof("the DPoP proof has no iat")
	}
	if age := now.Sub(c.IssuedAt.Time()); age > p.window || age < -p.window {
		return refuseProof("the DPoP proof iat is outside the accepted window")
	}
	hash := sha256.Sum256([]byte(raw))
	if subtle.ConstantTimeCompare([]byte(c.AccessToken), []byte(base64.RawURLEncoding.EncodeToString(hash[:]))) != 1 {
		return refuseProof("the DPoP proof ath is not the hash of the access token")
	}
	return nil
}

func (p *ProofVerifier) checkURI(r *http.Request, htu string) error {
	u, err := url.Parse(htu)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return refuseProof("the DPoP proof htu is not an absolute URI")
	}
	if u.EscapedPath() != r.URL.EscapedPath() {
		return refuseProof("the DPoP proof htu is not the path of the request")
	}
	origin, err := normalizeOrigin(u.Scheme + "://" + u.Host)
	if err != nil {
		return refuseProof("the DPoP proof htu has an invalid origin")
	}
	if len(p.origins) > 0 {
		if !p.origins[origin] {
			return refuseProof("the DPoP proof htu is not a public origin of this service")
		}
		return nil
	}
	if strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://") != normalizeHost(r.Host, u.Scheme) {
		return refuseProof("the DPoP proof htu is not the host of the request")
	}
	return nil
}

func normalizeOrigin(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", errors.New("the origin must be http or https")
	}
	if u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the origin must be scheme://host[:port]")
	}
	return scheme + "://" + normalizeHost(u.Host, scheme), nil
}

func normalizeHost(host, scheme string) string {
	host = strings.ToLower(host)
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		return host
	}
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		return h
	}
	return host
}

func refuseProof(detail string) error {
	return errs.Wrap(errs.Unauthenticated, &challenge{scheme: challengeDPoP, code: "invalid_dpop_proof"}, detail)
}

// replayCache keeps the proofs seen in two generations that turn every period, so a proof is remembered between
// one and two periods and the whole old generation is dropped at once.
type replayCache struct {
	mu       sync.Mutex
	period   time.Duration
	turnedAt time.Time
	current  map[string]struct{}
	previous map[string]struct{}
}

func newReplayCache(period time.Duration) *replayCache {
	return &replayCache{period: period, current: map[string]struct{}{}, previous: map[string]struct{}{}}
}

// remember answers false when the key was already seen.
func (c *replayCache) remember(key string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.turnLocked(now)
	if _, seen := c.current[key]; seen {
		return false
	}
	if _, seen := c.previous[key]; seen {
		return false
	}
	c.current[key] = struct{}{}
	return true
}

func (c *replayCache) turnLocked(now time.Time) {
	switch elapsed := now.Sub(c.turnedAt); {
	case c.turnedAt.IsZero():
		c.turnedAt = now
	case elapsed >= 2*c.period:
		c.current, c.previous, c.turnedAt = map[string]struct{}{}, map[string]struct{}{}, now
	case elapsed >= c.period:
		c.previous, c.current, c.turnedAt = c.current, map[string]struct{}{}, now
	}
}
