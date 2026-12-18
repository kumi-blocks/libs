package auth

import (
	"context"
	"testing"

	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
)

func TestReadEventActorTellsUsersFromApps(t *testing.T) {
	cases := map[string]struct {
		claims Claims
		want   cloudevent.Actor
	}{
		"user":                {Claims{Subject: "user-1", ClientID: "console"}, cloudevent.Actor{ID: "user-1", Type: cloudevent.ActorUser}},
		"app without subject": {Claims{ClientID: "billing"}, cloudevent.Actor{ID: "billing", Type: cloudevent.ActorApp}},
		"app as subject":      {Claims{Subject: "billing", ClientID: "billing"}, cloudevent.Actor{ID: "billing", Type: cloudevent.ActorApp}},
	}
	for name, tc := range cases {
		got, ok := ReadEventActor(WithClaims(context.Background(), tc.claims))
		if !ok || got != tc.want {
			t.Errorf("%s: actor = %+v, %v", name, got, ok)
		}
	}
	if _, ok := ReadEventActor(context.Background()); ok {
		t.Fatal("actor without claims")
	}
}

func TestBuildEventActorFallsBackToTheSystem(t *testing.T) {
	if got := BuildEventActor(context.Background(), "kura-closer"); got != (cloudevent.Actor{ID: "kura-closer", Type: cloudevent.ActorSystem}) {
		t.Fatalf("actor = %+v", got)
	}
	ctx := WithClaims(context.Background(), Claims{Subject: "user-1", ClientID: "console"})
	if got := BuildEventActor(ctx, "kura-closer"); got.Type != cloudevent.ActorUser {
		t.Fatalf("actor = %+v", got)
	}
}
