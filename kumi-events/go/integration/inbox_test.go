//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"

	"github.com/kumi-blocks/libs/kumi-events/go/inbox"
)

func TestInboxForgetsAnEventOnlyAfterTheRetention(t *testing.T) {
	const consumerName = "it-inbox-retention"
	now := time.Now()
	record := func(tenant tenancy.Tenant, id ids.UUID, age time.Duration) {
		t.Helper()
		_, err := admin.Exec(context.Background(), "INSERT INTO "+sharedSchema+".inbox (tenant_id, consumer, event_id, processed_at) VALUES ($1, $2, $3, $4)",
			tenant.ID, consumerName, id, now.Add(-age))
		if err != nil {
			t.Fatal(err)
		}
	}
	expired, kept, ofAnother := ids.NewV7(), ids.NewV7(), ids.NewV7()
	record(tenantOne, expired, inbox.MinRetention+time.Minute)
	record(tenantOne, kept, inbox.MinRetention-time.Minute)
	record(tenantTwo, ofAnother, inbox.MinRetention+time.Minute)
	for range inbox.DefaultDeleteBatch {
		record(tenantOne, ids.NewV7(), inbox.MinRetention+time.Hour)
	}
	box := inbox.New(database)
	ctx := tenancy.WithTenant(context.Background(), tenantOne)

	deleted, err := box.DeleteProcessedBefore(ctx, now.Add(-inbox.MinRetention), now)

	if err != nil || deleted != inbox.DefaultDeleteBatch+1 {
		t.Fatalf("deleted = %d, err = %v", deleted, err)
	}
	process := func(tenant tenancy.Tenant, id ids.UUID) bool {
		t.Helper()
		duplicate, processErr := box.ProcessOnce(tenancy.WithTenant(context.Background(), tenant), consumerName, id, func(context.Context) error { return nil })
		if processErr != nil {
			t.Fatal(processErr)
		}
		return duplicate
	}
	if !process(tenantOne, kept) {
		t.Error("an event inside the retention was processed again")
	}
	if process(tenantOne, expired) {
		t.Error("an event past the retention was still remembered")
	}
	if !process(tenantTwo, ofAnother) {
		t.Error("the cleanup of one tenant deleted the row of another")
	}
	if _, err := box.DeleteProcessedBefore(ctx, now.Add(-inbox.MinRetention+time.Second), now); err == nil {
		t.Error("a cutoff inside the minimum retention was accepted")
	}
}
