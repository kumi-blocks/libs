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

func TestReadActorLabelComesFromTheNameClaim(t *testing.T) {
	cases := map[string]struct {
		claims Claims
		want   string
	}{
		"person":  {Claims{Subject: "user-1", ClientID: "console", Name: " Ana Souza "}, "Ana Souza"},
		"app":     {Claims{Subject: "billing", ClientID: "billing", Name: "Billing"}, "Billing"},
		"no name": {Claims{Subject: "user-1", ClientID: "console"}, ""},
	}
	for name, tc := range cases {
		if got := ReadActorLabel(WithClaims(context.Background(), tc.claims)); got != tc.want {
			t.Errorf("%s: label = %q", name, got)
		}
	}
	if got := ReadActorLabel(context.Background()); got != "" {
		t.Fatalf("label without claims = %q", got)
	}
}

func TestReadCallingServiceTellsOnlyAService(t *testing.T) {
	if name, ok := ReadCallingService(WithClaims(t.Context(), Claims{Caller: "service:kura"})); !ok || name != "kura" {
		t.Fatalf("got %q, %v", name, ok)
	}
	if _, ok := ReadCallingService(WithClaims(t.Context(), Claims{Caller: CallerApp})); ok {
		t.Error("an app is not a service")
	}
	if _, ok := ReadCallingService(t.Context()); ok {
		t.Error("nobody is not a service")
	}
}
