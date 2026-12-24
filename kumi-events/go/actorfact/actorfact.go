// Package actorfact is the contract of the directory facts (ADR 27): the display name of each person and app of a
// tenant, published by the identity provider on a compacted topic and read by Kiroku, which shows it in the audit trail.
//
// The key of a record is the actor, so the topic keeps the last fact of each one. Labeled replaces the name. Forgotten
// is final: compaction drops the names before it, the fact itself stays with no name, and no later Labeled brings one
// back, so an actor id is never used again. BuildTombstone is only for the erasure of a whole tenant (ADR 44).
package actorfact

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/auditfact"
	"github.com/kumi-blocks/libs/kumi-events/go/catalog"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/twmb/franz-go/pkg/kgo"
)

const (
	Aggregate = "actor"
	Major     = 1

	FactLabeled   = "labeled"
	FactForgotten = "forgotten"
	// FactRemoved is the type of a tombstone, which has no payload.
	FactRemoved = "removed"

	// MaxLabelLength is the most characters of a label; BuildLabeled cuts a longer one.
	MaxLabelLength = auditfact.MaxActorLabelLength

	// MinCompactionLag and DeleteRetention are those of every compacted topic (ADR 09 section 4.2).
	MinCompactionLag = time.Hour
	DeleteRetention  = 7 * 24 * time.Hour
	// MaxCompactionLag bounds how long a replaced or forgotten name stays in Kafka.
	MaxCompactionLag = 24 * time.Hour

	topicPartitions = 3
	// forgottenVersion makes the relay publish the fact after every name of the actor in the same batch.
	forgottenVersion = math.MaxInt64
)

var (
	ErrInvalidFact = errors.New("actorfact: invalid fact")

	productPattern = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
)

// Labeled is the payload of <product>.actor.labeled.v1: the actor was created, got another name, or is republished.
type Labeled struct {
	// ActorID is what the facts and accesses of the actor carry: the sub of a person, the client_id of an app.
	ActorID string `json:"actor_id"`
	// ActorType is cloudevent.ActorUser or cloudevent.ActorApp.
	ActorType string `json:"actor_type"`
	// Label is the display name, never an email.
	Label string `json:"label"`
	// OccurredAt orders the names of an actor: the newest wins, whatever the order of arrival.
	OccurredAt time.Time `json:"occurred_at"`
}

// Forgotten is the payload of <product>.actor.forgotten.v1: the name of the actor is erased for good.
type Forgotten struct {
	ActorID    string    `json:"actor_id"`
	OccurredAt time.Time `json:"occurred_at"`
}

func BuildTopic(product string) string {
	return product + "." + Aggregate + ".v1"
}

func BuildType(product, fact string) string {
	return cloudevent.TypeName{Product: product, Aggregate: Aggregate, Fact: fact, Major: Major}.String()
}

// BuildTopicConfig returns the topic a product declares to publish its directory facts.
func BuildTopicConfig(product string) catalog.Topic {
	return catalog.Topic{Name: BuildTopic(product), Partitions: topicPartitions, CleanupPolicy: catalog.CleanupCompact}
}

// BuildTopicSettings returns the Kafka settings the topic is created with.
func BuildTopicSettings() map[string]string {
	return map[string]string{
		"cleanup.policy":        catalog.CleanupCompact,
		"min.compaction.lag.ms": strconv.FormatInt(MinCompactionLag.Milliseconds(), 10),
		"max.compaction.lag.ms": strconv.FormatInt(MaxCompactionLag.Milliseconds(), 10),
		"delete.retention.ms":   strconv.FormatInt(DeleteRetention.Milliseconds(), 10),
	}
}

// BuildLabeled returns the outbox message of the fact; write it in the transaction that changes the actor, or that
// holds its row when it is republished.
func BuildLabeled(product string, tenantID ids.UUID, f Labeled, headers map[string]string) (outbox.Message, error) {
	f.Label = cutLabel(f.Label)
	if err := errors.Join(validateSource(product, tenantID), f.validate()); err != nil {
		return outbox.Message{}, err
	}
	return buildMessage(product, tenantID, FactLabeled, f.ActorID, f.OccurredAt.UnixMicro(), f.OccurredAt, f, headers)
}

// BuildForgotten returns the outbox message of the fact; write it in the transaction that erases the actor.
func BuildForgotten(product string, tenantID ids.UUID, f Forgotten, headers map[string]string) (outbox.Message, error) {
	if err := errors.Join(validateSource(product, tenantID), f.validate()); err != nil {
		return outbox.Message{}, err
	}
	return buildMessage(product, tenantID, FactForgotten, f.ActorID, forgottenVersion, f.OccurredAt, f, headers)
}

