package auth

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

var openAPIMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// AuditSensitive is the only value of the x-kumi-audit extension: reading the operation goes to the audit trail
// when the tenant asks for sensitive reads (ADR 23). Without it the operation is an ordinary read.
const AuditSensitive = "sensitive"

// OpenClass is why a route has no scope (ADR 42).
type OpenClass string

const (
	// OpenPublic takes a request without a token, such as health, JWKS and the docs.
	OpenPublic OpenClass = "public"
	// OpenToken takes any valid token, such as the catalog and the brand.
	OpenToken OpenClass = "token"
	// OpenConsole takes the assertion of the console, at the sign-in.
	OpenConsole OpenClass = "console"
)

// OpenRoute is the x-kumi-open extension of an operation without a scope. The middleware answers only OpenToken
// routes: the service mounts the others outside it.
type OpenRoute struct {
	Class  OpenClass `json:"class" yaml:"class"`
	Reason string    `json:"reason" yaml:"reason"`
}

func (o OpenRoute) validate() error {
	switch o.Class {
	case OpenPublic, OpenToken, OpenConsole:
	default:
		return fmt.Errorf("x-kumi-open has the class %q, want %s, %s or %s", o.Class, OpenPublic, OpenToken, OpenConsole)
	}
	if strings.TrimSpace(o.Reason) == "" {
		return errors.New("x-kumi-open needs a reason")
	}
	return nil
}

type openAPIDocument struct {
	Security []map[string][]string           `yaml:"security"`
	Paths    map[string]map[string]yaml.Node `yaml:"paths"`
	Scopes   scopeBlock                      `yaml:"x-kumi-scopes"`
}

type openAPIOperation struct {
	Security    *[]map[string][]string `yaml:"security"`
	OperationID string                 `yaml:"operationId"`
	Audit       *string                `yaml:"x-kumi-audit"`
	Open        *OpenRoute             `yaml:"x-kumi-open"`
	// ServiceReason is why a service of Kumi may call an operation on the tenant of its token (ADR 42 section 3).
	ServiceReason *string `yaml:"x-kumi-service"`
}

type contractRoute struct {
	pattern   string
	path      string
	node      yaml.Node
	operation openAPIOperation
}

// NewRoutePolicyFromOpenAPI builds the route policy from the product contract, in JSON or YAML. Each operation must
// name exactly one scope of one of the security schemes (a product may document its DPoP operations under their own
// scheme), in its own security requirement or in the document default; the route pattern is "METHOD /path", as
// net/http registers it. An operation without a scope declares x-kumi-open. The policy also keeps the operationId and
// the x-kumi-audit class of each operation.
//
// Every scope of the x-kumi-scopes block declares callers and tenant, and the contract must keep the rules of ADR 42,
// section 4: one that does not stops the startup. An operation whose scope lets a service act in the tenant of its token
// says why in x-kumi-service, and is never x-kumi-audit: sensitive.
func NewRoutePolicyFromOpenAPI(spec []byte, scheme string, more ...string) (*RoutePolicy, error) {
	return NewInstallationPolicyFromOpenAPI(spec, "", scheme, more...)
}

// NewInstallationPolicyFromOpenAPI is NewRoutePolicyFromOpenAPI for a contract with scopes on customers, whose routes
// exist only in the SaaS: in byoc they are absent from the policy. An empty installation is an error there.
func NewInstallationPolicyFromOpenAPI(spec []byte, installation Installation, scheme string, more ...string) (*RoutePolicy, error) {
	schemes := append([]string{scheme}, more...)
	if slices.Contains(schemes, "") {
		return nil, errors.New("auth: the OpenAPI security scheme is required")
	}
	var doc openAPIDocument
	if err := yaml.Unmarshal(spec, &doc); err != nil {
		return nil, fmt.Errorf("auth: read OpenAPI contract: %w", err)
	}
	if len(doc.Paths) == 0 {
		return nil, errors.New("auth: the OpenAPI contract has no paths")
	}
	routes, err := doc.readRoutes()
	if err != nil {
		return nil, fmt.Errorf("auth: OpenAPI contract: %w", err)
	}
	policy, err := buildAccessPolicy(doc, routes, schemes, spec, installation)
	if err != nil {
		return nil, fmt.Errorf("auth: OpenAPI contract: %w", err)
	}
	return policy, nil
}

func (d openAPIDocument) readRoutes() ([]contractRoute, error) {
	var routes []contractRoute
	var problems []error
	for _, path := range slices.Sorted(maps.Keys(d.Paths)) {
		for _, method := range openAPIMethods {
			node, ok := d.Paths[path][method]
			if !ok {
				continue
			}
			route := contractRoute{pattern: strings.ToUpper(method) + " " + path, path: path, node: node}
			if err := node.Decode(&route.operation); err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", route.pattern, err))
				continue
			}
			if audit := route.operation.Audit; audit != nil && *audit != AuditSensitive {
				problems = append(problems, fmt.Errorf("%s: x-kumi-audit %q, only %s is accepted", route.pattern, *audit, AuditSensitive))
				continue
			}
			if route.operation.Security == nil {
				route.operation.Security = &d.Security
			}
			routes = append(routes, route)
		}
	}
	return routes, errors.Join(problems...)
}

func (r contractRoute) readPermission(schemes []string) (Permission, error) {
	security := *r.operation.Security
	if len(security) != 1 || len(security[0]) != 1 {
		return "", fmt.Errorf("must name exactly one %s scope in its security requirement", strings.Join(schemes, " or "))
	}
	for _, scheme := range schemes {
		if scopes := security[0][scheme]; len(scopes) == 1 {
			return ParsePermission(scopes[0])
		}
	}
	return "", fmt.Errorf("must name exactly one %s scope in its security requirement", strings.Join(schemes, " or "))
}
