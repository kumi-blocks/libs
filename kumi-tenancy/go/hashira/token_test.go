package hashira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

func newTokenServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func TestClientCredentialsRequestsAndCachesAToken(t *testing.T) {
	var calls atomic.Int64
	server := newTokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		user, pass, _ := r.BasicAuth()
		if err := r.ParseForm(); err != nil || r.Method != http.MethodPost || user != "kura" || pass != "s3cret" ||
			r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Get("scope") != DefaultScope || r.PostForm.Get("audience") != DefaultAudience {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok","token_type":"Bearer","expires_in":120}`))
	})
	clk := clock.NewFake(epoch)
	source, err := NewClientCredentials(TokenConfig{URL: server.URL, ClientID: "kura", ClientSecret: "s3cret"}, WithTokenClock(clk), WithTokenHTTPClient(server.Client()))
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if token, err := source.Token(context.Background()); err != nil || token != "tok" {
			t.Fatalf("token = %q, err = %v", token, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}

	clk.Advance(91 * time.Second)
	_, _ = source.Token(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want a refresh before expiry", calls.Load())
	}
	source.Invalidate()
	_, _ = source.Token(context.Background())
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want a refetch after Invalidate", calls.Load())
	}
}

func TestClientCredentialsWithoutExpiryKeepsTheTokenBriefly(t *testing.T) {
	var calls atomic.Int64
	server := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"access_token":"tok"}`))
	})
	clk := clock.NewFake(epoch)
	source, _ := NewClientCredentials(TokenConfig{URL: server.URL}, WithTokenClock(clk))

	_, _ = source.Token(context.Background())
	clk.Advance(29 * time.Second)
	_, _ = source.Token(context.Background())
	clk.Advance(2 * time.Second)
	_, _ = source.Token(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestClientCredentialsFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"rejected", http.StatusUnauthorized, `{"error":"invalid_client"}`},
		{"not json", http.StatusOK, `nope`},
		{"no token", http.StatusOK, `{"token_type":"Bearer"}`},
		{"not bearer", http.StatusOK, `{"access_token":"tok","token_type":"mac"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			source, _ := NewClientCredentials(TokenConfig{URL: server.URL})
			if _, err := source.Token(context.Background()); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestClientCredentialsUnreachable(t *testing.T) {
	server := newTokenServer(t, func(http.ResponseWriter, *http.Request) {})
	server.Close()
	source, _ := NewClientCredentials(TokenConfig{URL: server.URL})
	if _, err := source.Token(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
	bad, _ := NewClientCredentials(TokenConfig{URL: "://bad"})
	if _, err := bad.Token(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
}

func TestClientCredentialsNeedsAURL(t *testing.T) {
	if _, err := NewClientCredentials(TokenConfig{}); err == nil {
		t.Fatal("expected an error")
	}
}

func TestStaticToken(t *testing.T) {
	token := StaticToken("abc")
	token.Invalidate()
	if got, err := token.Token(context.Background()); err != nil || got != "abc" {
		t.Fatalf("token = %q, err = %v", got, err)
	}
}
