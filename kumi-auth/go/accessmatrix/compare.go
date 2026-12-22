package accessmatrix

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const markMoney = "money"

// Change is what differs between two versions of a matrix, one sentence per route and caller. A change that is not
// clearly narrower counts as wider, and one that does both is in both lists.
type Change struct {
	Widened  []string
	Narrowed []string
}

// Compare tells which accesses the new matrix opens and which it closes, from the files Encode wrote.
func Compare(before, after []byte) (Change, error) {
	old, err := decodeMatrix(before)
	if err != nil {
		return Change{}, err
	}
	next, err := decodeMatrix(after)
	if err != nil {
		return Change{}, err
	}
	var change Change
	for _, row := range next.rows {
		previous, ok := old.findCover(row)
		if !ok {
			change.widen(row, "may call it now")
			continue
		}
		change.compareRows(previous, row)
	}
	for _, row := range old.rows {
		if _, ok := next.findCover(row); !ok {
			change.narrow(row, "may not call it any more")
		}
	}
	return change, nil
}

type matrix struct {
	rows  []Row
	byKey map[[2]string]Row
}

func decodeMatrix(data []byte) (matrix, error) {
	rows, err := Decode(data)
	if err != nil {
		return matrix{}, err
	}
	m := matrix{rows: rows, byKey: make(map[[2]string]Row, len(rows))}
	for _, row := range rows {
		m.byKey[[2]string{row.Route, row.Caller}] = row
	}
	return m, nil
}

// findCover answers the row that lets the caller of row into its route: its own, the one of a person for an operator, or
// the one of an open route.
func (m matrix) findCover(row Row) (Row, bool) {
	callers := []string{row.Caller}
	switch row.Caller {
	case string(auth.CallerOperator):
		callers = append(callers, string(auth.CallerPerson), string(auth.OpenToken))
	case string(auth.OpenToken), string(auth.OpenConsole), string(auth.OpenPublic):
	default:
		callers = append(callers, string(auth.OpenToken))
	}
	for _, caller := range append(callers, string(auth.OpenPublic)) {
		if found, ok := m.byKey[[2]string{row.Route, caller}]; ok {
			return found, true
		}
	}
	return Row{}, false
}

func (c *Change) widen(row Row, what string) {
	c.Widened = append(c.Widened, fmt.Sprintf("%s: %s %s", row.Route, row.Caller, what))
}

func (c *Change) narrow(row Row, what string) {
	c.Narrowed = append(c.Narrowed, fmt.Sprintf("%s: %s %s", row.Route, row.Caller, what))
}

func (c *Change) compareRows(before, after Row) {
	old, next := listDemands(before), listDemands(after)
	for _, demand := range old {
		if !slices.Contains(next, demand) {
			c.widen(after, "no longer needs "+demand)
		}
	}
	for _, demand := range next {
		if !slices.Contains(old, demand) {
			c.narrow(after, "now needs "+demand)
		}
	}
	if before.Tenant != after.Tenant {
		report := c.widen
		if after.Tenant == auth.ReachOwn || before.Tenant == "" {
			report = c.narrow
		}
		report(after, fmt.Sprintf("goes from tenant %q to %q", before.Tenant, after.Tenant))
	}
	if before.Grants != after.Grants {
		report := c.widen
		if after.Grants == "" || before.Grants == auth.GrantCredential {
			report = c.narrow
		}
		report(after, fmt.Sprintf("goes from grants %q to %q", before.Grants, after.Grants))
	}
}

// listDemands is what a caller must bring, so a weaker mark is a demand less.
func listDemands(row Row) []string {
	switch row.Caller {
	case string(auth.OpenPublic):
		return nil
	case string(auth.OpenConsole):
		return []string{"the assertion of the console"}
	case string(auth.OpenToken):
		return []string{"a token"}
	}
	demands := []string{"a token", "the scope " + row.Scope}
	marks := strings.Split(row.SecondFactor, markSeparator)
	if slices.Contains(marks, markMoney) {
		demands = append(demands, "a DPoP-bound token")
	}
	if row.SecondFactor != "" {
		demands = append(demands, "a second factor")
	}
	if slices.Contains(marks, auth.MarkFreshMFA) {
		demands = append(demands, "a recent second factor")
	}
	return demands
}
