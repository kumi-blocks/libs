package auth

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// buildContract is a contract with the route PUT /scopes/<n> for each scope.
func buildContract(scopes ...Scope) []byte {
	paths := map[string]any{}
	for i, scope := range scopes {
		operation := map[string]any{"operationId": fmt.Sprintf("useScope%d", i), "security": []any{map[string]any{"bearerAuth": []any{scope.Name}}}}
		if scope.Tenant == ReachOwn && slices.ContainsFunc(scope.Callers, func(c Caller) bool { return strings.HasPrefix(string(c), "service:") }) {
			operation["x-kumi-service"] = "It answers nothing"
		}
		paths[fmt.Sprintf("/scopes/%d", i)] = map[string]any{"put": operation}
	}
	spec, err := json.Marshal(map[string]any{"paths": paths, scopesKey: map[string]any{"scopes": scopes}})
	if err != nil {
		panic(err)
	}
	return spec
}

const scopesKey = "x-kumi-scopes"

func newContractServer(t *testing.T, v *Verifier, spec []byte, installation Installation, recorder AccessRecorder) http.Handler {
	t.Helper()
	policy, err := NewInstallationPolicyFromOpenAPI(spec, installation, "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	var opts []MiddlewareOption
	if recorder != nil {
		opts = append(opts, WithAccessAudit(recorder))
	}
	authenticate := NewMiddleware(v, policy, fakeResolver{}, slog.New(slog.DiscardHandler), opts...)
	mux := http.NewServeMux()
	for _, pattern := range append(policy.ListPatterns(), policy.ListAbsent()...) {
		mux.Handle(pattern, authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))
	}
	return mux
}

func TestTheRulesOfAScopeStopTheStartup(t *testing.T) {
	name := Permission("kagi:tenants:apply")
	for problem, scope := range map[string]Scope{
		"declare callers":                                             {Tenant: ReachOwn},
		"declare tenant, with own":                                    {Callers: []Caller{CallerPerson}},
		`caller "robot" is not person`:                                {Callers: []Caller{"robot"}, Tenant: ReachOwn},
		`service name "" must be`:                                     {Callers: []Caller{"service:"}, Tenant: ReachCustomers},
		"callers names person twice":                                  {Callers: []Caller{CallerPerson, CallerPerson}, Tenant: ReachOwn},
		`tenant "all" is not own`:                                     {Callers: []Caller{CallerPerson}, Tenant: "all"},
		`grants "password" is not credential`:                         {Callers: []Caller{CallerPerson}, Tenant: ReachOwn, Grants: "password"},
		`unknown mark "freshmfa"`:                                     {Callers: []Caller{CallerPerson}, Tenant: ReachOwn, Marks: []string{"freshmfa"}},
		"own takes only person, app and service:<name>, not operator": {Callers: []Caller{CallerOperator}, Tenant: ReachOwn},
		"a service never gives access to a customer":                  {Callers: []Caller{CallerPerson, "service:a"}, Tenant: ReachOwn, Grants: GrantCredential, Marks: []string{MarkStepUp}},
		"customers takes only operator and service":                   {Callers: []Caller{CallerPerson}, Tenant: ReachCustomers},
		"installation takes only operator, not app":                   {Callers: []Caller{CallerApp}, Tenant: ReachInstallation},
		"installation takes only operator, not service":               {Callers: []Caller{"service:a"}, Tenant: ReachInstallation},
		"customers cannot have grants credential":                     {Callers: []Caller{CallerOperator}, Tenant: ReachCustomers, Grants: GrantCredential, Marks: []string{MarkFreshMFA}},
		"credential needs the mark step_up or":                        {Callers: []Caller{CallerPerson}, Tenant: ReachOwn, Grants: GrantCredential},
		"invitation needs the mark step_up or":                        {Callers: []Caller{"service:a"}, Tenant: ReachCustomers, Grants: GrantInvitation, Marks: []string{markMoney}},
		"with the caller operator needs the mark fresh":               {Callers: []Caller{CallerOperator}, Tenant: ReachCustomers, Grants: GrantInvitation, Marks: []string{MarkStepUp}},
		"asks for a person, and callers has app":                      {Callers: []Caller{CallerPerson, CallerApp}, Tenant: ReachOwn, Marks: []string{MarkFreshMFA}},
		"asks for a person, and callers has service:a":                {Callers: []Caller{"service:a"}, Tenant: ReachCustomers, Marks: []string{MarkFreshMFA}},
		`unknown mark "platform_only"`:                                {Callers: []Caller{CallerOperator}, Tenant: ReachInstallation, Marks: []string{"platform_only"}},
	} {
		t.Run(problem, func(t *testing.T) {
			scope.Name = name
			err := scope.Validate()
			if err == nil || !strings.Contains(err.Error(), problem) || !strings.Contains(err.Error(), string(name)) {
				t.Fatalf("validate: %v", err)
			}
			other := Scope{Name: "kagi:users:read", Callers: []Caller{CallerPerson}, Tenant: ReachOwn}
			_, err = NewInstallationPolicyFromOpenAPI(buildContract(other, scope), InstallationSaaS, "bearerAuth")
			if err == nil || !strings.Contains(err.Error(), problem) {
				t.Fatalf("policy: %v", err)
			}
		})
	}
}

