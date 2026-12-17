//go:build integration

package integration

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
)

func TestEntityAndEventAreCommittedTogether(t *testing.T) {
	tenant := newTenant(sharedSchema)
	_, written := createAccount(t, tenant)

	if got := countRows(t, tenant, "account"); got != 1 {
		t.Fatalf("accounts: got %d, want 1", got)
	}
	pending := fetchPending(t, tenant, 10)
	if len(pending) != 1 {
		t.Fatalf("pending: got %d, want 1", len(pending))
	}
	assertSameEvent(t, pending[0], written, tenant.id)
}

func assertSameEvent(t *testing.T, got, want outbox.Message, tenantID ids.UUID) {
	t.Helper()
	if got.CreatedAt.IsZero() {
		t.Fatal("created_at not set")
	}
	want.TenantID, want.CreatedAt = tenantID, got.CreatedAt
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("message mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestRollbackLeavesNeitherEntityNorEvent(t *testing.T) {
	boom := errors.New("boom")
	cases := map[string]func(ctx context.Context, tx pgx.Tx, accountID ids.UUID) error{
		"error after both writes": func(ctx context.Context, tx pgx.Tx, accountID ids.UUID) error {
			if err := outbox.Write(ctx, tx, newMessage(accountID)); err != nil {
				return err
			}
			return boom
		},
		"duplicate event id": func(ctx context.Context, tx pgx.Tx, accountID ids.UUID) error {
			message := newMessage(accountID)
			return outbox.Write(ctx, tx, message, message)
		},
		"invalid event": func(ctx context.Context, tx pgx.Tx, _ ids.UUID) error {
			return outbox.Write(ctx, tx, outbox.Message{})
		},
	}
	for name, writeEvent := range cases {
		t.Run(name, func(t *testing.T) {
			tenant := newTenant(sharedSchema)
			err := db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
				accountID := ids.NewV7()
				if err := insertAccount(ctx, tx, tenant.id, accountID); err != nil {
					return err
				}
				return writeEvent(ctx, tx, accountID)
			})
			if err == nil {
				t.Fatal("expected error")
			}
			if accounts, events := countRows(t, tenant, "account"), countRows(t, tenant, "outbox"); accounts != 0 || events != 0 {
				t.Fatalf("got %d accounts and %d events, want none", accounts, events)
			}
		})
	}
}

func TestPanicRollsBackAndReleasesTheConnection(t *testing.T) {
	tenant := newTenant(sharedSchema)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		_ = db.InTx(tenant.ctx, func(ctx context.Context, tx pgx.Tx) error {
			if err := insertAccount(ctx, tx, tenant.id, ids.NewV7()); err != nil {
				return err
			}
			panic("boom")
		})
	}()
	if got := countRows(t, tenant, "account"); got != 0 {
		t.Fatalf("accounts: got %d, want 0", got)
	}
	if acquired := pool.Stat().AcquiredConns(); acquired != 0 {
		t.Fatalf("acquired conns: got %d, want 0", acquired)
	}
}
