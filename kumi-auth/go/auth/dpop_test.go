package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/kumi-blocks/libs/kumi-core/go/clock"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

const (
	testOrigin    = "https://api.kumi.test"
	moneyPath     = "/kura/v1/transactions"
	readPath      = "/kura/v1/ledgers"
	customPath    = "/kura/v1/payouts"
	moneyScopes   = "kura:transactions:write kura:ledgers:read kura:payouts:write"
	dpopChallenge = `DPoP error="invalid_dpop_proof", algs="ES256"`
)

type dpopClient struct {
	key *ecdsa.PrivateKey
	jkt string
}

func newDPoPClient(t *testing.T) dpopClient {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	thumbprint, err := (&jose.JSONWebKey{Key: &key.PublicKey}).Thumbprint(crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	return dpopClient{key: key, jkt: base64.RawURLEncoding.EncodeToString(thumbprint)}
}

type proofSpec struct {
	method, uri, jti, typ, ath string
	iat                        time.Time
}

func buildProofSpec(token string) proofSpec {
	hash := sha256.Sum256([]byte(token))
	return proofSpec{method: http.MethodPost, uri: testOrigin + moneyPath, jti: ids.NewV7().String(), typ: ProofType, ath: base64.RawURLEncoding.EncodeToString(hash[:]), iat: testNow}
}

func (c dpopClient) prove(t *testing.T, spec proofSpec) string {
	t.Helper()
	opts := (&jose.SignerOptions{EmbedJWK: true}).WithType(jose.ContentType(spec.typ))
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: c.key}, opts)
	if err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{"jti": spec.jti, "htm": spec.method, "htu": spec.uri, "iat": spec.iat.Unix()}
	if spec.ath != "" {
		claims["ath"] = spec.ath
	}
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func newDPoPServer(t *testing.T, signer testSigner, cfg ProofConfig) http.Handler {
	t.Helper()
	policy, err := NewRoutePolicy(map[string]Scope{
		"POST " + moneyPath:  buildTenantScope("kura:transactions:write"),
		"GET " + readPath:    buildTenantScope("kura:ledgers:read"),
		"POST " + customPath: buildTenantScope("kura:payouts:write"),
	})
	if err != nil {
		t.Fatal(err)
	}
	policy.WithMoneyPermissions("kura:payouts:write")
	proofs, err := NewProofVerifier(cfg, WithProofClock(clock.NewFake(testNow)))
	if err != nil {
		t.Fatal(err)
	}
	authenticate := NewMiddleware(newTestVerifier(t, NewStaticKeySet(signer.toJWK())), policy, fakeResolver{}, slog.New(slog.DiscardHandler), WithProofVerifier(proofs))
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ReadProvenKey(r.Context()) != r.Header.Get("X-Want-JKT") {
			t.Errorf("proven key = %q", ReadProvenKey(r.Context()))
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux := http.NewServeMux()
	for _, pattern := range policy.ListPatterns() {
		mux.Handle(pattern, authenticate(ok))
	}
	return mux
}

type dpopRequest struct {
	method, path, authorization, wantJKT string
	proofs                               []string
}

func send(server http.Handler, req dpopRequest) *httptest.ResponseRecorder {
	r := httptest.NewRequest(req.method, req.path, nil)
	r.Host = "api.kumi.test"
	r.Header.Set("Authorization", req.authorization)
	r.Header.Set("X-Want-JKT", req.wantJKT)
	for _, p := range req.proofs {
		r.Header.Add("DPoP", p)
	}
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, r)
	return rec
}

