// Package accessmatrix writes who may call each route as a file that is versioned next to the contract, and tells an
// access that widened from one that narrowed between two versions of it (ADR 42 section 6).
package accessmatrix

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

var header = []string{"route", "caller", "scope", "tenant", "grants", "second_factor"}

const markSeparator = "+"

// Row is one route and one caller it takes. On a route without a scope the caller is the class of its x-kumi-open.
type Row struct {
	Route        string
	Caller       string
	Scope        string
	Tenant       auth.Reach
	Grants       auth.Grant
	SecondFactor string
}

// Encode writes the matrix in CSV, one line per route and caller, sorted. The policy must be the one of the SaaS, where
// every route of the contract exists.
func Encode(policy *auth.RoutePolicy) ([]byte, error) {
	if !policy.DeclaresCallers() {
		return nil, errors.New("accessmatrix: the contract does not declare callers and tenant in x-kumi-scopes")
	}
	if absent := policy.ListAbsent(); len(absent) > 0 {
		return nil, fmt.Errorf("accessmatrix: build the policy with KUMI_INSTALLATION=%s, this one leaves out %s", auth.InstallationSaaS, strings.Join(absent, ", "))
	}
	records := [][]string{header}
	for _, row := range listRows(policy) {
		records = append(records, []string{row.Route, row.Caller, row.Scope, string(row.Tenant), string(row.Grants), row.SecondFactor})
	}
	var out bytes.Buffer
	if err := csv.NewWriter(&out).WriteAll(records); err != nil {
		return nil, fmt.Errorf("accessmatrix: %w", err)
	}
	return out.Bytes(), nil
}

func listRows(policy *auth.RoutePolicy) []Row {
	var rows []Row
	for _, pattern := range policy.ListPatterns() {
		route, _ := policy.ReadRoute(pattern)
		if route.Permission == "" {
			rows = append(rows, Row{Route: pattern, Caller: string(route.Open.Class)})
			continue
		}
		for _, caller := range slices.Sorted(slices.Values(route.Callers)) {
			rows = append(rows, Row{Route: pattern, Caller: string(caller), Scope: string(route.Permission), Tenant: route.Tenant,
				Grants: route.Grants, SecondFactor: readSecondFactor(route)})
		}
	}
	return rows
}

func readSecondFactor(route auth.RouteInfo) string {
	var marks []string
	if route.Money {
		marks = append(marks, markMoney)
	}
	if route.StepUp {
		marks = append(marks, auth.MarkStepUp)
	}
	if route.FreshMFA {
		marks = append(marks, auth.MarkFreshMFA)
	}
	return strings.Join(marks, markSeparator)
}

// Decode reads what Encode wrote.
func Decode(data []byte) ([]Row, error) {
	records, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("accessmatrix: %w", err)
	}
	if len(records) == 0 || !slices.Equal(records[0], header) {
		return nil, fmt.Errorf("accessmatrix: the first line must be %s", strings.Join(header, ","))
	}
	rows := make([]Row, 0, len(records)-1)
	for _, r := range records[1:] {
		rows = append(rows, Row{Route: r[0], Caller: r[1], Scope: r[2], Tenant: auth.Reach(r[3]), Grants: auth.Grant(r[4]), SecondFactor: r[5]})
	}
	return rows, nil
}
