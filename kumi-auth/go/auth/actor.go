package auth

import (
	"context"
	"strings"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

// ReadEventActor answers who caused a fact from the verified token in ctx: an app when the token has no subject of
// its own (client credentials), a user otherwise.
func ReadEventActor(ctx context.Context) (cloudevent.Actor, bool) {
	claims, ok := FromContext(ctx)
	if !ok {
		return cloudevent.Actor{}, false
	}
	if claims.Subject == "" || claims.Subject == claims.ClientID {
		id := claims.Subject
		if id == "" {
			id = claims.ClientID
		}
		return cloudevent.Actor{ID: id, Type: cloudevent.ActorApp}, true
	}
	return cloudevent.Actor{ID: claims.Subject, Type: cloudevent.ActorUser}, true
}

// BuildEventActor answers the actor of the token in ctx, or the system job when there is no token, as in workers.
func BuildEventActor(ctx context.Context, system string) cloudevent.Actor {
	if actor, ok := ReadEventActor(ctx); ok {
		return actor
	}
	return cloudevent.Actor{ID: system, Type: cloudevent.ActorSystem}
}

// ReadActorLabel answers the display name of the actor of the token in ctx, from the name claim: a person's name or an
// app's name. It goes only in the actor_label of an audit fact, never in a header nor in a domain fact (ADR 27).
func ReadActorLabel(ctx context.Context) string {
	claims, ok := FromContext(ctx)
	if !ok {
		return ""
	}
	return strings.TrimSpace(claims.Name)
}
