package serviceclient

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"golang.org/x/sync/singleflight"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const (
	assertionType    = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	defaultTimeout   = 5 * time.Second
	maxResponseBytes = 1 << 20
	// renewBefore is how long before its expiry a token is replaced; a short token is replaced at half its life.
	renewBefore = 30 * time.Second
	// retryWait is how long the client waits after Kagi failed to ask it again for the same app.
	retryWait = time.Second

	schemeBearer = "Bearer"
	schemeDPoP   = "DPoP"
)

// Config names the service at Kagi. ClientID or TenantApp is required, never both, and so are Issuer, TokenURL, Audience
// and Scopes.
type Config struct {
	// ClientID is the app Kagi keeps for the service, <platform tenant>.<service>.
	ClientID string
	// TenantApp is the id of the app each customer has for the service, its connection (ADR 43 section 7). Each token is
	// then of the tenant in the context of the request, and a request without a tenant fails.
	TenantApp string
	// Issuer is the iss of the tokens of Kagi, the audience of the assertion.
	Issuer string
	// TokenURL is the token endpoint of Kagi, as the service reaches it.
	TokenURL string
	// Audience is the service to call, the aud of the access token, such as kagi.
	Audience string
	// Scopes are the ones to ask for; Kagi gives only those whose callers has the service.
	Scopes []string
	// DPoP binds the tokens to a key of this process and proves it in every request (RFC 9449), as a scope marked money
	// needs.
	DPoP bool
	// TokenProofURL is the token endpoint as Kagi names it, the htu of the proof there, when TokenURL is another address
	// of it, such as the one inside the cluster. Empty, it is TokenURL.
	TokenProofURL string
	Timeout       time.Duration
}

func (c Config) validate() error {
	var problems []error
	for name, value := range map[string]string{"issuer": c.Issuer, "token URL": c.TokenURL, "audience": c.Audience} {
		if value == "" {
			problems = append(problems, fmt.Errorf("serviceclient: the %s is required", name))
		}
	}
	if (c.ClientID == "") == (c.TenantApp == "") {
		problems = append(problems, errors.New("serviceclient: set either the client id or the tenant app"))
	}
	if len(c.Scopes) == 0 {
		problems = append(problems, errors.New("serviceclient: the scopes are required"))
	}
	return errors.Join(problems...)
}

// Client keeps an access token of the service for one audience, or one per tenant with TenantApp, and replaces it before
// it expires.
type Client struct {
	cfg    Config
	ring   *Ring
	http   *http.Client
	clock  clock.Clock
	logger *slog.Logger
	proofs *auth.ProofSigner

	renewals singleflight.Group

	mu     sync.Mutex
	grants map[string]grant
}

// grant is what Kagi last answered for one app. A failure stands until retryAt.
type grant struct {
	token     string
	renewAt   time.Time
	expiresAt time.Time

	failure error
	retryAt time.Time
}

func (g grant) isValid(now time.Time) bool { return g.token != "" && now.Before(g.expiresAt) }

type ClientOption func(*Client)

// WithTransport sets how the client reaches the token endpoint and the service to call, such as the
// app.NewTracedTransport of kumi-runtime, which keeps the trace in both.
func WithTransport(base http.RoundTripper) ClientOption {
	return func(c *Client) { c.http.Transport = base }
}

// WithLogger sets where a renewal that failed in the background is told; the default is slog.Default.
func WithLogger(logger *slog.Logger) ClientOption {
	return func(c *Client) { c.logger = logger }
}