func TestMoneyRoutesAcceptOnlyABoundTokenWithItsProof(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	client := newDPoPClient(t)
	thief := newDPoPClient(t)
	server := newDPoPServer(t, signer, ProofConfig{Origins: []string{testOrigin}})

	signWithPolicy := func(jkt string, amr []string, mfa string) string {
		spec := defaultSpec()
		spec.scope, spec.jkt, spec.amr, spec.mfa = moneyScopes, jkt, amr, mfa
		return signer.sign(t, spec)
	}
	sign := func(jkt string, amr []string) string { return signWithPolicy(jkt, amr, "") }
	person := sign(client.jkt, []string{"pwd", "otp", "mfa"})
	app := sign(client.jkt, nil)
	withoutMFA := sign(client.jkt, []string{"fed"})
	optionalMFA := signWithPolicy(client.jkt, []string{"pwd"}, MFAOptional)
	requiredMFA := signWithPolicy(client.jkt, []string{"pwd"}, MFARequired)
	unknownMFA := signWithPolicy(client.jkt, []string{"pwd"}, "OPTIONAL")
	optionalMFABearer := signWithPolicy("", []string{"pwd"}, MFAOptional)
	bearer := sign("", nil)
	proof := func(token string, change func(*proofSpec)) string {
		spec := buildProofSpec(token)
		if change != nil {
			change(&spec)
		}
		return client.prove(t, spec)
	}
	replayed := proof(person, nil)

	cases := []struct {
		name      string
		req       dpopRequest
		status    int
		challenge string
	}{
		{"person with mfa and proof", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{replayed}, wantJKT: client.jkt}, http.StatusNoContent, ""},
		{"same proof again", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{replayed}}, http.StatusUnauthorized, dpopChallenge},
		{"app token and proof", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "dpop " + app, proofs: []string{proof(app, nil)}, wantJKT: client.jkt}, http.StatusNoContent, ""},
		{"product permission marked as money", dpopRequest{method: http.MethodPost, path: customPath, authorization: "DPoP " + app, proofs: []string{proof(app, func(s *proofSpec) { s.uri = testOrigin + customPath })}, wantJKT: client.jkt}, http.StatusNoContent, ""},
		{"read with proof", dpopRequest{method: http.MethodGet, path: readPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.method, s.uri = http.MethodGet, testOrigin+readPath })}, wantJKT: client.jkt}, http.StatusNoContent, ""},
		{"bearer token on a read", dpopRequest{method: http.MethodGet, path: readPath, authorization: "Bearer " + bearer}, http.StatusNoContent, ""},
		{"bearer token on money", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "Bearer " + bearer}, http.StatusUnauthorized, `DPoP error="invalid_token", algs="ES256"`},
		{"bearer token on a product money permission", dpopRequest{method: http.MethodPost, path: customPath, authorization: "Bearer " + bearer}, http.StatusUnauthorized, `DPoP error="invalid_token", algs="ES256"`},
		{"bearer token with the DPoP scheme", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + bearer, proofs: []string{proof(bearer, nil)}}, http.StatusUnauthorized, `DPoP error="invalid_token", algs="ES256"`},
		{"bound token as bearer", dpopRequest{method: http.MethodGet, path: readPath, authorization: "Bearer " + person}, http.StatusUnauthorized, `DPoP error="invalid_token", algs="ES256"`},
		{"person without mfa", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + withoutMFA, proofs: []string{proof(withoutMFA, nil)}}, http.StatusUnauthorized, `DPoP error="insufficient_user_authentication", algs="ES256"`},
		{"person without mfa in a tenant where it is optional", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + optionalMFA, proofs: []string{proof(optionalMFA, nil)}, wantJKT: client.jkt}, http.StatusNoContent, ""},
		{"person without mfa in a tenant where it is required", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + requiredMFA, proofs: []string{proof(requiredMFA, nil)}}, http.StatusUnauthorized, `DPoP error="insufficient_user_authentication", algs="ES256"`},
		{"person without mfa and an unknown policy", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + unknownMFA, proofs: []string{proof(unknownMFA, nil)}}, http.StatusUnauthorized, `DPoP error="insufficient_user_authentication", algs="ES256"`},
		{"optional mfa still needs a bound token", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "Bearer " + optionalMFABearer}, http.StatusUnauthorized, `DPoP error="invalid_token", algs="ES256"`},
		{"optional mfa still needs the proof", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + optionalMFA}, http.StatusUnauthorized, dpopChallenge},
		{"no proof", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person}, http.StatusUnauthorized, dpopChallenge},
		{"two proofs", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, nil), proof(person, nil)}}, http.StatusUnauthorized, dpopChallenge},
		{"proof by another key", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{thief.prove(t, buildProofSpec(person))}}, http.StatusUnauthorized, dpopChallenge},
		{"proof for another method", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.method = http.MethodGet })}}, http.StatusUnauthorized, dpopChallenge},
		{"proof for another path", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.uri = testOrigin + "/nagare/v1/transactions" })}}, http.StatusUnauthorized, dpopChallenge},
		{"proof for another origin", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.uri = "https://evil.test" + moneyPath })}}, http.StatusUnauthorized, dpopChallenge},
		{"proof with a query in the htu", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.uri = "HTTPS://API.KUMI.TEST:443" + moneyPath + "?a=1" })}, wantJKT: client.jkt}, http.StatusNoContent, ""},
		{"old proof", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.iat = testNow.Add(-61 * time.Second) })}}, http.StatusUnauthorized, dpopChallenge},
		{"proof from the future", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.iat = testNow.Add(61 * time.Second) })}}, http.StatusUnauthorized, dpopChallenge},
		{"proof without ath", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.ath = "" })}}, http.StatusUnauthorized, dpopChallenge},
		{"proof for another token", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(app, nil)}}, http.StatusUnauthorized, dpopChallenge},
		{"proof without jti", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.jti = "" })}}, http.StatusUnauthorized, dpopChallenge},
		{"proof with a long jti", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.jti = strings.Repeat("a", 257) })}}, http.StatusUnauthorized, dpopChallenge},
		{"proof with another typ", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{proof(person, func(s *proofSpec) { s.typ = "JWT" })}}, http.StatusUnauthorized, dpopChallenge},
		{"the token as its own proof", dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + person, proofs: []string{person}}, http.StatusUnauthorized, dpopChallenge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := send(server, tc.req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
			}
			if got := rec.Header().Get("WWW-Authenticate"); got != tc.challenge {
				t.Fatalf("WWW-Authenticate = %q, want %q", got, tc.challenge)
			}
			if tc.status == http.StatusUnauthorized {
				var problem errs.Problem
				if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || problem.Code != errs.Unauthenticated.Code {
					t.Fatalf("problem = %+v, %v", problem, err)
				}
			}
		})
	}
}

