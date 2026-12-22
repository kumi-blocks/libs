package auth

import (
	"context"
	"fmt"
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

type RoutePolicy struct {
	permissions       map[string]Permission
	authenticatedOnly map[string]bool
	money             map[Permission]bool
	stepUp            map[Permission]bool
	freshMFA          map[Permission]bool
	operations        map[string]string
	sensitive         map[string]bool
}

// RouteInfo is what the policy knows of a route: its permission, the operationId of the contract, whether reading
// it is sensitive for the audit trail (x-kumi-audit: sensitive, ADR 23) and the marks of its scope (ADR 40).
type RouteInfo struct {
	Pattern     string
	OperationID string
	Permission  Permission
	Sensitive   bool
	StepUp      bool
	FreshMFA    bool
}

func NewRoutePolicy(permissions map[string]Permission, authenticatedOnly ...string) (*RoutePolicy, error) {
	p := &RoutePolicy{
		permissions: make(map[string]Permission, len(permissions)), authenticatedOnly: map[string]bool{}, money: map[Permission]bool{},
		operations: map[string]string{}, sensitive: map[string]bool{},
	}
	for _, m := range MoneyPermissions {
		p.money[m] = true
	}
	for pattern, permission := range permissions {
		if _, err := ParsePermission(string(permission)); err != nil {
			return nil, fmt.Errorf("route %q: %w", pattern, err)
		}
		p.permissions[pattern] = permission
	}
	for _, pattern := range authenticatedOnly {
		if _, ok := p.permissions[pattern]; ok {
			return nil, fmt.Errorf("auth: route %q has a permission and is also authenticated-only", pattern)
		}
		p.authenticatedOnly[pattern] = true
	}
	return p, nil
}

func (p *RoutePolicy) Authorize(ctx context.Context, pattern string) error {
	if p.authenticatedOnly[pattern] {
		if _, ok := FromContext(ctx); !ok {
			return errs.New(errs.Unauthenticated, "no verified token")
		}
		return nil
	}
	permission, ok := p.permissions[pattern]
	if !ok {
		return errs.Newf(errs.InsufficientScope, "route %q has no permission defined", pattern)
	}
	if err := Require(ctx, permission); err != nil {
		return err
	}
	claims, _ := FromContext(ctx)
	if p.money[permission] {
		if err := requireMoneyAuthentication(ctx, claims, permission); err != nil {
			return err
		}
	}
	switch {
	case p.freshMFA[permission]:
		return requireFreshMFA(ctx, claims, permission)
	case p.stepUp[permission]:
		return requireStepUp(ctx, claims, permission)
	}
	return nil
}

// ReadRoute answers what the policy knows of the route pattern; false for a pattern it does not cover.
func (p *RoutePolicy) ReadRoute(pattern string) (RouteInfo, bool) {
	permission, ok := p.permissions[pattern]
	if !ok && !p.authenticatedOnly[pattern] {
		return RouteInfo{}, false
	}
	return RouteInfo{
		Pattern: pattern, OperationID: p.operations[pattern], Permission: permission, Sensitive: p.sensitive[pattern],
		StepUp: p.stepUp[permission], FreshMFA: p.freshMFA[permission],
	}, true
}

// WithMoneyPermissions marks more permissions of the product as moving money, on top of MoneyPermissions.
func (p *RoutePolicy) WithMoneyPermissions(permissions ...Permission) *RoutePolicy {
	for _, permission := range permissions {
		p.money[permission] = true
	}
	return p
}

// WithOperations names the operationId of each route pattern, for a policy built from a map rather than from the
// contract: the access records of the audit trail carry it as the route (ADR 23, ADR 25).
func (p *RoutePolicy) WithOperations(operations map[string]string) *RoutePolicy {
	for pattern, id := range operations {
		p.operations[pattern] = id
	}
	return p
}

func (p *RoutePolicy) ListPatterns() []string {
	patterns := make([]string, 0, len(p.permissions)+len(p.authenticatedOnly))
	for pattern := range p.permissions {
		patterns = append(patterns, pattern)
	}
	for pattern := range p.authenticatedOnly {
		patterns = append(patterns, pattern)
	}
	slices.Sort(patterns)
	return patterns
}

func (p *RoutePolicy) ListPermissions() []Permission {
	var permissions []Permission
	for _, permission := range p.permissions {
		if !slices.Contains(permissions, permission) {
			permissions = append(permissions, permission)
		}
	}
	slices.Sort(permissions)
	return permissions
}
