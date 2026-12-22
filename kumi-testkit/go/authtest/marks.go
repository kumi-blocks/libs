package authtest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"time"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
)

var pathParameter = regexp.MustCompile(`\{[^}]+\}`)

type markProbe struct {
	name   string
	token  Token
	status int
}

// FindUnchallengedRoutes sends to every route of spec whose scope is marked step_up or fresh_mfa the tokens the mark
// refuses, and answers "<pattern>: <token> answered <status> <challenge>" for each one handler did not refuse as
// ADR 40 says. A product test runs it with its own router and contract, so a mark the API ignores fails CI. The
// router must trust the Default issuer; a refused request never reaches the operation nor the tenant resolver.
func FindUnchallengedRoutes(handler http.Handler, spec []byte, scheme string, more ...string) ([]string, error) {
	policy, err := auth.NewInstallationPolicyFromOpenAPI(spec, auth.InstallationSaaS, scheme, more...)
	if err != nil {
		return nil, err
	}
	return findUnchallenged(handler, policy), nil
}

func findUnchallenged(handler http.Handler, policy *auth.RoutePolicy) []string {
	var out []string
	for _, pattern := range policy.ListPatterns() {
		route, _ := policy.ReadRoute(pattern)
		for _, probe := range listMarkProbes(route) {
			out = append(out, runMarkProbe(handler, route, probe)...)
		}
	}
	return out
}

func runMarkProbe(handler http.Handler, route auth.RouteInfo, probe markProbe) (failures []string) {
	defer func() {
		if reached := recover(); reached != nil {
			failures = []string{describeReached(route, probe.name, reached)}
		}
	}()
	status, challenge := sendProbe(handler, route, probe.token)
	if status == probe.status && (status != http.StatusUnauthorized || asksForRecentMFA(route, challenge)) {
		return nil
	}
	return []string{fmt.Sprintf("%s: %s answered %d %s", route.Pattern, probe.name, status, challenge)}
}

func describeReached(route auth.RouteInfo, probe string, reached any) string {
	return fmt.Sprintf("%s: %s reached the operation, which panicked: %v", route.Pattern, probe, reached)
}

func listMarkProbes(route auth.RouteInfo) []markProbe {
	person, ok := findPerson(route)
	if !ok {
		return nil
	}
	now := time.Now()
	withoutMFA := markProbe{"a person without mfa", Token{Caller: person, AuthMethods: []string{"pwd"}, MFAPolicy: auth.MFARequired, AuthTime: now}, http.StatusUnauthorized}
	switch {
	case route.FreshMFA:
		return []markProbe{
			withoutMFA,
			{"a person without mfa where it is optional", Token{Caller: person, AuthMethods: []string{"pwd"}, MFAPolicy: auth.MFAOptional, AuthTime: now}, http.StatusUnauthorized},
			{"a person with an old mfa", Token{Caller: person, AuthMethods: []string{"pwd", "otp", "mfa"}, AuthTime: now.Add(-2 * auth.FreshMFAMaxAge)}, http.StatusUnauthorized},
			{"an app", Token{}, http.StatusForbidden},
		}
	case route.StepUp:
		return []markProbe{withoutMFA}
	}
	return nil
}

// findPerson answers the kind of person the route takes; a route of a contract without callers takes any.
func findPerson(route auth.RouteInfo) (auth.Caller, bool) {
	if len(route.Callers) == 0 {
		return auth.CallerPerson, true
	}
	for _, caller := range route.Callers {
		if caller.IsPerson() {
			return caller, true
		}
	}
	return "", false
}

func sendProbe(handler http.Handler, route auth.RouteInfo, token Token) (int, string) {
	token.Scopes = []string{string(route.Permission)}
	if route.Money {
		token.ProofKeyThumbprint = DefaultProofKey().ToThumbprint()
	}
	rec := serveProbe(handler, buildProbeRequest(route), &token)
	return rec.Code, rec.Header().Get("WWW-Authenticate")
}

func buildProbeRequest(route auth.RouteInfo) *http.Request {
	method, path, _ := strings.Cut(route.Pattern, " ")
	return httptest.NewRequest(method, pathParameter.ReplaceAllString(path, ids.NewV7().String()), nil)
}

// serveProbe sends req with the token of a tenant no service knows, or with none. A bound token goes with its proof.
func serveProbe(handler http.Handler, req *http.Request, token *Token) *httptest.ResponseRecorder {
	if token != nil {
		if token.TenantID.IsNil() {
			token.TenantID = ids.NewV7()
		}
		raw := Default().SignToken(*token)
		req.Header.Set("Authorization", "Bearer "+raw)
		if token.ProofKeyThumbprint != "" {
			req.Header.Set("Authorization", "DPoP "+raw)
			req.Header.Set("DPoP", DefaultProofKey().SignProof(req, raw))
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// asksForRecentMFA accepts the challenge of a money scope without max_age, since its own rule answers first.
func asksForRecentMFA(route auth.RouteInfo, challenge string) bool {
	return strings.Contains(challenge, `error="insufficient_user_authentication"`) && (route.Money || strings.Contains(challenge, "max_age=600"))
}