// TestAServiceInACustomerReadsNoData follows ADR 42 section 3 on every kind of operation a scope of tenant own with a
// service may have.
func TestAServiceInACustomerReadsNoData(t *testing.T) {
	const contract = `
x-kumi-scopes:
  scopes:
    - {name: "app:things:decide", callers: [app, "service:kura"], tenant: own}
    - {name: "app:things:read", callers: [person, app], tenant: own}
    - {name: "app:tenants:apply", callers: ["service:kanri"], tenant: customers}
paths:
  /things:
    get: {security: [{bearerAuth: [app:things:read]}], READ}
    post: {security: [{bearerAuth: [app:things:decide]}], DECIDE}
  /things/{thing_id}/outcome:
    get: {security: [{bearerAuth: [app:things:decide]}], OUTCOME}
  /tenants/{tenant_id}:
    put: {security: [{bearerAuth: [app:tenants:apply]}], APPLY}
  /brand:
    get: {security: [{bearerAuth: []}], x-kumi-open: {class: token, reason: The same for everybody}, BRAND}
`
	const reason = "x-kumi-service: Answers only what the caller created"
	for name, tc := range map[string]struct {
		changes map[string]string
		problem string
	}{
		"every operation says why":            {nil, ""},
		"a GET without a reason":              {map[string]string{"OUTCOME": "operationId: x"}, "GET /things/{thing_id}/outcome: the scope app:things:decide takes service:kura"},
		"a POST without a reason":             {map[string]string{"DECIDE": "operationId: x"}, "POST /things: the scope app:things:decide takes service:kura"},
		"an empty reason":                     {map[string]string{"DECIDE": `x-kumi-service: ""`}, "say in x-kumi-service why"},
		"a reason of spaces":                  {map[string]string{"DECIDE": `x-kumi-service: " \t\n "`}, "say in x-kumi-service why"},
		"a reason of nothing":                 {map[string]string{"DECIDE": "x-kumi-service: null"}, "say in x-kumi-service why"},
		"a sensitive GET with a reason":       {map[string]string{"OUTCOME": reason + ", x-kumi-audit: sensitive"}, "GET /things/{thing_id}/outcome: reads sensitive data"},
		"a sensitive POST with a reason":      {map[string]string{"DECIDE": reason + ", x-kumi-audit: sensitive"}, "POST /things: reads sensitive data"},
		"a reason where no service calls":     {map[string]string{"READ": reason}, "GET /things: has x-kumi-service"},
		"a reason on the customers":           {map[string]string{"APPLY": reason}, "PUT /tenants/{tenant_id}: has x-kumi-service"},
		"a reason on a route without a scope": {map[string]string{"BRAND": reason}, "GET /brand: has x-kumi-service"},
		"a sensitive GET no service may call": {map[string]string{"READ": "x-kumi-audit: sensitive"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			spec := contract
			for operation, value := range map[string]string{"READ": "operationId: read", "DECIDE": reason, "OUTCOME": reason, "APPLY": "operationId: apply", "BRAND": "operationId: brand"} {
				if changed, ok := tc.changes[operation]; ok {
					value = changed
				}
				spec = strings.Replace(spec, operation+"}", value+"}", 1)
			}
			_, err := NewInstallationPolicyFromOpenAPI([]byte(spec), InstallationSaaS, "bearerAuth")
			if tc.problem == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.problem) {
				t.Fatalf("policy: %v, want %q", err, tc.problem)
			}
		})
	}
}

