package auth

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

var openAPIMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

type openAPIDocument struct {
	Security []map[string][]string           `yaml:"security"`
	Paths    map[string]map[string]yaml.Node `yaml:"paths"`
}

type openAPIOperation struct {
	Security *[]map[string][]string `yaml:"security"`
}

// NewRoutePolicyFromOpenAPI builds the route policy from the product contract, in JSON or YAML. Each operation must
// name exactly one scope of one of the security schemes (a product may document its DPoP operations under their own
// scheme), in its own security requirement or in the document default; the route pattern is "METHOD /path", as
// net/http registers it.
func NewRoutePolicyFromOpenAPI(spec []byte, scheme string, more ...string) (*RoutePolicy, error) {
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
	permissions := map[string]Permission{}
	var problems []error
	for path, item := range doc.Paths {
		for _, method := range openAPIMethods {
			node, ok := item[method]
			if !ok {
				continue
			}
			pattern := strings.ToUpper(method) + " " + path
			var op openAPIOperation
			if err := node.Decode(&op); err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", pattern, err))
				continue
			}
			permission, err := readOperationPermission(op, doc.Security, schemes)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", pattern, err))
				continue
			}
			permissions[pattern] = permission
		}
	}
	if err := errors.Join(problems...); err != nil {
		return nil, fmt.Errorf("auth: OpenAPI contract: %w", err)
	}
	return NewRoutePolicy(permissions)
}

func readOperationPermission(op openAPIOperation, defaults []map[string][]string, schemes []string) (Permission, error) {
	security := defaults
	if op.Security != nil {
		security = *op.Security
	}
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