func TestProofKeyMustBePublicP256(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	client := newDPoPClient(t)
	server := newDPoPServer(t, signer, ProofConfig{Origins: []string{testOrigin}})
	spec := defaultSpec()
	spec.scope, spec.jkt = moneyScopes, client.jkt
	token := signer.sign(t, spec)
	claims := buildProofSpec(token)
	payload := map[string]any{"jti": claims.jti, "htm": claims.method, "htu": claims.uri, "iat": claims.iat.Unix(), "ath": claims.ath}

	private := jose.JSONWebKey{Key: client.key}
	ed := newEd25519Signer(t, "ed")
	for name, header := range map[string]map[string]any{
		"private jwk": {"alg": "ES256", "typ": ProofType, "jwk": private},
		"no jwk":      {"alg": "ES256", "typ": ProofType},
		"ed25519 jwk": {"alg": "ES256", "typ": ProofType, "jwk": jose.JSONWebKey{Key: ed.pub}},
		"hs256":       {"alg": "HS256", "typ": ProofType, "jwk": jose.JSONWebKey{Key: &client.key.PublicKey}},
	} {
		t.Run(name, func(t *testing.T) {
			proof := signRawProof(t, client.key, header, payload)
			rec := send(server, dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + token, proofs: []string{proof}})
			if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != dpopChallenge {
				t.Fatalf("status = %d, challenge = %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
			}
		})
	}
}

func signRawProof(t *testing.T, key *ecdsa.PrivateKey, header, payload map[string]any) string {
	t.Helper()
	enc := base64.RawURLEncoding
	h, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	p, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	input := enc.EncodeToString(h) + "." + enc.EncodeToString(p)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	return input + "." + enc.EncodeToString(signature)
}