func buildMessage(product string, tenantID ids.UUID, fact, actorID string, version int64, at time.Time, payload any, headers map[string]string) (outbox.Message, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return outbox.Message{}, fmt.Errorf("actorfact: encode: %w", err)
	}
	return outbox.Message{
		ID:               ids.NewV7(),
		TenantID:         tenantID,
		AggregateType:    Aggregate,
		AggregateID:      actorID,
		AggregateVersion: version,
		EventType:        BuildType(product, fact),
		Topic:            BuildTopic(product),
		Headers:          headers,
		Payload:          encoded,
		CreatedAt:        at,
	}, nil
}

// BuildTombstone returns the record that takes the key of an actor out of the topic when its tenant is erased (ADR 44).
// The outbox keeps no null value, so the producer sends it itself, once per key still in the topic.
func BuildTombstone(product string, tenantID ids.UUID, actorID string, at time.Time) (*kgo.Record, error) {
	if err := errors.Join(validateSource(product, tenantID), validateActor(actorID, at)); err != nil {
		return nil, err
	}
	record, err := cloudevent.BuildRecord(cloudevent.BuildSource(product), outbox.Message{
		ID:               ids.NewV7(),
		TenantID:         tenantID,
		AggregateType:    Aggregate,
		AggregateID:      actorID,
		AggregateVersion: forgottenVersion,
		EventType:        BuildType(product, FactRemoved),
		Topic:            BuildTopic(product),
		CreatedAt:        at,
	})
	if err != nil {
		return nil, err
	}
	record.Value = nil
	return record, nil
}

// ParseLabeled reads the payload of a FactLabeled event.
func ParseLabeled(event cloudevent.Event) (Labeled, error) {
	var f Labeled
	if err := parse(event, &f); err != nil {
		return Labeled{}, err
	}
	if err := errors.Join(f.validate(), validateSubject(event, f.ActorID)); err != nil {
		return Labeled{}, err
	}
	f.Label = cutLabel(f.Label)
	return f, nil
}

// ParseForgotten reads the payload of a FactForgotten event.
func ParseForgotten(event cloudevent.Event) (Forgotten, error) {
	var f Forgotten
	if err := parse(event, &f); err != nil {
		return Forgotten{}, err
	}
	if err := errors.Join(f.validate(), validateSubject(event, f.ActorID)); err != nil {
		return Forgotten{}, err
	}
	return f, nil
}

func parse(event cloudevent.Event, dst any) error {
	if err := json.Unmarshal(event.Data, dst); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidFact, err)
	}
	return nil
}

// validateSubject refuses a fact about an actor that is not the key of its record: compaction would keep the name of
// the one under the key of the other.
func validateSubject(event cloudevent.Event, actorID string) error {
	if event.Subject != actorID {
		return fmt.Errorf("%w: the subject is not the actor", ErrInvalidFact)
	}
	return nil
}

func (f Labeled) validate() error {
	if err := validateActor(f.ActorID, f.OccurredAt); err != nil {
		return err
	}
	switch {
	case f.ActorType != cloudevent.ActorUser && f.ActorType != cloudevent.ActorApp:
		return fmt.Errorf("%w: actor type %q is not %s or %s", ErrInvalidFact, f.ActorType, cloudevent.ActorUser, cloudevent.ActorApp)
	case strings.TrimSpace(f.Label) == "":
		return fmt.Errorf("%w: label is required", ErrInvalidFact)
	}
	return nil
}

func (f Forgotten) validate() error {
	return validateActor(f.ActorID, f.OccurredAt)
}

func validateActor(actorID string, at time.Time) error {
	switch {
	case actorID == "":
		return fmt.Errorf("%w: actor id is required", ErrInvalidFact)
	case at.IsZero():
		return fmt.Errorf("%w: occurred_at is required", ErrInvalidFact)
	}
	return nil
}

func validateSource(product string, tenantID ids.UUID) error {
	switch {
	case !productPattern.MatchString(product):
		return fmt.Errorf("%w: product %q", ErrInvalidFact, product)
	case tenantID.IsNil():
		return fmt.Errorf("%w: tenant is required", ErrInvalidFact)
	}
	return nil
}

func cutLabel(label string) string {
	label = strings.TrimSpace(label)
	if utf8.RuneCountInString(label) <= MaxLabelLength {
		return label
	}
	return string([]rune(label)[:MaxLabelLength])
}
