package auth

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	pathParameter = regexp.MustCompile(`\{([^}]+)\}`)
	camelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// credentialWords end the name of a field that gives a way to sign in.
var credentialWords = []string{"password", "passphrase", "secret", "credential", "link", "url", "token"}

// plainTypes are the types of a field that says something about a credential without carrying it.
var plainTypes = []string{"boolean", "integer", "number", "null"}

// buildAccessPolicy checks the rules of ADR 42, section 4, over the whole contract, so a mistake shows the same way in
// every installation, and then leaves out what the installation does not serve.
func buildAccessPolicy(doc openAPIDocument, routes []contractRoute, schemes []string, spec []byte, installation Installation) (*RoutePolicy, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(spec, &root); err != nil {
		return nil, err
	}
	scopes := map[Permission]Scope{}
	for _, scope := range doc.Scopes.listScopes() {
		scopes[scope.Name] = scope
	}
	problems := doc.Scopes.checkScopes()
	schema := schemaReader{root: &root}
	policy := &RoutePolicy{routes: map[string]*RouteInfo{}, absent: map[string]bool{}}
	used := map[Permission]bool{}
	for _, route := range routes {
		info, err := route.buildInfo(scopes, schemes)
		if err == nil {
			used[info.Permission] = true
			err = route.checkFields(schema, info)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", route.pattern, err))
			continue
		}
		if !scopes[info.Permission].IsServed(installation) {
			policy.absent[route.pattern] = true
			continue
		}
		policy.routes[route.pattern] = &info
	}
	for _, name := range slices.Sorted(maps.Keys(scopes)) {
		if !used[name] {
			problems = append(problems, fmt.Errorf("scope %s has no route: take it out of x-kumi-scopes or name it in the security of an operation", name))
		}
	}
	if err := errors.Join(problems...); err != nil {
		return nil, err
	}
	if err := checkInstallation(installation, doc.Scopes.listScopes()); err != nil {
		return nil, err
	}
	return policy, nil
}

func (r contractRoute) buildInfo(scopes map[Permission]Scope, schemes []string) (RouteInfo, error) {
	open := RouteInfo{Pattern: r.pattern, OperationID: r.operation.OperationID, Sensitive: r.operation.Audit != nil}
	if r.operation.Open != nil {
		open.Open = *r.operation.Open
		return open, errors.Join(r.checkOpen(schemes), r.checkService(Scope{}))
	}
	permission, err := r.readPermission(schemes)
	if err != nil {
		return open, fmt.Errorf("%w, or declare x-kumi-open with a class and a reason", err)
	}
	scope, ok := scopes[permission]
	if !ok {
		return open, fmt.Errorf("the scope %s is not in x-kumi-scopes: declare it there with callers and tenant", permission)
	}
	if err = r.checkService(scope); err != nil {
		return open, err
	}
	info := scope.toRouteInfo()
	info.Pattern, info.OperationID, info.Sensitive = open.Pattern, open.OperationID, open.Sensitive
	return info, nil
}

// checkService keeps a service that acts in a customer away from its data (ADR 42 section 3). Only a person can tell what
// an answer has, so each operation says why a service may call it, and a new one does not reach the service by accident.
func (r contractRoute) checkService(scope Scope) error {
	reason := r.operation.ServiceReason
	i := slices.IndexFunc(scope.Callers, func(c Caller) bool { _, isService := c.ReadService(); return isService })
	if scope.Tenant != ReachOwn || i < 0 {
		if reason != nil {
			return errors.New("has x-kumi-service, and no scope with tenant own lets a service call it: take it out")
		}
		return nil
	}
	if r.operation.Audit != nil {
		return fmt.Errorf("reads sensitive data, and the scope %s takes %s: a service never reads the data of a customer, so use another scope", scope.Name, scope.Callers[i])
	}
	if reason == nil || strings.TrimSpace(*reason) == "" {
		return fmt.Errorf("the scope %s takes %s in the tenant of the token: say in x-kumi-service why the operation gives it no data of the customer", scope.Name, scope.Callers[i])
	}
	return nil
}

