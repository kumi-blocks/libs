package cloudevent

import (
	"context"
	"fmt"
	"maps"
)

const (
	ActorUser   = "user"
	ActorApp    = "app"
	ActorSystem = "system"
)

// Actor is who caused the fact: the sub or client_id of the token, or the job that ran it.
type Actor struct {
	ID   string
	Type string
}

func (a Actor) IsZero() bool {
	return a.ID == "" && a.Type == ""
}

func (a Actor) validate() error {
	if a.IsZero() {
		return nil
	}
	switch {
	case a.ID == "":
		return fmt.Errorf("%w: actor without id", ErrInvalidEvent)
	case a.Type != ActorUser && a.Type != ActorApp && a.Type != ActorSystem:
		return fmt.Errorf("%w: actor type %q is not user, app or system", ErrInvalidEvent, a.Type)
	}
	return nil
}

// BuildHeaders returns the headers a command writes in outbox.Message.Headers: the trace context and the actor.
func BuildHeaders(ctx context.Context, actor Actor) (map[string]string, error) {
	if err := actor.validate(); err != nil {
		return nil, err
	}
	headers := BuildTraceHeaders(ctx)
	if !actor.IsZero() {
		maps.Copy(headers, map[string]string{HeaderActorID: actor.ID, HeaderActorType: actor.Type})
	}
	return headers, nil
}
