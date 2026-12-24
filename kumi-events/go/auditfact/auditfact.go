// Package auditfact is the contract of the audit class message (ADR 23): a fact that is not a domain fact,
// such as a failed attempt or an admin change, written by the product in its outbox in the same transaction
// as the change and read only by Kiroku.
package auditfact

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
)

const (
	Aggregate = "audit"
	FactName  = "recorded"
	Major     = 1

	ResultSuccess = "success"
	ResultFailure = "failure"

	// RoleKumiOperator is the role of a Kumi operator acting on a customer tenant.
	RoleKumiOperator = "kumi_operator"

	// MaxActorLabelLength is the most characters of an actor label Kiroku keeps; BuildMessage cuts a longer one.
	MaxActorLabelLength = 320

	topicPartitions = 3
	topicRetention  = 7 * 24 * time.Hour
)

var (
	ErrInvalidFact = errors.New("auditfact: invalid fact")

	productPattern = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
)

// Fact is the payload of <product>.audit.recorded.v1. Details never carries secrets nor personal data;
// ActorLabel is the only personal field and can be erased: the display name of the actor (the name claim of a
// person, the name of an app), never an email (ADR 27).
type Fact struct {
	ID         ids.UUID       `json:"id"`
	Action     string         `json:"action"`
	TargetType string         `json:"target_type"`
	TargetID   string         `json:"target_id"`
	Result     string         `json:"result"`
	ErrorCode  string         `json:"error_code,omitempty"`
	ActorLabel string         `json:"actor_label,omitempty"`
	ClientIP   string         `json:"client_ip,omitempty"`
	Channel    string         `json:"channel,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	Version    int64          `json:"version,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
	Operator   *Operator      `json:"operator,omitempty"`
	OccurredAt time.Time      `json:"occurred_at"`
}

// Operator is a Kumi operator acting on a customer tenant, never with email or phone. A fact in the trail of a customer
// carries no ActorLabel beside it, and Kiroku ignores one: the customer knows the operator by the ID (ADR 27).
type Operator struct {
	ID string `json:"id"`
	// Name comes only from older producers; Kiroku ignores it (ADR 27).
	Name       string `json:"name,omitempty"`
	Role       string `json:"role"`
	Reason     string `json:"reason"`
	MFA        bool   `json:"mfa"`
	ApprovedBy string `json:"approved_by,omitempty"`
}

func BuildTopic(product string) string {
	return product + "." + Aggregate + ".v1"
}

func BuildType(product string) string {
	return cloudevent.TypeName{Product: product, Aggregate: Aggregate, Fact: FactName, Major: Major}.String()
}

// BuildTopicConfig returns the topic a product declares to publish its audit facts.
func BuildTopicConfig(product string) catalog.Topic {
	return catalog.Topic{
		Name:          BuildTopic(product),
		Partitions:    topicPartitions,
		CleanupPolicy: catalog.CleanupDelete,
		Retention:     topicRetention,
	}
}

// BuildMessage returns the outbox message of the fact; write it in the same transaction as the change. A fact with an
// Operator carries cloudevent.HeaderOperator, by which Kiroku keeps it even for a tenant that turned the trail off
// (ADR 41 section 6).
func BuildMessage(product string, tenantID ids.UUID, f Fact, headers map[string]string) (outbox.Message, error) {
	if err := validateFact(product, tenantID, f); err != nil {
		return outbox.Message{}, err
	}
	f.ActorLabel = cutActorLabel(f.ActorLabel)
	payload, err := json.Marshal(f)
	if err != nil {
		return outbox.Message{}, fmt.Errorf("auditfact: encode: %w", err)
	}
	return outbox.Message{
		ID:               f.ID,
		TenantID:         tenantID,
		AggregateType:    Aggregate,
		AggregateID:      f.ID.String(),
		AggregateVersion: 1,
		EventType:        BuildType(product),
		Topic:            BuildTopic(product),
		Headers:          buildHeaders(headers, f.Operator),
		Payload:          payload,
		CreatedAt:        f.OccurredAt,
	}, nil
}

func buildHeaders(headers map[string]string, operator *Operator) map[string]string {
	built := make(map[string]string, len(headers)+1)
	maps.Copy(built, headers)
	delete(built, cloudevent.HeaderOperator)
	if operator != nil {
		built[cloudevent.HeaderOperator] = cloudevent.OperatorValue
	}
	return built
}

func ParseFact(data []byte) (Fact, error) {
	var f Fact
	if err := json.Unmarshal(data, &f); err != nil {
		return Fact{}, fmt.Errorf("%w: %w", ErrInvalidFact, err)
	}
	return f, nil
}

func cutActorLabel(label string) string {
	label = strings.TrimSpace(label)
	if utf8.RuneCountInString(label) <= MaxActorLabelLength {
		return label
	}
	return string([]rune(label)[:MaxActorLabelLength])
}

func validateFact(product string, tenantID ids.UUID, f Fact) error {
	switch {
	case !productPattern.MatchString(product):
		return fmt.Errorf("%w: product %q", ErrInvalidFact, product)
	case tenantID.IsNil():
		return fmt.Errorf("%w: tenant is required", ErrInvalidFact)
	case f.ID.IsNil():
		return fmt.Errorf("%w: id is required", ErrInvalidFact)
	case f.Action == "":
		return fmt.Errorf("%w: action is required", ErrInvalidFact)
	case f.TargetType == "" || f.TargetID == "":
		return fmt.Errorf("%w: target type and id are required", ErrInvalidFact)
	case f.Result != ResultSuccess && f.Result != ResultFailure:
		return fmt.Errorf("%w: result %q is not %s or %s", ErrInvalidFact, f.Result, ResultSuccess, ResultFailure)
	case f.OccurredAt.IsZero():
		return fmt.Errorf("%w: occurred_at is required", ErrInvalidFact)
	}
	return nil
}
