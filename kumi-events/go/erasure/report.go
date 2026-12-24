// Package erasure is the part of a service in the erasure of a closed tenant (ADR 44): the report it sends to Kanri, the
// loop that simulates, drains, erases and counts again, and the check that no table was forgotten.
package erasure

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

const (
	Aggregate = "erasure"
	FactName  = "reported"
	Major     = 1

	topicPartitions = 1
	topicRetention  = 7 * 24 * time.Hour
)

var (
	ErrInvalidReport = errors.New("erasure: invalid report")

	namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// Result says whether Kanri can go on to the next step.
type Result string

const (
	Done    Result = "done"
	Blocked Result = "blocked"
)

// ClassReport counts the rows or objects of one class of data. Found is what the tenant had when the step began, so
// Deleted is the same however many times the service stopped halfway.
type ClassReport struct {
	Name      string `json:"name"`
	Found     int64  `json:"found"`
	Deleted   int64  `json:"deleted"`
	Remaining int64  `json:"remaining"`
	// Retained is the reason the class stays. Empty is a class that goes.
	Retained string `json:"retained,omitempty"`
}

// Blocker is what a class waits for.
type Blocker struct {
	Class  string `json:"class"`
	Reason string `json:"reason"`
}

// Report is the payload of <product>.erasure.reported.v1. It has only counts and names chosen in the code: never
// content, a URL or the name of a person.
type Report struct {
	ErasureID  ids.UUID            `json:"erasure_id"`
	TenantID   ids.UUID            `json:"tenant_id"`
	Mode       tenancy.ErasureMode `json:"mode"`
	Result     Result              `json:"result"`
	Classes    []ClassReport       `json:"classes"`
	Blockers   []Blocker           `json:"blockers"`
	OccurredAt time.Time           `json:"occurred_at"`
}

func BuildTopic(product string) string {
	return product + "." + Aggregate + ".v1"
}

func BuildType(product string) string {
	return cloudevent.TypeName{Product: product, Aggregate: Aggregate, Fact: FactName, Major: Major}.String()
}

// BuildTopicConfig returns the topic a product declares to publish its reports.
func BuildTopicConfig(product string) catalog.Topic {
	return catalog.Topic{Name: BuildTopic(product), Partitions: topicPartitions, CleanupPolicy: catalog.CleanupDelete, Retention: topicRetention}
}

// ParseReport reads and checks the report a product sent.
func ParseReport(data []byte) (Report, error) {
	var r Report
	if err := json.Unmarshal(data, &r); err != nil {
		return Report{}, fmt.Errorf("%w: %w", ErrInvalidReport, err)
	}
	if err := r.Validate(); err != nil {
		return Report{}, err
	}
	return r, nil
}

func (r Report) Validate() error {
	switch {
	case r.ErasureID.IsNil() || r.TenantID.IsNil():
		return fmt.Errorf("%w: erasure and tenant are required", ErrInvalidReport)
	case !r.Mode.IsKnown():
		return fmt.Errorf("%w: unknown mode %q", ErrInvalidReport, r.Mode)
	case r.Result != Done && r.Result != Blocked:
		return fmt.Errorf("%w: unknown result %q", ErrInvalidReport, r.Result)
	case (r.Result == Blocked) != (len(r.Blockers) > 0):
		return fmt.Errorf("%w: %s with %d blockers", ErrInvalidReport, r.Result, len(r.Blockers))
	case r.OccurredAt.IsZero():
		return fmt.Errorf("%w: occurred_at is required", ErrInvalidReport)
	}
	for _, c := range r.Classes {
		if c.Name == "" || c.Found < 0 || c.Deleted < 0 || c.Remaining < 0 {
			return fmt.Errorf("%w: class %+v", ErrInvalidReport, c)
		}
	}
	return nil
}