func NewClient(cfg Config, ring *Ring, opts ...ClientOption) (*Client, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if ring == nil {
		return nil, errors.New("serviceclient: the client needs a ring")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	c := &Client{cfg: cfg, ring: ring, http: &http.Client{Timeout: cfg.Timeout, Transport: http.DefaultTransport}, clock: ring.clock,
		logger: slog.Default(), grants: map[string]grant{}}
	if cfg.DPoP {
		key, err := auth.GenerateProofKey()
		if err != nil {
			return nil, err
		}
		if c.proofs, err = auth.NewProofSigner(key, auth.WithProofSignerClock(c.clock)); err != nil {
			return nil, err
		}
	}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// ReadToken answers a valid access token. One about to expire is answered at once and replaced in the background, so a
// slow Kagi delays only who has no token yet, or one that expired unused. Each app has one request to Kagi at a time.
func (c *Client) ReadToken(ctx context.Context) (string, error) {
	clientID, err := c.readClientID(ctx)
	if err != nil {
		return "", err
	}
	return c.readToken(ctx, clientID)
}

func (c *Client) readClientID(ctx context.Context) (string, error) {
	if c.cfg.TenantApp == "" {
		return c.cfg.ClientID, nil
	}
	tenant, err := tenancy.Require(ctx)
	if err != nil {
		return "", fmt.Errorf("serviceclient: %w", err)
	}
	return tenant.ID.String() + "." + c.cfg.TenantApp, nil
}

func (c *Client) readToken(ctx context.Context, clientID string) (string, error) {
	c.mu.Lock()
	current, now := c.grants[clientID], c.clock.Now()
	isValid := current.isValid(now)
	isDue := isValid && !now.Before(current.renewAt)
	if isDue {
		current.renewAt = now.Add(retryWait)
		c.grants[clientID] = current
	}
	c.mu.Unlock()

	switch {
	case isDue:
		c.renew(ctx, clientID, current.token)
		return current.token, nil
	case isValid:
		return current.token, nil
	case now.Before(current.retryAt):
		return "", current.failure
	}
	select {
	case <-ctx.Done():
		return "", fmt.Errorf("serviceclient: wait for the token: %w", ctx.Err())
	case result := <-c.renew(ctx, clientID, current.token):
		if result.Err != nil {
			return "", result.Err
		}
		token, _ := result.Val.(string)
		return token, nil
	}
}

// renew asks Kagi for the token that replaces old, once for all who ask meanwhile. It outlives the request that started
// it, because the others wait for it too, and ends by the timeout of the client.
func (c *Client) renew(ctx context.Context, clientID, old string) <-chan singleflight.Result {
	return c.renewals.DoChan(clientID, func() (any, error) {
		if current := c.readGrant(clientID); current.token != old && current.isValid(c.clock.Now()) {
			return current.token, nil
		}
		renewCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.cfg.Timeout)
		defer cancel()
		asked := c.clock.Now()
		token, lifetime, err := c.requestToken(renewCtx, clientID)
		if err != nil {
			c.keepFailure(renewCtx, clientID, err)
			return "", err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.grants[clientID] = grant{token: token, renewAt: asked.Add(lifetime - min(renewBefore, lifetime/2)), expiresAt: asked.Add(lifetime)}
		return token, nil
	})
}

func (c *Client) readGrant(clientID string) grant {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.grants[clientID]
}

// keepFailure leaves the current token in use until it expires.
func (c *Client) keepFailure(ctx context.Context, clientID string, err error) {
	c.mu.Lock()
	current, now := c.grants[clientID], c.clock.Now()
	current.failure, current.retryAt = err, now.Add(retryWait)
	c.grants[clientID] = current
	c.mu.Unlock()
	if current.isValid(now) {
		c.logger.WarnContext(ctx, "service token not renewed, the current one stays in use", "client_id", clientID,
			"expires_at", current.expiresAt, "error", err)
	}
}

// dropToken makes the next call ask for a new token, unless another call already did.
func (c *Client) dropToken(clientID, token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.grants[clientID].token == token {
		delete(c.grants, clientID)
	}
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

func (c *Client) requestToken(ctx context.Context, clientID string) (string, time.Duration, error) {
	assertion, err := c.ring.SignAssertion(ctx, clientID, []string{c.cfg.Issuer}, nil)
	if err != nil {
		return "", 0, err
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID}, "client_assertion_type": {assertionType},
		"client_assertion": {assertion}, "audience": {c.cfg.Audience}, "scope": {strings.Join(c.cfg.Scopes, " ")}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, fmt.Errorf("serviceclient: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if err = c.proveKey(req, cmp.Or(c.cfg.TokenProofURL, c.cfg.TokenURL), ""); err != nil {
		return "", 0, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("serviceclient: token endpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body tokenResponse
	if err = json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&body); err != nil {
		return "", 0, fmt.Errorf("serviceclient: token endpoint answered %d: %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK || body.AccessToken == "" || body.ExpiresIn <= 0 {
		return "", 0, fmt.Errorf("serviceclient: token endpoint answered %d: %s", resp.StatusCode, strings.TrimSpace(body.Error+" "+body.Description))
	}
	if c.proofs != nil && !strings.EqualFold(body.TokenType, schemeDPoP) {
		return "", 0, fmt.Errorf("serviceclient: token endpoint answered a %q token, not one bound to the DPoP key", body.TokenType)
	}
	return body.AccessToken, time.Duration(body.ExpiresIn) * time.Second, nil
}

// proveKey adds the DPoP proof of the request on uri, where the client uses one.
func (c *Client) proveKey(req *http.Request, uri, token string) error {
	if c.proofs == nil {
		return nil
	}
	proof, err := c.proofs.SignProof(req.Method, uri, token)
	if err != nil {
		return fmt.Errorf("serviceclient: %w", err)
	}
	req.Header.Set("DPoP", proof)
	return nil
}

// NewHTTPClient answers a client that puts the token in every request to origin, the scheme and host of the service to
// call. A request to another origin fails, so the token never leaves for somebody else. After a 401 the next request
// uses a new token.
func (c *Client) NewHTTPClient(origin string) (*http.Client, error) {
	target, err := url.Parse(origin)
	if err != nil || target.Scheme == "" || target.Host == "" {
		return nil, fmt.Errorf("serviceclient: the origin %q must have a scheme and a host", origin)
	}
	return &http.Client{Timeout: c.cfg.Timeout, Transport: &tokenTransport{client: c, target: target, base: c.http.Transport}}, nil
}

type tokenTransport struct {
	client *Client
	target *url.URL
	base   http.RoundTripper
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != t.target.Scheme || req.URL.Host != t.target.Host {
		closeBody(req)
		return nil, fmt.Errorf("serviceclient: %s is not the service of this client", req.URL.Host)
	}
	authorized, clientID, token, err := t.client.authorize(req)
	if err != nil {
		closeBody(req)
		return nil, err
	}
	resp, err := t.base.RoundTrip(authorized)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		t.client.dropToken(clientID, token)
	}
	return resp, err
}

// authorize answers a copy of req with the token and, with DPoP, the proof of this one request.
func (c *Client) authorize(req *http.Request) (authorized *http.Request, clientID, token string, err error) {
	if clientID, err = c.readClientID(req.Context()); err != nil {
		return nil, "", "", err
	}
	if token, err = c.readToken(req.Context(), clientID); err != nil {
		return nil, "", "", err
	}
	authorized = req.Clone(req.Context())
	if err = c.proveKey(authorized, req.URL.String(), token); err != nil {
		return nil, "", "", err
	}
	scheme := schemeBearer
	if c.proofs != nil {
		scheme = schemeDPoP
	}
	authorized.Header.Set("Authorization", scheme+" "+token)
	return authorized, clientID, token, nil
}

func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}