func TestTheScopesOfTheADRAreValid(t *testing.T) {
	scopes := []Scope{
		{Name: "kura:transactions:write", Callers: []Caller{CallerPerson, CallerApp}, Tenant: ReachOwn, Marks: []string{markMoney}},
		{Name: "mamori:decisions:write", Callers: []Caller{CallerApp, "service:kura"}, Tenant: ReachOwn, Marks: []string{markMoney}},
		{Name: "kagi:tenants:apply", Callers: []Caller{"service:kanri"}, Tenant: ReachCustomers},
		{Name: "kanri:tenants:lifecycle", Callers: []Caller{CallerOperator}, Tenant: ReachCustomers, Marks: []string{MarkFreshMFA, markSeparated}},
		{Name: "kagi:apps:write", Callers: []Caller{CallerPerson, CallerApp}, Tenant: ReachOwn, Grants: GrantCredential, Marks: []string{MarkStepUp}},
		{Name: "kagi:tenants:invite", Callers: []Caller{CallerOperator}, Tenant: ReachCustomers, Grants: GrantInvitation, Marks: []string{MarkFreshMFA}},
		{Name: "kagi:keys:write", Callers: []Caller{CallerOperator}, Tenant: ReachInstallation, Marks: []string{MarkStepUp}},
	}
	policy, err := NewInstallationPolicyFromOpenAPI(buildContract(scopes...), InstallationSaaS, "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	route, ok := policy.ReadRoute("PUT /scopes/0")
	want := RouteInfo{Pattern: "PUT /scopes/0", OperationID: "useScope0", Permission: "kura:transactions:write", Money: true,
		Callers: []Caller{CallerPerson, CallerApp}, Tenant: ReachOwn}
	if !ok || !reflect.DeepEqual(route, want) {
		t.Fatalf("route = %+v", route)
	}
	if !scopes[0].Takes(CallerOperator) || scopes[2].Takes(CallerPerson) || scopes[1].Takes("service:kagi") {
		t.Fatal("Takes disagrees with the callers")
	}
}

const accessContract = `
paths:
  /things/{thing_id}:
    get:
      operationId: getThing
      security: [{bearerAuth: [app:things:read]}]
  /tenants/{tenant_id}:
    put:
      operationId: applyTenant
      security: [{bearerAuth: [app:tenants:apply]}]
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Tenant'}}}}
      responses:
        "200": {content: {application/json: {schema: {$ref: '#/components/schemas/Tenant'}}}}
  /brand:
    get:
      security: [{bearerAuth: []}]
      x-kumi-open: {class: token, reason: The brand is the same for everybody of the tenant}
  /ping:
    get:
      security: []
      x-kumi-open: {class: public, reason: Health}
  /sign-in:
    post:
      security: [{consoleAssertion: []}]
      x-kumi-open: {class: console, reason: The person has no token yet}
components:
  schemas:
    Tenant:
      type: object
      properties:
        status: {type: string}
        has_password: {type: boolean}
        parent: {$ref: '#/components/schemas/Tenant'}
        contact: {allOf: [{$ref: '#/components/schemas/Contact'}]}
    Contact:
      type: object
      properties: {email: {type: string}}
x-kumi-scopes:
  module: app
  scopes:
    - {name: "app:things:read", description: Read, label: {en: Things, pt: Coisas}, callers: [person, app], tenant: own}
    - {name: "app:tenants:apply", description: Apply, label: {en: Tenants, pt: Tenants}, callers: ["service:kanri"], tenant: customers}
`

func TestTheRulesOfARouteStopTheStartup(t *testing.T) {
	replace := func(old, next string) string { return strings.Replace(accessContract, old, next, 1) }
	for problem, spec := range map[string]string{
		"GET /things/{thing_id}: must name exactly one bearerAuth scope in its security requirement, or declare x-kumi-open": replace("[{bearerAuth: [app:things:read]}]", "[]"),
		"the scope app:others:read is not in x-kumi-scopes":                                                                  replace("bearerAuth: [app:things:read]", "bearerAuth: [app:others:read]"),
		"scope app:others:read has no route":                                                                                 accessContract + `    - {name: "app:others:read", callers: [person], tenant: own}`,
		"scope app:things:read is declared twice":                                                                            accessContract + `    - {name: "app:things:read", callers: [person], tenant: own}`,
		`has the unknown field "caller"`:                                                                                     replace("callers: [person, app], ", "callers: [person, app], caller: [app], "),
		"scope app:things:read: declare callers":                                                                             replace("callers: [person, app], tenant: own", "marks: []"),
		"takes the tenant in the path (tenant_id)":                                                                           replace("/things/{thing_id}", "/things/{tenant_id}"),
		"takes the tenant in the query (tenantId)":                                                                           replace("operationId: getThing", "parameters: [{in: query, name: tenantId}]"),
		"takes the tenant in the header (X-Tenant-Id)":                                                                       replace("operationId: getThing", "parameters: [{in: header, name: X-Tenant-Id}]"),
		"takes the tenant in the body (owner.tenant_id)": replace("operationId: getThing",
			"requestBody: {content: {application/json: {schema: {properties: {owner: {oneOf: [{properties: {tenant_id: {type: string}}}]}}}}}}"),
		"GET /brand: takes the tenant in the query (tenant_id)":      replace("security: [{bearerAuth: []}]", "security: [{bearerAuth: []}]\n      parameters: [{in: query, name: tenant_id}]"),
		"PUT /tenants/{tenant_id}: answers contact.sign_in_link":     replace("{email: {type: string}}", "{sign_in_link: {type: string}}"),
		"PUT /tenants/{tenant_id}: answers contact.clientSecret":     replace("{email: {type: string}}", "{clientSecret: {type: [string, 'null']}}"),
		"PUT /tenants/{tenant_id}: answers contact.recovery_tokens":  replace("{email: {type: string}}", "{recovery_tokens: {type: array}}"),
		"the reference #/components/schemas/Contact does not exist":  replace("    Contact:", "    Person:"),
		`x-kumi-open has the class "open"`:                           replace("class: token", "class: open"),
		"x-kumi-open needs a reason":                                 replace("reason: Health", "reason: ' '"),
		"x-kumi-open public needs an empty security":                 replace("security: []", "security: [{bearerAuth: []}]"),
		"x-kumi-open token needs security with bearerAuth":           replace("security: [{bearerAuth: []}]", "security: []"),
		"x-kumi-open console needs security with the scheme":         replace("security: [{consoleAssertion: []}]", "security: [{bearerAuth: []}]"),
		"has a scope and x-kumi-open":                                replace("security: [{bearerAuth: []}]", "security: [{bearerAuth: [app:things:read]}]"),
		"the scopes app:tenants:apply act on customers: set KUMI_IN": accessContract,
	} {
		t.Run(problem, func(t *testing.T) {
			if _, err := NewRoutePolicyFromOpenAPI([]byte(spec), "bearerAuth"); err == nil || !strings.Contains(err.Error(), problem) {
				t.Fatalf("got: %v", err)
			}
		})
	}
}

func TestAContractThatDoesNotSayWhoCallsDoesNotStart(t *testing.T) {
	const paths = `
paths:
  /things: {get: {security: [{bearerAuth: [app:things:read]}]}}
  /others: {get: {security: [{bearerAuth: [app:others:read]}]}}
`
	for problem, block := range map[string]string{
		"the scope app:others:read is not in x-kumi-scopes": "",
		"scope app:others:read: declare callers":            "x-kumi-scopes: {scopes: [{name: 'app:things:read'}, {name: 'app:others:read'}]}",
		"scope app:things:read: declare callers":            "x-kumi-scopes: {scopes: [{name: 'app:things:read'}, {name: 'app:others:read', callers: [person], tenant: own}]}",
		"declare tenant":                                    "x-kumi-scopes: {scopes: [{name: 'app:things:read', callers: [person]}, {name: 'app:others:read', callers: [person], tenant: own}]}",
	} {
		if _, err := NewRoutePolicyFromOpenAPI([]byte(paths+block), "bearerAuth"); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("%s: %v", problem, err)
		}
	}
}

