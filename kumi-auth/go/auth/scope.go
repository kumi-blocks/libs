package auth

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Reach is whose data a scope acts on (ADR 42).
type Reach string

const (
	// ReachOwn is the tenant of the token.
	ReachOwn Reach = "own"
	// ReachCustomers is the control record of other tenants. It exists only in the SaaS.
	ReachCustomers Reach = "customers"
	// ReachInstallation is what belongs to the whole installation, such as plans and signing keys.
	ReachInstallation Reach = "installation"
)

// Grant is what a scope gives to somebody else.
type Grant string

const (
	// GrantCredential creates or changes a way to sign in, or gives access to somebody.
	GrantCredential Grant = "credential"
	// GrantInvitation sends the way to sign in only to the invited person, never to the caller.
	GrantInvitation Grant = "invitation"
)

// Scope is the access rule of one scope of the x-kumi-scopes block. A product may embed it in the type it declares its
// scopes with, and Kagi in the type it reads them with: the same line decides who gets the scope and who uses it.
type Scope struct {
	Name    Permission `json:"name" yaml:"name"`
	Callers []Caller   `json:"callers,omitempty" yaml:"callers,omitempty"`
	Tenant  Reach      `json:"tenant,omitempty" yaml:"tenant,omitempty"`
	Grants  Grant      `json:"grants,omitempty" yaml:"grants,omitempty"`
	Marks   []string   `json:"marks,omitempty" yaml:"marks,omitempty"`
}

// Takes reports whether the caller may hold and use the scope. An operator counts as a person.
func (s Scope) Takes(caller Caller) bool { return isCallerListed(s.Callers, caller) }

// IsServed reports whether the routes of the scope exist in the installation.
func (s Scope) IsServed(installation Installation) bool {
	return s.Tenant != ReachCustomers || installation != InstallationBYOC
}

// Validate checks the rules of ADR 42, section 4, that one scope answers alone.
func (s Scope) Validate() error {
	problems := s.checkWords()
	if len(problems) == 0 {
		problems = append(s.checkCallers(), s.checkGrants()...)
	}
	for i, problem := range problems {
		problems[i] = fmt.Errorf("scope %s: %w", s.Name, problem)
	}
	return errors.Join(problems...)
}

func (s Scope) checkWords() []error {
	var problems []error
	if _, err := ParsePermission(string(s.Name)); err != nil {
		problems = append(problems, err)
	}
	if len(s.Callers) == 0 {
		problems = append(problems, errors.New("declare callers, with person, app, operator or service:<name>"))
	}
	for i, caller := range s.Callers {
		if _, err := ParseCaller(string(caller)); err != nil {
			problems = append(problems, err)
		} else if slices.Contains(s.Callers[:i], caller) {
			problems = append(problems, fmt.Errorf("callers names %s twice", caller))
		}
	}
	switch s.Tenant {
	case ReachOwn, ReachCustomers, ReachInstallation:
	case "":
		problems = append(problems, fmt.Errorf("declare tenant, with %s, %s or %s", ReachOwn, ReachCustomers, ReachInstallation))
	default:
		problems = append(problems, fmt.Errorf("tenant %q is not %s, %s or %s", s.Tenant, ReachOwn, ReachCustomers, ReachInstallation))
	}
	if s.Grants != "" && s.Grants != GrantCredential && s.Grants != GrantInvitation {
		problems = append(problems, fmt.Errorf("grants %q is not %s or %s", s.Grants, GrantCredential, GrantInvitation))
	}
	for _, mark := range s.Marks {
		if !slices.Contains(contractMarks, mark) {
			problems = append(problems, fmt.Errorf("unknown mark %q", mark))
		}
	}
	return problems
}

