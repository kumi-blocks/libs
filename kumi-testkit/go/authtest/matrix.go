package authtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kumi-blocks/libs/kumi-auth/go/accessmatrix"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

const strangerService = "stranger"

type denialProbe struct {
	name      string
	token     *Token
	status    int
	challenge string
}

// FindUndeniedRoutes sends to every route of the policy each request its contract refuses, and answers
// "<pattern>: <request> answered <status> <challenge>" for each one handler did not refuse as ADR 42 says: without a
// token, for another audience, without kumi_caller, from each kind of caller that is not in callers, without the scope,
// without what the marks ask, and to a route this installation does not have. It contains FindUnchallengedRoutes, so a
// service needs only this one, once per installation it runs in.
//
// handler is the router of the service built with the same installation, with its use cases empty: a request that
// wrongly passes reaches the operation, and a panic there counts as such. It must trust the Default issuer and resolve
// any tenant, because the 404 of an absent route may come after the tenant.
func FindUndeniedRoutes(handler http.Handler, policy *auth.RoutePolicy) ([]string, error) {
	if !policy.DeclaresCallers() {
		return nil, errors.New("authtest: the contract does not declare callers and tenant in x-kumi-scopes")
	}
	services := listServices(policy)
	var out []string
	for _, pattern := range policy.ListPatterns() {
		route, _ := policy.ReadRoute(pattern)
		for _, probe := range listDenialProbes(route, services) {
			out = append(out, runProbe(handler, route, probe)...)
		}
	}
	for _, pattern := range policy.ListAbsent() {
		for _, caller := range append([]auth.Caller{auth.CallerPerson, auth.CallerApp, auth.CallerOperator}, services...) {
			token := buildStrongToken(auth.RouteInfo{}, caller)
			probe := denialProbe{name: "caller " + string(caller), token: &token, status: http.StatusNotFound}
			out = append(out, runProbe(handler, auth.RouteInfo{Pattern: pattern}, probe)...)
		}
	}
	return append(out, findUnchallenged(handler, policy)...), nil
}

func listServices(policy *auth.RoutePolicy) []auth.Caller {
	stranger, _ := auth.BuildServiceCaller(strangerService)
	services := []auth.Caller{stranger}
	for _, pattern := range policy.ListPatterns() {
		route, _ := policy.ReadRoute(pattern)
		for _, caller := range route.Callers {
			if _, ok := caller.ReadService(); ok && !slices.Contains(services, caller) {
				services = append(services, caller)
			}
		}
	}
	return services
}

const (
	challengeToken = `error="invalid_token"`
	challengeScope = `error="insufficient_scope"`
)

func listDenialProbes(route auth.RouteInfo, services []auth.Caller) []denialProbe {
	switch route.Open.Class {
	case auth.OpenPublic:
		return nil
	case auth.OpenConsole:
		person := buildStrongToken(route, auth.CallerPerson)
		return []denialProbe{{"no assertion", nil, http.StatusUnauthorized, ""}, {"a person instead of the console", &person, http.StatusUnauthorized, ""}}
	}
	caller := auth.CallerPerson
	if len(route.Callers) > 0 {
		caller = route.Callers[0]
	}
	otherAudience, unknown := buildStrongToken(route, caller), buildStrongToken(route, NoCaller)
	otherAudience.Audience = "another-service"
	probes := []denialProbe{
		{"no token", nil, http.StatusUnauthorized, challengeToken},
		{"a token for another audience", &otherAudience, http.StatusUnauthorized, challengeToken},
		{"a token without " + auth.CallerClaim, &unknown, http.StatusUnauthorized, challengeToken},
	}
	if route.Permission == "" {
		return probes
	}
	withoutScope := buildStrongToken(route, caller)
	withoutScope.Scopes = nil
	probes = append(probes, denialProbe{string(caller) + " without the scope", &withoutScope, http.StatusForbidden, challengeScope})
	scope := auth.Scope{Callers: route.Callers}
	for _, other := range append([]auth.Caller{auth.CallerPerson, auth.CallerApp, auth.CallerOperator}, services...) {
		if !scope.Takes(other) {
			token := buildStrongToken(route, other)
			probes = append(probes, denialProbe{"caller " + string(other), &token, http.StatusForbidden, challengeScope})
		}
	}
	if route.Money {
		probes = append(probes, listMoneyProbes(route)...)
	}
	return probes
}