func TestProofOriginFallsBackToTheRequestHost(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	client := newDPoPClient(t)
	server := newDPoPServer(t, signer, ProofConfig{})
	spec := defaultSpec()
	spec.scope, spec.jkt = moneyScopes, client.jkt
	token := signer.sign(t, spec)

	for _, tc := range []struct {
		uri    string
		status int
	}{
		{"https://api.kumi.test" + moneyPath, http.StatusNoContent},
		{"http://api.kumi.test:80" + moneyPath, http.StatusNoContent},
		{"https://other.kumi.test" + moneyPath, http.StatusUnauthorized},
		{moneyPath, http.StatusUnauthorized},
	} {
		proof := buildProofSpec(token)
		proof.uri = tc.uri
		rec := send(server, dpopRequest{method: http.MethodPost, path: moneyPath, authorization: "DPoP " + token, proofs: []string{client.prove(t, proof)}, wantJKT: client.jkt})
		if rec.Code != tc.status {
			t.Fatalf("htu %s: status = %d, body = %s", tc.uri, rec.Code, rec.Body)
		}
	}
}

func TestVerifyRefusesABoundTokenWithoutTheRequest(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	verifier := newTestVerifier(t, NewStaticKeySet(signer.toJWK()))
	spec := defaultSpec()
	spec.jkt = newDPoPClient(t).jkt
	if _, err := verifier.Verify(t.Context(), signer.sign(t, spec)); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("err = %v, want unauthenticated", err)
	}
	if _, err := verifier.VerifyAuthorization(t.Context(), "DPoP "+signer.sign(t, defaultSpec())); !errs.HasCode(err, errs.Unauthenticated) {
		t.Fatalf("err = %v, want the DPoP scheme refused outside a request", err)
	}
}

func TestNewProofVerifierChecksItsSettings(t *testing.T) {
	for _, cfg := range []ProofConfig{
		{Window: -time.Second},
		{Window: 6 * time.Minute},
		{Origins: []string{"ftp://api.kumi.test"}},
		{Origins: []string{"https://api.kumi.test/kura"}},
		{Origins: []string{"https://"}},
	} {
		if _, err := NewProofVerifier(cfg); err == nil {
			t.Errorf("config %+v accepted", cfg)
		}
	}
	if _, err := NewProofVerifier(ProofConfig{Origins: []string{"https://API.kumi.test:443/"}}); err != nil {
		t.Fatal(err)
	}
}

func TestReplayCacheRemembersAProofForAtLeastOnePeriod(t *testing.T) {
	cache := newReplayCache(time.Minute)
	start := testNow
	if !cache.remember("a", start) || cache.remember("a", start.Add(30*time.Second)) {
		t.Fatal("a proof is remembered in its period")
	}
	if !cache.remember("b", start.Add(61*time.Second)) || cache.remember("a", start.Add(90*time.Second)) {
		t.Fatal("the previous generation still holds a")
	}
	if !cache.remember("a", start.Add(122*time.Second)) {
		t.Fatal("a is forgotten after two periods")
	}
	if !cache.remember("c", start.Add(10*time.Minute)) || !cache.remember("b", start.Add(10*time.Minute)) {
		t.Fatal("a long pause drops both generations")
	}
}

func TestConfigChecksTheProofWindow(t *testing.T) {
	cfg := Config{JWKSURL: "https://kagi/jwks", Issuer: testIssuer, Audience: testAudience, Leeway: testLeeway, DPoPWindow: 6 * time.Minute}
	if err := cfg.Validate(); err == nil {
		t.Fatal("a window above 5m was accepted")
	}
	cfg.DPoPWindow, cfg.DPoPOrigins = 30*time.Second, []string{testOrigin}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.ReadProofConfig(); got.Window != 30*time.Second || len(got.Origins) != 1 {
		t.Fatalf("proof config = %+v", got)
	}
}
