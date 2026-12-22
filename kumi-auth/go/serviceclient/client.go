package serviceclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

const (
	assertionType    = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	defaultTimeout   = 5 * time.Second
	maxResponseBytes = 1 << 20
	// renewBefore is how long before its expiry a token is replaced; a short token is replaced at half its life.
	renewBefore = 30 * time.Second
)

// Config names the service at Kagi. Every field but Timeout is required.
type Config struct {
	// ClientID is the app Kagi keeps for the service, <platform tenant>.<service>.
	ClientID string
	// Issuer is the iss of the tokens of Kagi, the audience of the assertion.
	Issuer string
	// TokenURL is the token endpoint of Kagi, as the service reaches it.
	TokenURL string
	// Audience is the service to call, the aud of the access token, such as kagi.
	Audience string
	// Scopes are the ones to ask for; Kagi gives only those whose callers has the service.
	Scopes  []string
	Timeout time.Duration
}

func (c Config) validate() error {
	var problems []error
	for name, value := range map[string]string{"client id": c.ClientID, "issuer": c.Issuer, "token URL": c.TokenURL, "audience": c.Audience} {
		if value == "" {
			problems = append(problems, fmt.Errorf("serviceclient: the %s is required", name))
		}
	}
	if len(c.Scopes) == 0 {
		problems = append(problems, errors.New("serviceclient: the scopes are required"))
	}
	return errors.Join(problems...)
}

// Client keeps an access token of the service for one audience and replaces it before it expires.
type Client struct {
	cfg   Config
	ring  *Ring
	http  *http.Client
	clock clock.Clock

	mu        sync.Mutex
	token     string
	renewAt   time.Time
	expiresAt time.Time
}

type ClientOption func(*Client)

// WithTransport sets how the client reaches the token endpoint and the service to call, such as the
// app.NewTracedTransport of kumi-runtime, which keeps the trace in both.
func WithTransport(base http.RoundTripper) ClientOption {
	return func(c *Client) { c.http.Transport = base }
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
	c := &Client{cfg: cfg, ring: ring, http: &http.Client{Timeout: cfg.Timeout, Transport: http.DefaultTransport}, clock: ring.clock}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// ReadToken answers a valid access token, asking Kagi for one only when the current is about to expire. While Kagi does
// not answer, the current one serves until it expires.
func (c *Client) ReadToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.clock.Now().Before(c.renewAt) {
		return c.token, nil
	}
	token, lifetime, err := c.requestToken(ctx)
	now := c.clock.Now()
	if err != nil {
		if c.token != "" && now.Before(c.expiresAt) {
			return c.token, nil
		}
		return "", err
	}
	c.token, c.renewAt, c.expiresAt = token, now.Add(lifetime-min(renewBefore, lifetime/2)), now.Add(lifetime)
	return token, nil
}

// dropToken makes the next call ask for a new token, unless another call already did.
func (c *Client) dropToken(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == token {
		c.token = ""
	}
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
	Error       string `json:"error"`
	Description string `json:"error_description"`
}

func (c *Client) requestToken(ctx context.Context) (string, time.Duration, error) {
	assertion, err := c.ring.SignAssertion(ctx, c.cfg.ClientID, []string{c.cfg.Issuer}, nil)
	if err != nil {
		return "", 0, err
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {c.cfg.ClientID}, "client_assertion_type": {assertionType},
		"client_assertion": {assertion}, "audience": {c.cfg.Audience}, "scope": {strings.Join(c.cfg.Scopes, " ")}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, fmt.Errorf("serviceclient: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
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
	return body.AccessToken, time.Duration(body.ExpiresIn) * time.Second, nil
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
	token, err := t.client.ReadToken(req.Context())
	if err != nil {
		closeBody(req)
		return nil, err
	}
	authorized := req.Clone(req.Context())
	authorized.Header.Set("Authorization", "Bearer "+token)
	resp, err := t.base.RoundTrip(authorized)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		t.client.dropToken(token)
	}
	return resp, err
}

func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}
