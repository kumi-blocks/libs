package auth

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// CallerClaim is the claim Kagi signs with the kind of caller the token was issued to (ADR 42).
const CallerClaim = "kumi_caller"

// Caller is a kind of caller: a person, an app, an operator or one service of Kumi, such as service:kanri.
type Caller string

const (
	// CallerPerson is a person in their own tenant.
	CallerPerson Caller = "person"
	// CallerApp is an app a tenant created.
	CallerApp Caller = "app"
	// CallerOperator is a person of the tenant that operates the installation. It is also a person in its own tenant.
	CallerOperator Caller = "operator"

	servicePrefix = "service:"
)

var servicePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// BuildServiceCaller is the caller of a service of Kumi that proves itself with its own key.
func BuildServiceCaller(name string) (Caller, error) {
	if !servicePattern.MatchString(name) {
		return "", fmt.Errorf("auth: service name %q must be up to 32 lowercase letters, digits and hyphens", name)
	}
	return Caller(servicePrefix + name), nil
}

func ParseCaller(s string) (Caller, error) {
	switch c := Caller(s); c {
	case CallerPerson, CallerApp, CallerOperator:
		return c, nil
	}
	if name, ok := strings.CutPrefix(s, servicePrefix); ok {
		return BuildServiceCaller(name)
	}
	return "", fmt.Errorf("auth: caller %q is not person, app, operator or service:<name>", s)
}

// IsPerson tells a human, operators included, from an app and a service.
func (c Caller) IsPerson() bool { return c == CallerPerson || c == CallerOperator }

// ReadService answers the name of the service, and false for the other kinds.
func (c Caller) ReadService() (string, bool) { return strings.CutPrefix(string(c), servicePrefix) }

// readKind is the caller without the name of the service, for a metric.
func (c Caller) readKind() string {
	if _, ok := c.ReadService(); ok {
		return "service"
	}
	return string(c)
}

func isCallerListed(callers []Caller, caller Caller) bool {
	for _, listed := range callers {
		if listed == caller || listed == CallerPerson && caller == CallerOperator {
			return true
		}
	}
	return false
}

// ReadCallingService answers the name of the service that sent the request in ctx, and false for every other caller.
func ReadCallingService(ctx context.Context) (string, bool) {
	claims, ok := FromContext(ctx)
	if !ok {
		return "", false
	}
	return claims.Caller.ReadService()
}