func TestARouteOnCustomersDoesNotExistInBYOC(t *testing.T) {
	const pattern = "PUT /tenants/{tenant_id}"
	saas, err := NewInstallationPolicyFromOpenAPI([]byte(accessContract), InstallationSaaS, "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	byoc, err := NewInstallationPolicyFromOpenAPI([]byte(accessContract), InstallationBYOC, "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	if saas.IsAbsent(pattern) || len(saas.ListAbsent()) != 0 || !slices.Contains(saas.ListPatterns(), pattern) {
		t.Errorf("saas = %v", saas.ListPatterns())
	}
	if !byoc.IsAbsent(pattern) || !slices.Equal(byoc.ListAbsent(), []string{pattern}) || slices.Contains(byoc.ListPatterns(), pattern) {
		t.Errorf("byoc = %v", byoc.ListPatterns())
	}

	signer := newES256Signer(t, testKeyID(1))
	spec := defaultSpec()
	spec.caller, spec.scope = "service:kanri", "app:tenants:apply"
	verifier := newTestVerifier(t, NewStaticKeySet(signer.toJWK()))
	for installation, status := range map[Installation]int{InstallationSaaS: http.StatusNoContent, InstallationBYOC: http.StatusNotFound} {
		server := newContractServer(t, verifier, []byte(accessContract), installation, nil)
		if rec := send(server, dpopRequest{method: http.MethodPut, path: "/tenants/1", authorization: "Bearer " + signer.sign(t, spec)}); rec.Code != status {
			t.Errorf("%s: a service that left the route registered answered %d", installation, rec.Code)
		}
	}
	if _, err := NewInstallationPolicyFromOpenAPI([]byte(accessContract), "cloud", "bearerAuth"); err == nil {
		t.Error("an unknown installation started")
	}
}

func TestInstallationReadsItsVariable(t *testing.T) {
	var installation Installation
	for text, valid := range map[string]bool{"saas": true, "byoc": true, "": true, "SaaS": false, "cloud": false} {
		if err := installation.UnmarshalText([]byte(text)); (err == nil) != valid {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestCheckServicesRefusesAServiceTheInstallationDoesNotTake(t *testing.T) {
	scopes := []Scope{{Name: "kagi:tenants:apply", Callers: []Caller{"service:kanri"}, Tenant: ReachCustomers}}
	for _, tc := range []struct {
		installation Installation
		configured   []string
		problem      string
	}{
		{InstallationSaaS, []string{"kanri"}, ""},
		{InstallationBYOC, nil, ""},
		{InstallationBYOC, []string{"kanri"}, "service:kanri is configured, but no scope served with KUMI_INSTALLATION=byoc takes it"},
		{InstallationSaaS, []string{"nagare"}, "service:nagare is configured"},
		{InstallationSaaS, []string{"Kanri"}, `service name "Kanri"`},
	} {
		err := CheckServices(tc.installation, tc.configured, scopes)
		if (tc.problem == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.problem) {
			t.Errorf("%s %v: %v", tc.installation, tc.configured, err)
		}
	}
}

func TestOpenRoutesFollowTheirClass(t *testing.T) {
	policy, err := NewInstallationPolicyFromOpenAPI([]byte(accessContract), InstallationSaaS, "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	if err = policy.AddOpenRoutes(map[string]OpenRoute{"/": {Class: OpenToken, Reason: "The 404 of an unknown route"}}); err != nil {
		t.Fatal(err)
	}
	for problem, routes := range map[string]map[string]OpenRoute{
		"is already in the contract": {"GET /ping": {Class: OpenPublic, Reason: "Health"}},
		"needs a reason":             {"GET /jwks": {Class: OpenPublic}},
	} {
		if err := policy.AddOpenRoutes(routes); err == nil || !strings.Contains(err.Error(), problem) {
			t.Errorf("%s: %v", problem, err)
		}
	}
	ctx := WithClaims(t.Context(), Claims{Caller: CallerApp})
	for pattern, allowed := range map[string]bool{"GET /brand": true, "/": true, "GET /ping": false, "POST /sign-in": false} {
		if err := policy.Authorize(ctx, pattern); (err == nil) != allowed {
			t.Errorf("%s: %v", pattern, err)
		}
	}
	if err := policy.Authorize(WithClaims(t.Context(), Claims{}), "GET /brand"); ReadDenialReason(err) != DeniedCaller {
		t.Errorf("a token without a caller: %v", err)
	}
}
