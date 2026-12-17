package hashira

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

const tokenExpirySkew = 30 * time.Second

// TokenSource gives the platform operator token sent to Hashira. Invalidate drops a cached token
// after Hashira rejects it, so the next call fetches a new one.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
	Invalidate()
}

type StaticToken string

func (t StaticToken) Token(context.Context) (string, error) { return string(t), nil }

func (StaticToken) Invalidate() {}

// ClientCredentials is an OAuth 2.0 client credentials client (RFC 6749 section 4.4).
type ClientCredentials struct {
	cfg    TokenConfig
	client *http.Client
	clock  clock.Clock

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

type ClientCredentialsOption func(*ClientCredentials)

func WithTokenHTTPClient(client *http.Client) ClientCredentialsOption {
	return func(c *ClientCredentials) { c.client = client }
}

func WithTokenClock(clk clock.Clock) ClientCredentialsOption {
	return func(c *ClientCredentials) { c.clock = clk }
}

func NewClientCredentials(cfg TokenConfig, opts ...ClientCredentialsOption) (*ClientCredentials, error) {
	if cfg.URL == "" {
		return nil, errors.New("hashira: TENANCY_HASHIRA_TOKEN_URL is required")
	}
	if cfg.Audience == "" {
		cfg.Audience = DefaultAudience
	}
	if cfg.Scope == "" {
		cfg.Scope = DefaultScope
	}
	c := &ClientCredentials{cfg: cfg, client: &http.Client{Timeout: 5 * time.Second}, clock: clock.System()}
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

func (c *ClientCredentials) Token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	if c.token != "" && now.Before(c.expiresAt) {
		return c.token, nil
	}
	token, lifetime, err := c.requestToken(ctx)
	if err != nil {
		return "", err
	}
	c.token = token
	c.expiresAt = now.Add(max(lifetime-tokenExpirySkew, lifetime/2))
	return token, nil
}

func (c *ClientCredentials) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = ""
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
}

func (c *ClientCredentials) requestToken(ctx context.Context) (string, time.Duration, error) {
	form := url.Values{
		"grant_type": {"client_credentials"},
		"scope":      {c.cfg.Scope},
		"audience":   {c.cfg.Audience},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.URL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, fmt.Errorf("hashira: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if c.cfg.ClientID != "" {
		req.SetBasicAuth(url.QueryEscape(c.cfg.ClientID), url.QueryEscape(c.cfg.ClientSecret))
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("hashira: request token: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", 0, fmt.Errorf("hashira: read token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("hashira: token endpoint answered %d", resp.StatusCode)
	}
	var out tokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return "", 0, fmt.Errorf("hashira: decode token response: %w", err)
	}
	if out.AccessToken == "" || (out.TokenType != "" && !strings.EqualFold(out.TokenType, "bearer")) {
		return "", 0, errors.New("hashira: token endpoint returned no bearer token")
	}
	lifetime := time.Duration(out.ExpiresIn) * time.Second
	if lifetime <= 0 {
		lifetime = time.Minute
	}
	return out.AccessToken, lifetime, nil
}