// checkOpen keeps the security of an open operation true to its class.
func (r contractRoute) checkOpen(schemes []string) error {
	if err := r.operation.Open.validate(); err != nil {
		return err
	}
	var names []string
	for _, requirement := range *r.operation.Security {
		for name, scopes := range requirement {
			if len(scopes) > 0 {
				return errors.New("has a scope and x-kumi-open: keep one of them")
			}
			names = append(names, name)
		}
	}
	isToken := len(names) == 1 && slices.Contains(schemes, names[0])
	switch class := r.operation.Open.Class; {
	case class == OpenToken && !isToken:
		return fmt.Errorf("x-kumi-open %s needs security with %s and no scope", class, strings.Join(schemes, " or "))
	case class == OpenPublic && len(names) > 0:
		return fmt.Errorf("x-kumi-open %s needs an empty security", class)
	case class == OpenConsole && (len(names) != 1 || isToken):
		return fmt.Errorf("x-kumi-open %s needs security with the scheme of the assertion of the console", class)
	}
	return nil
}

// checkFields refuses a request that chooses the tenant where the token decides it, and an answer that hands the caller
// a way into a customer.
func (r contractRoute) checkFields(schema schemaReader, info RouteInfo) error {
	if info.Tenant == ReachOwn || info.Open.Class == OpenToken {
		where, err := schema.findTenantField(r)
		if err != nil {
			return err
		}
		if where != "" {
			return fmt.Errorf("takes the tenant in %s, and it acts only on the tenant of the token: take the field out, or use a scope with tenant customers", where)
		}
	}
	if info.Tenant == ReachCustomers {
		where, err := schema.findCredentialField(r)
		if err != nil {
			return err
		}
		if where != "" {
			return fmt.Errorf("answers %s, and a route on customers never gives the caller a way to sign in: take the field out of the answer", where)
		}
	}
	return nil
}

type schemaReader struct {
	root *yaml.Node
}

func (s schemaReader) findTenantField(r contractRoute) (string, error) {
	for _, match := range pathParameter.FindAllStringSubmatch(r.path, -1) {
		if isTenantName(match[1]) {
			return "the path (" + match[1] + ")", nil
		}
	}
	parameters := []*yaml.Node{findChild(&r.node, "parameters"), findChild(s.root, "paths", r.path, "parameters")}
	for _, list := range parameters {
		if list == nil {
			continue
		}
		for _, item := range list.Content {
			parameter, err := s.resolve(item)
			if err != nil {
				return "", err
			}
			if name := readText(findChild(parameter, "name")); isTenantName(name) {
				return "the " + readText(findChild(parameter, "in")) + " (" + name + ")", nil
			}
		}
	}
	body, err := s.resolve(findChild(&r.node, "requestBody"))
	if err != nil {
		return "", err
	}
	field, err := s.findField(body, func(name string, _ *yaml.Node) bool { return isTenantName(name) })
	if field != "" {
		field = "the body (" + field + ")"
	}
	return field, err
}

func (s schemaReader) findCredentialField(r contractRoute) (string, error) {
	responses := findChild(&r.node, "responses")
	if responses == nil {
		return "", nil
	}
	for i := 1; i < len(responses.Content); i += 2 {
		response, err := s.resolve(responses.Content[i])
		if err != nil {
			return "", err
		}
		field, err := s.findField(response, isCredentialField)
		if err != nil || field != "" {
			return field, err
		}
	}
	return "", nil
}

// findField answers the path of the first property that matches in the schemas of a request body or response.
func (s schemaReader) findField(message *yaml.Node, matches func(name string, schema *yaml.Node) bool) (string, error) {
	content := findChild(message, "content")
	if content == nil {
		return "", nil
	}
	search := fieldSearch{schemaReader: s, matches: matches, seen: map[*yaml.Node]bool{}}
	for i := 1; i < len(content.Content); i += 2 {
		if field, err := search.walk(findChild(content.Content[i], "schema"), ""); err != nil || field != "" {
			return field, err
		}
	}
	return "", nil
}

type fieldSearch struct {
	schemaReader

	matches func(name string, schema *yaml.Node) bool
	seen    map[*yaml.Node]bool
}

