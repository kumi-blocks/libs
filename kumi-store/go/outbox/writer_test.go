package outbox

import (
	"context"
	"errors"
	"testing"

	"github.com/kumi-blocks/libs/kumi-core/go/errs"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

func TestWriteWithoutTenantFails(t *testing.T) {
	err := Write(context.Background(), nil, Message{})
	if !errs.HasCode(err, errs.TenantNotResolved) {
		t.Fatalf("expected KUMI-0013, got %v", err)
	}
}

func TestWriteRejectsInvalidMessages(t *testing.T) {
	ctx := tenancy.WithTenant(context.Background(), tenancy.Tenant{ID: ids.NewV7()})
	valid := Message{AggregateType: "account", AggregateID: "1", EventType: "created", Topic: "t"}
	cases := map[string]func(*Message){
		"other tenant":      func(m *Message) { m.TenantID = ids.NewV7() },
		"no aggregate type": func(m *Message) { m.AggregateType = "" },
		"no aggregate id":   func(m *Message) { m.AggregateID = "" },
		"no event type":     func(m *Message) { m.EventType = "" },
		"no topic":          func(m *Message) { m.Topic = "" },
	}
	for name, mutate := range cases {
		m := valid
		mutate(&m)
		if err := Write(ctx, nil, m); !errors.Is(err, ErrInvalidMessage) {
			t.Errorf("%s: expected ErrInvalidMessage, got %v", name, err)
		}
	}
}

func TestWriteWithoutMessagesDoesNothing(t *testing.T) {
	ctx := tenancy.WithTenant(context.Background(), tenancy.Tenant{ID: ids.NewV7()})
	if err := Write(ctx, nil); err != nil {
		t.Fatal(err)
	}
}