func listMoneyProbes(route auth.RouteInfo) []denialProbe {
	unbound := buildStrongToken(route, route.Callers[0])
	unbound.ProofKeyThumbprint = ""
	probes := []denialProbe{{"a token without DPoP", &unbound, http.StatusUnauthorized, challengeToken}}
	if person, ok := findPerson(route); ok {
		token := buildStrongToken(route, person)
		token.AuthMethods, token.MFAPolicy = []string{"pwd"}, auth.MFARequired
		probes = append(probes, denialProbe{"a person without mfa", &token, http.StatusUnauthorized, `error="insufficient_user_authentication"`})
	}
	return probes
}

// buildStrongToken is a token only the kind of caller can make the route refuse: it has the scope, a recent second
// factor and, on a money route, a DPoP key.
func buildStrongToken(route auth.RouteInfo, caller auth.Caller) Token {
	token := Token{Caller: caller}
	if route.Permission != "" {
		token.Scopes = []string{string(route.Permission)}
	}
	if caller.IsPerson() || caller == NoCaller {
		token.AuthMethods, token.AuthTime = []string{"pwd", "otp", "mfa"}, time.Now()
	} else {
		token.Subject = "authtest"
	}
	if route.Money {
		token.ProofKeyThumbprint = DefaultProofKey().ToThumbprint()
	}
	return token
}

func runProbe(handler http.Handler, route auth.RouteInfo, probe denialProbe) (failures []string) {
	defer func() {
		if reached := recover(); reached != nil {
			failures = []string{describeReached(route, probe.name, reached)}
		}
	}()
	rec := serveProbe(handler, buildProbeRequest(route), probe.token)
	challenge := rec.Header().Get("WWW-Authenticate")
	if rec.Code == probe.status && strings.Contains(challenge, probe.challenge) && isRightCode(probe, rec.Body.Bytes()) {
		return nil
	}
	return []string{fmt.Sprintf("%s: %s answered %d %s, want %d %s", route.Pattern, probe.name, rec.Code, challenge, probe.status, probe.challenge)}
}

// isRightCode tells the refusal of kumi-auth from a 403 the operation answered by itself.
func isRightCode(probe denialProbe, body []byte) bool {
	if probe.status != http.StatusForbidden {
		return true
	}
	var problem errs.Problem
	return json.Unmarshal(body, &problem) == nil && problem.Code == errs.InsufficientScope.Code
}

// CheckMatrixFile compares the matrix of the policy, built for the SaaS, with the file at path, and fails naming each
// access that widened and each one that narrowed. With update it writes the file, for the diff to be reviewed.
func CheckMatrixFile(path string, policy *auth.RoutePolicy, update bool) error {
	matrix, err := accessmatrix.Encode(policy)
	if err != nil {
		return err
	}
	if update {
		return os.WriteFile(path, matrix, 0o644)
	}
	committed, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("authtest: %w: run the test with -update and commit the file", err)
	}
	if bytes.Equal(committed, matrix) {
		return nil
	}
	change, err := accessmatrix.Compare(committed, matrix)
	if err != nil {
		return err
	}
	lines := []string{fmt.Sprintf("authtest: %s is not what the contract says: run the test with -update and commit the file", path)}
	for _, access := range change.Widened {
		lines = append(lines, "widened: "+access)
	}
	for _, access := range change.Narrowed {
		lines = append(lines, "narrowed: "+access)
	}
	return errors.New(strings.Join(lines, "\n"))
}