var (
	schemaChildren = []string{"items", "additionalProperties", "not", "if", "then", "else"}
	schemaLists    = []string{"allOf", "oneOf", "anyOf", "prefixItems"}
)

func (f fieldSearch) walk(node *yaml.Node, at string) (string, error) {
	schema, err := f.resolve(node)
	if err != nil || schema == nil || f.seen[schema] {
		return "", err
	}
	f.seen[schema] = true
	if properties := findChild(schema, "properties"); properties != nil {
		for i := 0; i+1 < len(properties.Content); i += 2 {
			name := properties.Content[i].Value
			property, err := f.resolve(properties.Content[i+1])
			if err != nil {
				return "", err
			}
			if f.matches(name, property) {
				return at + name, nil
			}
			if field, err := f.walk(property, at+name+"."); err != nil || field != "" {
				return field, err
			}
		}
	}
	for _, child := range f.listChildren(schema) {
		if field, err := f.walk(child, at); err != nil || field != "" {
			return field, err
		}
	}
	return "", nil
}

func (f fieldSearch) listChildren(schema *yaml.Node) []*yaml.Node {
	var children []*yaml.Node
	for _, key := range schemaChildren {
		if child := findChild(schema, key); child != nil {
			children = append(children, child)
		}
	}
	for _, key := range schemaLists {
		if list := findChild(schema, key); list != nil {
			children = append(children, list.Content...)
		}
	}
	return children
}

// resolve follows the $ref of a node inside the document.
func (s schemaReader) resolve(node *yaml.Node) (*yaml.Node, error) {
	for range 100 {
		reference := readText(findChild(node, "$ref"))
		if reference == "" {
			return node, nil
		}
		path, ok := strings.CutPrefix(reference, "#/")
		if !ok {
			return nil, fmt.Errorf("the reference %s is not inside the contract", reference)
		}
		keys := strings.Split(path, "/")
		for i, key := range keys {
			keys[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(key)
		}
		if node = findChild(s.root, keys...); node == nil {
			return nil, fmt.Errorf("the reference %s does not exist", reference)
		}
	}
	return nil, errors.New("the contract has a reference to itself")
}

func findChild(node *yaml.Node, path ...string) *yaml.Node {
	for _, key := range path {
		if node = readMapping(node); node == nil {
			return nil
		}
		var found *yaml.Node
		for i := 0; i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == key {
				found = node.Content[i+1]
				break
			}
		}
		if found != nil && found.Kind == yaml.AliasNode {
			found = found.Alias
		}
		node = found
	}
	return node
}

func readMapping(node *yaml.Node) *yaml.Node {
	for node != nil {
		switch {
		case node.Kind == yaml.AliasNode:
			node = node.Alias
		case node.Kind == yaml.DocumentNode && len(node.Content) > 0:
			node = node.Content[0]
		case node.Kind == yaml.MappingNode:
			return node
		default:
			return nil
		}
	}
	return nil
}

func readText(node *yaml.Node) string {
	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}
	return node.Value
}

func splitName(name string) []string {
	return strings.FieldsFunc(strings.ToLower(camelBoundary.ReplaceAllString(name, "${1}_${2}")), func(r rune) bool { return r == '_' || r == '-' })
}

func isTenantName(name string) bool {
	return strings.HasSuffix(strings.Join(splitName(name), "_"), "tenant_id")
}

// isCredentialField goes by the last word of the name: a flag or a number about a credential, such as has_password, is
// not one.
func isCredentialField(name string, schema *yaml.Node) bool {
	if types := listTypes(schema); len(types) > 0 && !slices.ContainsFunc(types, func(t string) bool { return !slices.Contains(plainTypes, t) }) {
		return false
	}
	words := splitName(name)
	return len(words) > 0 && slices.Contains(credentialWords, strings.TrimSuffix(words[len(words)-1], "s"))
}

func listTypes(schema *yaml.Node) []string {
	node := findChild(schema, "type")
	if node == nil {
		return nil
	}
	if node.Kind == yaml.ScalarNode {
		return []string{node.Value}
	}
	types := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		types = append(types, item.Value)
	}
	return types
}
