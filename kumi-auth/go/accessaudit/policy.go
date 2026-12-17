// Package accessaudit decides, in the product and from memory, whether an authenticated request goes to the
// customer audit trail (ADR 23), and writes the access record that the log pipeline takes to Kiroku.
package accessaudit

import (
	"fmt"
	"net/http"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

// ReadPolicy is which successful reads of a tenant go to the audit trail.
type ReadPolicy string

const (
	ReadsSensitive ReadPolicy = "sensitive"
	ReadsAll       ReadPolicy = "all"
	ReadsNone      ReadPolicy = "none"
)

func ParseReadPolicy(s string) (ReadPolicy, error) {
	switch p := ReadPolicy(s); p {
	case ReadsSensitive, ReadsAll, ReadsNone:
		return p, nil
	default:
		return "", fmt.Errorf("accessaudit: read policy %q is not sensitive, all or none", s)
	}
}

func (p *ReadPolicy) UnmarshalText(b []byte) error {
	parsed, err := ParseReadPolicy(string(b))
	if err != nil {
		return err
	}
	*p = parsed
	return nil
}

// PolicySource answers the read policy of a tenant; it is called on every request and must answer from memory.
type PolicySource interface {
	ReadPolicy(tenantID ids.UUID) ReadPolicy
}

// StaticSource answers the same policy for every tenant.
type StaticSource struct {
	Policy ReadPolicy
}

func (s StaticSource) ReadPolicy(ids.UUID) ReadPolicy { return s.Policy }

// ShouldRecord is the rule of ADR 23: denials always; successful writes never, since their domain event already
// reaches the trail; successful reads by the tenant policy; any other failure never.
func ShouldRecord(a auth.Access, p ReadPolicy) bool {
	switch {
	case isDenial(a.Status):
		return true
	case a.Status >= http.StatusBadRequest, a.Write:
		return false
	case p == ReadsAll:
		return true
	default:
		return p == ReadsSensitive && a.Route.Sensitive
	}
}

func isDenial(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests
}
