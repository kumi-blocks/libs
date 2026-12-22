package auth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
)

type Permission string

var permissionPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(:[a-z][a-z0-9_]*)+$`)

func ParsePermission(s string) (Permission, error) {
	if !permissionPattern.MatchString(s) {
		return "", fmt.Errorf("auth: permission %q must be resource:action, lowercase", s)
	}
	return Permission(s), nil
}

func (c Claims) Allows(p Permission) bool {
	return p != "" && slices.Contains(c.Scopes, string(p))
}

func Require(ctx context.Context, p Permission) error {
	claims, ok := FromContext(ctx)
	if !ok {
		return errs.New(errs.Unauthenticated, "no verified token")
	}
	if !claims.Allows(p) {
		return errs.Newf(errs.InsufficientScope, "scope %s is required", p)
	}
	return nil
}

// RoutePolicy is who may call each route, resolved when it is built: a request costs one read of a map and comparisons.
type RoutePolicy struct {
	routes map[string]*RouteInfo
	absent map[string]bool
	// declaresCallers is false for a contract without callers (before ADR 42) and for a policy built from a map: the
	// kind of caller is not checked, and a person is told from an app by amr.
	declaresCallers bool
}

// RouteInfo is what the policy knows of a route: its permission, the operationId of the contract, whether reading
// it is sensitive for the audit trail (x-kumi-audit: sensitive, ADR 23), the marks of its scope (ADR 40) and who may
// call it on whose tenant (ADR 42). Open is set only on a route without a scope. The slices are not to be changed.
type RouteInfo struct {
	Pattern     string
	OperationID string
	Permission  Permission
	Sensitive   bool
	Money       bool
	StepUp      bool
	FreshMFA    bool
	Callers     []Caller
	Tenant      Reach
	Grants      Grant
	Open        OpenRoute
}

func NewRoutePolicy(permissions map[string]Permission, authenticatedOnly ...string) (*RoutePolicy, error) {
	p := &RoutePolicy{routes: make(map[string]*RouteInfo, len(permissions)+len(authenticatedOnly)), absent: map[string]bool{}}
	for pattern, permission := range permissions {
		if _, err := ParsePermission(string(permission)); err != nil {
			return nil, fmt.Errorf("route %q: %w", pattern, err)
		}
		p.routes[pattern] = &RouteInfo{Pattern: pattern, Permission: permission, Money: IsMoneyPermission(permission)}
	}
	for _, pattern := range authenticatedOnly {
		if route, ok := p.routes[pattern]; ok && route.Permission != "" {
			return nil, fmt.Errorf("auth: route %q has a permission and is also authenticated-only", pattern)
		}
		p.routes[pattern] = &RouteInfo{Pattern: pattern, Open: OpenRoute{Class: OpenToken}}
	}
	return p, nil
}

// Authorize applies the rule of the route to the verified token in ctx: the kind of caller, the scope and the second
// factor, in this order (ADR 42 section 6). ReadDenialReason answers which one refused.
func (p *RoutePolicy) Authorize(ctx context.Context, pattern string) error {
	claims, hasToken := FromContext(ctx)
	route, ok := p.routes[pattern]
	switch {
	case !ok && p.absent[pattern]:
		return errs.Newf(errs.NotFound, "route %s does not exist in this installation", pattern)
	case !ok:
		return deny(ctx, claims, DeniedScope, errs.Newf(errs.InsufficientScope, "route %q has no permission defined", pattern))
	case !hasToken:
		return errs.New(errs.Unauthenticated, "no verified token")
	case p.declaresCallers && claims.Caller == "":
		return deny(ctx, claims, DeniedCaller, errs.New(errs.Unauthenticated, "token has no known "+CallerClaim))
	case route.Open.Class == OpenToken:
		return nil
	case route.Permission == "":
		return deny(ctx, claims, DeniedScope, errs.Newf(errs.InsufficientScope, "route %q is %s and takes no token", pattern, route.Open.Class))
	case p.declaresCallers && !isCallerListed(route.Callers, claims.Caller):
		return deny(ctx, claims, DeniedCaller, errs.Newf(errs.InsufficientScope, "scope %s does not take the caller %s", route.Permission, claims.Caller))
	case !claims.Allows(route.Permission):
		return deny(ctx, claims, DeniedScope, errs.Newf(errs.InsufficientScope, "scope %s is required", route.Permission))
	}
	if err := p.checkMarks(ctx, claims, route); err != nil {
		return deny(ctx, claims, DeniedSecondFactor, err)
	}
	return nil
}

func (p *RoutePolicy) checkMarks(ctx context.Context, claims Claims, route *RouteInfo) error {
	isPerson := claims.hasAuthMethods()
	if p.declaresCallers {
		isPerson = claims.Caller.IsPerson()
	}
	if route.Money {
		if err := requireMoneyAuthentication(ctx, claims, isPerson, route.Permission); err != nil {
			return err
		}
	}
	switch {
	case route.FreshMFA:
		return requireFreshMFA(ctx, claims, isPerson, route.Permission)
	case route.StepUp:
		return requireStepUp(ctx, claims, isPerson, route.Permission)
	}
	return nil
}

// ReadRoute answers what the policy knows of the route pattern; false for a pattern it does not cover.
func (p *RoutePolicy) ReadRoute(pattern string) (RouteInfo, bool) {
	route, ok := p.routes[pattern]
	if !ok {
		return RouteInfo{}, false
	}
	return *route, true
}

// DeclaresCallers reports whether the policy comes from a contract with callers, so the kind of caller is enforced.
func (p *RoutePolicy) DeclaresCallers() bool { return p.declaresCallers }

// IsAbsent reports whether the contract has the route but this installation does not: the service leaves it out of its
// router, so it answers 404 (ADR 42).
func (p *RoutePolicy) IsAbsent(pattern string) bool { return p.absent[pattern] }

func (p *RoutePolicy) ListAbsent() []string { return slices.Sorted(maps.Keys(p.absent)) }

// WithMoneyPermissions marks more permissions of the product as moving money, on top of MoneyPermissions.
func (p *RoutePolicy) WithMoneyPermissions(permissions ...Permission) *RoutePolicy {
	for _, route := range p.routes {
		if route.Permission != "" && slices.Contains(permissions, route.Permission) {
			route.Money = true
		}
	}
	return p
}

// WithOperations names the operationId of each route pattern, for a policy built from a map rather than from the
// contract: the access records of the audit trail carry it as the route (ADR 23, ADR 25).
func (p *RoutePolicy) WithOperations(operations map[string]string) *RoutePolicy {
	for pattern, id := range operations {
		if route, ok := p.routes[pattern]; ok {
			route.OperationID = id
		}
	}
	return p
}

// AddOpenRoutes adds the routes the service answers outside its contract, each with the class and the reason an
// x-kumi-open would give. Only a contract with callers takes them.
func (p *RoutePolicy) AddOpenRoutes(routes map[string]OpenRoute) error {
	if !p.declaresCallers {
		return errors.New("auth: open routes need a contract with callers in x-kumi-scopes")
	}
	var problems []error
	for _, pattern := range slices.Sorted(maps.Keys(routes)) {
		if err := routes[pattern].validate(); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", pattern, err))
			continue
		}
		if _, ok := p.routes[pattern]; ok || p.absent[pattern] {
			problems = append(problems, fmt.Errorf("%s: is already in the contract", pattern))
			continue
		}
		p.routes[pattern] = &RouteInfo{Pattern: pattern, Open: routes[pattern]}
	}
	return errors.Join(problems...)
}

func (p *RoutePolicy) ListPatterns() []string { return slices.Sorted(maps.Keys(p.routes)) }

func (p *RoutePolicy) ListPermissions() []Permission {
	var permissions []Permission
	for _, route := range p.routes {
		if route.Permission != "" && !slices.Contains(permissions, route.Permission) {
			permissions = append(permissions, route.Permission)
		}
	}
	slices.Sort(permissions)
	return permissions
}
