package auth

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/clock"
)

const (
	markedPath  = "/kanri/v1/plans"
	markedScope = "kanri:plans:write"
)

// buildMarkedContract leaves the app out of the callers of a fresh_mfa scope, as the rules of the contract ask.
func buildMarkedContract(marks string) []byte {
	callers := "person, app"
	if strings.Contains(marks, MarkFreshMFA) {
		callers = "person"
	}
	return fmt.Appendf(nil, `
paths:
  %s:
    put:
      operationId: putPlan
      security: [{bearerAuth: [%s]}]
    get:
      operationId: listPlans
      security: [{bearerAuth: [kanri:plans:read]}]
x-kumi-scopes:
  module: kanri
  scopes:
    - {name: "kanri:plans:read", description: Read plans, callers: [person, app], tenant: own}
    - {name: "%s", description: Write plans, callers: [%s], tenant: own, marks: [%s]}
`, markedPath, markedScope, markedScope, callers, marks)
}

func newMarkedServer(t *testing.T, verifier *Verifier, mark string) http.Handler {
	t.Helper()
	policy, err := NewRoutePolicyFromOpenAPI(buildMarkedContract(mark), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	proofs, err := NewProofVerifier(ProofConfig{}, WithProofClock(clock.NewFake(testNow)))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("PUT "+markedPath, NewMiddleware(verifier, policy, fakeResolver{}, slog.New(slog.DiscardHandler), WithProofVerifier(proofs))(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))
	return mux
}

func TestTheMarkChallengeOfABoundTokenUsesTheDPoPScheme(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	client := newDPoPClient(t)
	spec := defaultSpec()
	spec.scope, spec.jkt, spec.amr, spec.authTime = markedScope, client.jkt, []string{"pwd", "mfa"}, new(testNow.Add(-11*time.Minute))
	token := signer.sign(t, spec)
	proof := buildProofSpec(token)
	proof.method, proof.uri = http.MethodPut, testOrigin+markedPath

	rec := send(newMarkedServer(t, newTestVerifier(t, NewStaticKeySet(signer.toJWK())), MarkFreshMFA),
		dpopRequest{method: http.MethodPut, path: markedPath, authorization: "DPoP " + token, proofs: []string{client.prove(t, proof)}})

	want := `DPoP error="insufficient_user_authentication", algs="ES256", max_age=600`
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != want {
		t.Fatalf("answered %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
}

func TestVerifierExposesAuthTime(t *testing.T) {
	signer := newES256Signer(t, testKeyID(1))
	verifier := newTestVerifier(t, NewStaticKeySet(signer.toJWK()))
	spec := defaultSpec()
	without, err := verifier.Verify(t.Context(), signer.sign(t, spec))
	if err != nil || !without.AuthTime.IsZero() {
		t.Fatalf("auth time = %v, %v", without.AuthTime, err)
	}
	spec.authTime = new(testNow.Add(-time.Hour))
	with, err := verifier.Verify(t.Context(), signer.sign(t, spec))
	if err != nil || !with.AuthTime.Equal(*spec.authTime) {
		t.Fatalf("auth time = %v, %v", with.AuthTime, err)
	}
}

func TestRoutePolicyNamesTheMarksOfARoute(t *testing.T) {
	policy, err := NewRoutePolicyFromOpenAPI(buildMarkedContract("separated, fresh_mfa"), "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	if route, _ := policy.ReadRoute("PUT " + markedPath); !route.FreshMFA || route.StepUp {
		t.Fatalf("marked route = %+v", route)
	}
	if route, _ := policy.ReadRoute("GET " + markedPath); route.FreshMFA || route.StepUp {
		t.Fatalf("unmarked route = %+v", route)
	}
}

func TestRoutePolicyRejectsAnUnknownMark(t *testing.T) {
	if _, err := NewRoutePolicyFromOpenAPI(buildMarkedContract("fresh-mfa"), "bearerAuth"); err == nil || !strings.Contains(err.Error(), markedScope) {
		t.Fatalf("want an error naming the scope, got %v", err)
	}
}
