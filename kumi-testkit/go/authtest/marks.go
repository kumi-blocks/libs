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
	policy, err := auth.NewRoutePolicyFromOpenAPI(spec, scheme, more...)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, pattern := range policy.ListPatterns() {
		route, _ := policy.ReadRoute(pattern)
		for _, probe := range listMarkProbes(route) {
			status, challenge := sendProbe(handler, route, probe.token)
			if status != probe.status || status == http.StatusUnauthorized && !asksForRecentMFA(challenge) {
				out = append(out, fmt.Sprintf("%s: %s answered %d %s", pattern, probe.name, status, challenge))
			}
		}
	}
	return out, nil
}

func listMarkProbes(route auth.RouteInfo) []markProbe {
	now := time.Now()
	withoutMFA := markProbe{"a person without mfa", Token{AuthMethods: []string{"pwd"}, MFAPolicy: auth.MFARequired, AuthTime: now}, http.StatusUnauthorized}
	switch {
	case route.FreshMFA:
		return []markProbe{
			withoutMFA,
			{"a person without mfa where it is optional", Token{AuthMethods: []string{"pwd"}, MFAPolicy: auth.MFAOptional, AuthTime: now}, http.StatusUnauthorized},
			{"a person with an old mfa", Token{AuthMethods: []string{"pwd", "otp", "mfa"}, AuthTime: now.Add(-2 * auth.FreshMFAMaxAge)}, http.StatusUnauthorized},
			{"an app", Token{}, http.StatusForbidden},
		}
	case route.StepUp:
		return []markProbe{withoutMFA}
	}
	return nil
}

func sendProbe(handler http.Handler, route auth.RouteInfo, token Token) (int, string) {
	method, path, _ := strings.Cut(route.Pattern, " ")
	req := httptest.NewRequest(method, pathParameter.ReplaceAllString(path, ids.NewV7().String()), nil)
	token.TenantID, token.Scopes = ids.NewV7(), []string{string(route.Permission)}
	req.Header.Set("Authorization", "Bearer "+Default().SignToken(token))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec.Code, rec.Header().Get("WWW-Authenticate")
}

func asksForRecentMFA(challenge string) bool {
	return strings.Contains(challenge, `error="insufficient_user_authentication"`) && strings.Contains(challenge, "max_age=600")
}
