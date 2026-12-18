package accessaudit_test

import (
	"testing"

	"github.com/kumi-blocks/libs/kumi-auth/go/accessaudit"
	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

type decisionCase struct {
	access auth.Access
	policy accessaudit.ReadPolicy
	want   bool
}

func buildDecisionCases() []decisionCase {
	statuses := map[string][]int{
		"ok":      {200, 204, 304},
		"denied":  {401, 403, 429},
		"failure": {400, 404, 409, 422, 500, 503},
	}
	var cases []decisionCase
	for class, codes := range statuses {
		for _, status := range codes {
			for _, write := range []bool{false, true} {
				for _, sensitive := range []bool{false, true} {
					for _, p := range []accessaudit.ReadPolicy{accessaudit.ReadsSensitive, accessaudit.ReadsAll, accessaudit.ReadsNone} {
						a := auth.Access{Status: status, Write: write, Route: auth.RouteInfo{Sensitive: sensitive}}
						cases = append(cases, decisionCase{a, p, decide(class, write, sensitive, p)})
					}
				}
			}
		}
	}
	return cases
}

func decide(class string, write, sensitive bool, p accessaudit.ReadPolicy) bool {
	switch {
	case class == "denied":
		return true
	case class == "failure", write:
		return false
	}
	return p == accessaudit.ReadsAll || p == accessaudit.ReadsSensitive && sensitive
}

func TestShouldRecord(t *testing.T) {
	cases := buildDecisionCases()
	if len(cases) != 12*2*2*3 {
		t.Fatalf("cases = %d", len(cases))
	}
	for _, tc := range cases {
		if got := accessaudit.ShouldRecord(tc.access, tc.policy); got != tc.want {
			t.Errorf("status %d write %v sensitive %v policy %s: got %v", tc.access.Status, tc.access.Write, tc.access.Route.Sensitive, tc.policy, got)
		}
	}
}

func TestParseReadPolicy(t *testing.T) {
	for _, s := range []string{"sensitive", "all", "none"} {
		if p, err := accessaudit.ParseReadPolicy(s); err != nil || string(p) != s {
			t.Errorf("%s: %v, %v", s, p, err)
		}
	}
	if _, err := accessaudit.ParseReadPolicy("some"); err == nil {
		t.Fatal("unknown policy accepted")
	}
	var p accessaudit.ReadPolicy
	if err := p.UnmarshalText([]byte("all")); err != nil || p != accessaudit.ReadsAll {
		t.Fatalf("unmarshal = %v, %v", p, err)
	}
	if err := p.UnmarshalText([]byte("")); err == nil {
		t.Fatal("empty policy accepted")
	}
}