func (s Scope) checkCallers() []error {
	var problems []error
	for _, caller := range s.Callers {
		_, isService := caller.ReadService()
		isTenantCaller := caller == CallerPerson || caller == CallerApp
		switch {
		case s.Tenant == ReachOwn && !isTenantCaller:
			problems = append(problems, fmt.Errorf("tenant own takes only person and app, not %s: an operator already counts as a person in its own tenant; "+
				"for a route on other tenants declare another scope with tenant customers", caller))
		case s.Tenant == ReachCustomers && isTenantCaller:
			problems = append(problems, fmt.Errorf("tenant customers takes only operator and service:<name>, not %s: take it out of callers or declare tenant own", caller))
		case s.Tenant == ReachInstallation && caller != CallerOperator:
			problems = append(problems, fmt.Errorf("tenant installation takes only operator, not %s: take it out of callers", caller))
		}
		if (caller == CallerApp || isService) && s.has(MarkFreshMFA) {
			problems = append(problems, fmt.Errorf("the mark %s asks for a person, and callers has %s: take one of them out", MarkFreshMFA, caller))
		}
		if isTenantCaller && s.has(markPlatformOnly) {
			problems = append(problems, fmt.Errorf("the mark %s contradicts the caller %s: callers decides, take the mark out", markPlatformOnly, caller))
		}
	}
	return problems
}

func (s Scope) checkGrants() []error {
	var problems []error
	if s.Tenant == ReachCustomers && s.Grants == GrantCredential {
		problems = append(problems, errors.New("tenant customers cannot have grants credential, since the caller would get a way into the customer: "+
			"send it only to the invited person and declare grants invitation"))
	}
	switch {
	case s.Grants == "":
	case slices.Contains(s.Callers, CallerOperator) && !s.has(MarkFreshMFA):
		problems = append(problems, fmt.Errorf("grants %s with the caller operator needs the mark %s", s.Grants, MarkFreshMFA))
	case !s.has(MarkFreshMFA) && !s.has(MarkStepUp):
		problems = append(problems, fmt.Errorf("grants %s needs the mark %s or %s", s.Grants, MarkStepUp, MarkFreshMFA))
	}
	return problems
}

func (s Scope) has(mark string) bool { return slices.Contains(s.Marks, mark) }

// scopeKeys are the keys of a scope in the block. Another one stops the startup of a contract with callers, so a
// misspelled rule is never read as an absent one.
var scopeKeys = []string{"name", "description", "label", "callers", "tenant", "grants", "marks"}

type declaredScope struct {
	Scope

	keys []string
}

func (s *declaredScope) UnmarshalYAML(node *yaml.Node) error {
	if err := node.Decode(&s.Scope); err != nil {
		return err
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		s.keys = append(s.keys, node.Content[i].Value)
	}
	return nil
}

func (s *declaredScope) declaresAccess() bool {
	return slices.ContainsFunc(s.keys, func(key string) bool { return key == "callers" || key == "tenant" || key == "grants" })
}

type scopeBlock struct {
	Scopes []declaredScope `yaml:"scopes"`
}

func (b scopeBlock) listScopes() []Scope {
	scopes := make([]Scope, 0, len(b.Scopes))
	for _, scope := range b.Scopes {
		scopes = append(scopes, scope.Scope)
	}
	return scopes
}

// checkMarks is all that is asked of a block without callers.
func (b scopeBlock) checkMarks() error {
	for _, scope := range b.Scopes {
		for _, mark := range scope.Marks {
			if !slices.Contains(contractMarks, mark) {
				return fmt.Errorf("scope %s has the unknown mark %q in x-kumi-scopes", scope.Name, mark)
			}
		}
	}
	return nil
}

func (b scopeBlock) checkScopes() []error {
	var problems []error
	seen := map[Permission]bool{}
	for _, scope := range b.Scopes {
		if err := scope.Validate(); err != nil {
			problems = append(problems, err)
		}
		if seen[scope.Name] {
			problems = append(problems, fmt.Errorf("scope %s is declared twice", scope.Name))
		}
		seen[scope.Name] = true
		for _, key := range scope.keys {
			if !slices.Contains(scopeKeys, key) {
				problems = append(problems, fmt.Errorf("scope %s has the unknown field %q, want one of %s", scope.Name, key, strings.Join(scopeKeys, ", ")))
			}
		}
	}
	return problems
}
