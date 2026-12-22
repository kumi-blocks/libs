package accessmatrix

import (
	"slices"
	"strings"
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const contract = `
paths:
  /transactions: {post: {security: [{bearerAuth: [kura:transactions:write]}]}}
  /apps: {post: {security: [{bearerAuth: [kagi:apps:write]}]}}
  /brand: {get: {security: [{bearerAuth: []}], x-kumi-open: {class: token, reason: Brand}}}
  /tenants/{tenant_id}: {put: {security: [{bearerAuth: [kagi:tenants:apply]}]}}
x-kumi-scopes:
  scopes:
    - {name: "kura:transactions:write", callers: [person, app], tenant: own, marks: [money]}
    - {name: "kagi:apps:write", callers: [person], tenant: own, grants: credential, marks: [step_up]}
    - {name: "kagi:tenants:apply", callers: ["service:kanri"], tenant: customers}
`

const matrixFile = `route,caller,scope,tenant,grants,second_factor
GET /brand,token,,,,
POST /apps,person,kagi:apps:write,own,credential,step_up
POST /transactions,app,kura:transactions:write,own,,money
POST /transactions,person,kura:transactions:write,own,,money
PUT /tenants/{tenant_id},service:kanri,kagi:tenants:apply,customers,,
`

func encode(t *testing.T, spec string) []byte {
	t.Helper()
	policy, err := auth.NewInstallationPolicyFromOpenAPI([]byte(spec), auth.InstallationSaaS, "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	matrix, err := Encode(policy)
	if err != nil {
		t.Fatal(err)
	}
	return matrix
}

func TestEncodeIsOneLinePerRouteAndCaller(t *testing.T) {
	matrix := encode(t, contract)
	if string(matrix) != matrixFile {
		t.Fatalf("matrix:\n%s", matrix)
	}
	rows, err := Decode(matrix)
	if err != nil || len(rows) != 5 || rows[4] != (Row{Route: "PUT /tenants/{tenant_id}", Caller: "service:kanri", Scope: "kagi:tenants:apply", Tenant: auth.ReachCustomers}) {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

func TestEncodeNeedsTheWholeContract(t *testing.T) {
	byoc, err := auth.NewInstallationPolicyFromOpenAPI([]byte(contract), auth.InstallationBYOC, "bearerAuth")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Encode(byoc); err == nil {
		t.Error("the matrix of byoc was written")
	}
	for _, data := range []string{"", "route,caller\n", "route,caller,scope,tenant,grants,second_factor\nGET /x,app\n"} {
		if _, err := Compare([]byte(data), []byte(matrixFile)); err == nil {
			t.Errorf("%q was read", data)
		}
	}
}

func TestCompareTellsWideningFromNarrowing(t *testing.T) {
	change := func(old, next string) string { return strings.Replace(matrixFile, old, next, 1) }
	line := func(text string) string { return matrixFile + text + "\n" }
	for name, tc := range map[string]struct {
		after    string
		widened  []string
		narrowed []string
	}{
		"nothing":        {matrixFile, nil, nil},
		"new caller":     {line("POST /apps,app,kagi:apps:write,own,credential,step_up"), []string{"POST /apps: app may call it now"}, nil},
		"removed caller": {change("POST /transactions,app,kura:transactions:write,own,,money\n", ""), nil, []string{"POST /transactions: app may not call it any more"}},
		"weaker mark":    {change("credential,step_up", "credential,"), []string{"POST /apps: person no longer needs a second factor"}, nil},
		"stronger mark":  {change("credential,step_up", "credential,fresh_mfa"), nil, []string{"POST /apps: person now needs a recent second factor"}},
		"money mark lost": {change("POST /transactions,app,kura:transactions:write,own,,money", "POST /transactions,app,kura:transactions:write,own,,step_up"),
			[]string{"POST /transactions: app no longer needs a DPoP-bound token"}, nil},
		"another scope": {change("kagi:apps:write", "kagi:apps:read"),
			[]string{"POST /apps: person no longer needs the scope kagi:apps:write"}, []string{"POST /apps: person now needs the scope kagi:apps:read"}},
		"scope to any token": {change("POST /apps,person,kagi:apps:write,own,credential,step_up", "POST /apps,token,,,,"),
			[]string{"POST /apps: token may call it now"}, nil},
		"any token to nobody asked": {change("GET /brand,token", "GET /brand,public"), []string{"GET /brand: public may call it now"}, nil},
		"any token to a scope": {change("GET /brand,token,,,,", "GET /brand,person,kagi:branding:read,own,,"),
			nil, []string{"GET /brand: person now needs the scope kagi:branding:read", `GET /brand: person goes from tenant "" to "own"`, "GET /brand: token may not call it any more"}},
		"own to customers": {change("credential,step_up", "credential,step_up\nPOST /close,operator,kagi:close,customers,,"), []string{"POST /close: operator may call it now"}, nil},
		"a grant appears":  {change("customers,,", "customers,invitation,"), []string{`PUT /tenants/{tenant_id}: service:kanri goes from grants "" to "invitation"`}, nil},
		"a grant weakens":  {change("own,credential", "own,invitation"), nil, []string{`POST /apps: person goes from grants "credential" to "invitation"`}},
		"person to operator on customers": {change("POST /apps,person,kagi:apps:write,own", "POST /apps,operator,kagi:apps:write,customers"),
			[]string{`POST /apps: operator goes from tenant "own" to "customers"`}, []string{"POST /apps: person may not call it any more"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Compare([]byte(matrixFile), []byte(tc.after))
			if err != nil || !slices.Equal(got.Widened, tc.widened) || !slices.Equal(got.Narrowed, tc.narrowed) {
				t.Fatalf("widened = %q, narrowed = %q, %v", got.Widened, got.Narrowed, err)
			}
		})
	}
}

func TestCompareContractsAsksToReviewWhatNobodyReviewed(t *testing.T) {
	const schemes = "components: {securitySchemes: {bearerAuth: {type: http, scheme: bearer}, consoleClient: {type: apiKey}}}\n"
	withoutCallers := strings.ReplaceAll(contract, "callers: [person], ", "")
	withApps := strings.ReplaceAll(contract, "callers: [person], tenant: own, grants", "callers: [person, app], tenant: own, grants")
	for name, tc := range map[string]struct {
		before string
		want   []string
	}{
		"the same access":      {schemes + withApps, nil},
		"an app comes in":      {schemes + contract, []string{"POST /apps: app may call it now"}},
		"nothing about before": {schemes + withoutCallers, []string{unknownBefore}},
		"first version":        {"", []string{unknownBefore}},
	} {
		change, err := CompareContracts([]byte(tc.before), []byte(schemes+withApps))
		if err != nil || !slices.Equal(change.Widened, tc.want) || len(change.Narrowed) != 0 {
			t.Errorf("%s: %+v, %v", name, change, err)
		}
	}
}
