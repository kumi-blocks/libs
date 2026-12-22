package auth

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

func TestTheClientIPIsReadOnlyPastTrustedProxies(t *testing.T) {
	proxies, err := ParseTrustedProxies([]string{"10.0.0.0/8", "192.0.2.7", " "})
	if err != nil {
		t.Fatal(err)
	}
	none, err := ParseTrustedProxies(nil)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, remote, forwarded, want string
		proxies                       TrustedProxies
	}{
		{"a direct caller", "198.51.100.4:4000", "", "198.51.100.4", proxies},
		{"a caller that sends the header", "198.51.100.4:4000", "203.0.113.9", "198.51.100.4", proxies},
		{"behind the gateway", "10.1.2.3:4000", "203.0.113.9", "203.0.113.9", proxies},
		{"behind the gateway over IPv6", "[::ffff:10.1.2.3]:4000", "2001:db8::9", "2001:db8::9", proxies},
		{"behind two proxies", "10.1.2.3:4000", "203.0.113.9, 192.0.2.7", "203.0.113.9", proxies},
		{"a hop before the real one", "10.1.2.3:4000", "1.1.1.1, 203.0.113.9", "203.0.113.9", proxies},
		{"only proxies", "10.1.2.3:4000", "10.9.9.9", "10.9.9.9", proxies},
		{"no address in the header", "10.1.2.3:4000", "not-an-ip", "10.1.2.3", proxies},
		{"no trusted proxy", "10.1.2.3:4000", "203.0.113.9", "10.1.2.3", none},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.remote
		if c.forwarded != "" {
			r.Header.Set("X-Forwarded-For", c.forwarded)
		}
		if got := c.proxies.ReadClientIP(r); got != c.want {
			t.Errorf("%s: ip = %s, want %s", c.name, got, c.want)
		}
	}
	for _, bad := range []string{"10.0.0/8", "gateway"} {
		if _, err := ParseTrustedProxies([]string{bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestTheHandlerAndTheAccessRecordHaveTheSameClientIP(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	policy, err := NewRoutePolicy(map[string]Scope{"GET " + readPath: buildTenantScope("kura:transactions:read")})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Issuer: testIssuer, Audience: testAudience, Leeway: testLeeway, TrustedProxies: []string{"10.0.0.0/8"}}
	verifier, err := NewVerifierWithKeys(NewStaticKeySet(signer.toJWK()), cfg, WithVerifierClock(clock.NewFake(testNow)))
	if err != nil {
		t.Fatal(err)
	}
	for remote, want := range map[string]string{"10.0.0.9:5555": "203.0.113.7", "198.51.100.4:5555": "198.51.100.4"} {
		recorder, seen := &fakeAccessRecorder{}, ""
		authenticate := NewMiddleware(verifier, policy, fakeResolver{}, slog.New(slog.DiscardHandler), WithAccessAudit(recorder))
		mux := http.NewServeMux()
		mux.Handle("GET "+readPath, authenticate(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			seen = ReadClientIP(r.Context())
		})))
		r := httptest.NewRequest(http.MethodGet, readPath, nil)
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-For", "203.0.113.7")
		r.Header.Set("Authorization", "Bearer "+signer.sign(t, defaultSpec()))
		mux.ServeHTTP(httptest.NewRecorder(), r)
		if len(recorder.accesses) != 1 || recorder.accesses[0].ClientIP != want || seen != want {
			t.Errorf("from %s: handler = %q, accesses = %+v, want %s", remote, seen, recorder.accesses, want)
		}
	}
}

func TestTheVerifierOfAConfigChecksItsOrigins(t *testing.T) {
	signer, client := newES256Signer(t, testKeyID(1)), newDPoPClient(t)
	policy, err := NewRoutePolicy(map[string]Scope{"POST " + moneyPath: buildTenantScope("kura:transactions:write")})
	if err != nil {
		t.Fatal(err)
	}
	spec := defaultSpec()
	spec.jkt = client.jkt
	token := signer.sign(t, spec)
	for origin, want := range map[string]int{testOrigin: http.StatusNoContent, "https://other.kumi.test": http.StatusUnauthorized} {
		proofs, err := NewProofVerifier(Config{DPoPOrigins: []string{origin}}.ReadProofConfig(), WithProofClock(clock.NewFake(testNow)))
		if err != nil {
			t.Fatal(err)
		}
		verifier, err := NewVerifierWithKeys(NewStaticKeySet(signer.toJWK()), Config{Issuer: testIssuer, Audience: testAudience, Leeway: testLeeway},
			WithVerifierClock(clock.NewFake(testNow)), WithProofs(proofs))
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		mux.Handle("POST "+moneyPath, NewMiddleware(verifier, policy, fakeResolver{}, slog.New(slog.DiscardHandler))(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))
		rec := send(mux, dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + token,
			proofs: []string{client.prove(t, buildProofSpec(token))}})
		if rec.Code != want {
			t.Errorf("origins %s: status = %d, want %d, body = %s", origin, rec.Code, want, rec.Body)
		}
	}
}

func TestAConfigWithAWrongOriginOrProxyIsRefused(t *testing.T) {
	keys := NewStaticKeySet()
	for name, cfg := range map[string]Config{
		"origin": {Issuer: testIssuer, Audience: testAudience, DPoPOrigins: []string{"api.kumi.test"}},
		"proxy":  {Issuer: testIssuer, Audience: testAudience, TrustedProxies: []string{"10.0.0/8"}},
	} {
		if _, err := NewVerifierWithKeys(keys, cfg); err == nil {
			t.Errorf("%s: the verifier was built", name)
		}
	}
	cfg := Config{JWKSURL: "https://kagi.test/jwks", Issuer: testIssuer, Audience: testAudience, TrustedProxies: []string{"10.0.0/8"}}
	if err := cfg.Validate(); err == nil {
		t.Error("Validate took a wrong AUTH_TRUSTED_PROXIES")
	}
}
