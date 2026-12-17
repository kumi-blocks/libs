package revocation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-events/go/consumer"
)

// EventType is the type Kagi writes in its outbox, <product>.<aggregate>.<fact>.v<major> as the relay requires (ADR 08,
// ADR 25); the watcher takes any major of its family.
const (
	EventType       = "kagi.access.revoked.v1"
	DefaultTopic    = "kagi.access.v1"
	DefaultLookback = 20 * time.Minute
)

var ErrInvalidRevocation = errors.New("revocation: invalid kagi.access.revoked.v1 payload")

type Config struct {
	Brokers  []string      `env:"AUTH_REVOCATION_BROKERS"`
	Topic    string        `env:"AUTH_REVOCATION_TOPIC" envDefault:"kagi.access.v1"`
	Lookback time.Duration `env:"AUTH_REVOCATION_LOOKBACK" envDefault:"20m"`
}

type Revocation struct {
	TenantID  ids.UUID
	Subject   string
	ClientID  string
	NotBefore time.Time
}

func (r Revocation) IsTenantWide() bool {
	return r.Subject == "" && r.ClientID == ""
}

type payload struct {
	TenantID  string    `json:"tenant_id"`
	Subject   string    `json:"subject,omitempty"`
	ClientID  string    `json:"client_id,omitempty"`
	NotBefore time.Time `json:"not_before"`
}

type Recorder interface {
	Record(r Revocation)
}

func IsAccessRevoked(eventType string) bool {
	return cloudevent.IsSameFamily(eventType, EventType)
}

func ParseRevocation(event cloudevent.Event) (Revocation, error) {
	var body payload
	if err := json.Unmarshal(event.Data, &body); err != nil {
		return Revocation{}, fmt.Errorf("%w: %w", ErrInvalidRevocation, err)
	}
	tenantID, err := ids.Parse(body.TenantID)
	switch {
	case err != nil || tenantID.IsNil():
		return Revocation{}, fmt.Errorf("%w: tenant_id %q", ErrInvalidRevocation, body.TenantID)
	case !event.TenantID.IsNil() && event.TenantID != tenantID:
		return Revocation{}, fmt.Errorf("%w: tenant_id %s differs from the event tenant %s", ErrInvalidRevocation, tenantID, event.TenantID)
	case body.NotBefore.IsZero():
		return Revocation{}, fmt.Errorf("%w: not_before is required", ErrInvalidRevocation)
	}
	return Revocation{TenantID: tenantID, Subject: body.Subject, ClientID: body.ClientID, NotBefore: body.NotBefore.UTC()}, nil
}

func NewHandler(revocations Recorder, logger *slog.Logger) consumer.Handler {
	return func(ctx context.Context, event cloudevent.Event) error {
		if !IsAccessRevoked(event.Type) {
			return nil
		}
		revocation, err := ParseRevocation(event)
		if err != nil {
			return err
		}
		revocations.Record(revocation)
		logger.InfoContext(ctx, "access revoked", "event_id", event.ID.String(), "tenant_id", revocation.TenantID.String(), "subject", revocation.Subject, "client_id", revocation.ClientID, "not_before", revocation.NotBefore)
		return nil
	}
}
