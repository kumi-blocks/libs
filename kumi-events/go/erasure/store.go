package erasure

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-events/go/cloudevent"
	"github.com/kumi-blocks/libs/kumi-store/go/outbox"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/registry"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
)

// Schema is the DDL of the table, for the migrations of the product.
//
//go:embed schema.sql
var Schema string

const (
	lockLeases = "SELECT pg_advisory_xact_lock(hashtextextended('kumi.erasure.' || current_schema(), 0))"
	// One erasure at a time per service, whichever replica runs it: the others work for the customers.
	selectBusy   = "SELECT EXISTS (SELECT 1 FROM tenant_erasures WHERE lease_holder <> $1 AND leased_until > now())"
	upsertLeased = `INSERT INTO tenant_erasures AS e (erasure_id, tenant_id, erased_tenant_id, lease_holder, leased_until)
VALUES ($1, $2, $3, $4, now() + $5::interval)
ON CONFLICT (erasure_id) DO UPDATE SET lease_holder = $4, leased_until = now() + $5::interval
WHERE e.erased_tenant_id = $3
RETURNING simulated_at, baseline, report, report_version, reported_at`
	releaseLease   = "UPDATE tenant_erasures SET lease_holder = NULL, leased_until = NULL WHERE erasure_id = $1 AND lease_holder = $2"
	updateBaseline = "UPDATE tenant_erasures SET baseline = $2 WHERE erasure_id = $1 AND baseline IS NULL"
	updateReport   = `UPDATE tenant_erasures SET report = $2, report_version = $3, reported_at = $4,
    simulated_at = CASE WHEN $5 THEN COALESCE(simulated_at, $4) ELSE simulated_at END
WHERE erasure_id = $1`
)

// state is what the service remembers of one erasure. It never says how far a delete went: that is what still exists.
type state struct {
	simulatedAt *time.Time
	baseline    map[string]int64
	report      *Report
	version     int64
	reportedAt  time.Time
}

type store struct {
	db       Transactor
	product  string
	platform tenancy.Tenant
	holder   ids.UUID
	lease    time.Duration
}

func (s store) inPlatform(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return s.db.InTx(tenancy.WithTenant(ctx, s.platform), fn)
}

// claim takes or renews the lease of the erasure. ok is false while another replica erases.
func (s store) claim(ctx context.Context, order registry.ErasureOrder) (st state, ok bool, err error) {
	err = s.inPlatform(ctx, func(ctx context.Context, tx pgx.Tx) (claimErr error) {
		st, ok, claimErr = s.claimInTx(ctx, tx, order)
		return claimErr
	})
	return st, ok, err
}

func (s store) claimInTx(ctx context.Context, tx pgx.Tx, order registry.ErasureOrder) (state, bool, error) {
	if _, err := tx.Exec(ctx, lockLeases); err != nil {
		return state{}, false, fmt.Errorf("erasure: lock the leases: %w", err)
	}
	var busy bool
	if err := tx.QueryRow(ctx, selectBusy, s.holder).Scan(&busy); err != nil {
		return state{}, false, fmt.Errorf("erasure: read the leases: %w", err)
	}
	if busy {
		return state{}, false, nil
	}
	var st state
	var reportedAt *time.Time
	err := tx.QueryRow(ctx, upsertLeased, order.ID, s.platform.ID, order.Tenant.ID, s.holder, s.lease).
		Scan(&st.simulatedAt, &st.baseline, &st.report, &st.version, &reportedAt)
	if err != nil {
		return state{}, false, fmt.Errorf("erasure: take the lease of %s for tenant %s: %w", order.ID, order.Tenant.ID, err)
	}
	if reportedAt != nil {
		st.reportedAt = *reportedAt
	}
	return st, true, nil
}

func (s store) release(ctx context.Context, erasureID ids.UUID) error {
	return s.inPlatform(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, releaseLease, erasureID, s.holder)
		return err
	})
}

func (s store) saveBaseline(ctx context.Context, erasureID ids.UUID, baseline map[string]int64) error {
	raw, err := json.Marshal(baseline)
	if err != nil {
		return err
	}
	return s.inPlatform(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, updateBaseline, erasureID, raw)
		return err
	})
}

// publish keeps the report and writes it in the outbox of the platform tenant, in one transaction: the outbox of the
// erased tenant goes with it.
func (s store) publish(ctx context.Context, r Report, version int64) error {
	if err := r.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("erasure: encode the report: %w", err)
	}
	headers, err := cloudevent.BuildHeaders(ctx, cloudevent.Actor{ID: s.product, Type: cloudevent.ActorSystem})
	if err != nil {
		return err
	}
	return s.inPlatform(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, updateReport, r.ErasureID, payload, version, r.OccurredAt, r.Mode == tenancy.ErasureSimulate); err != nil {
			return fmt.Errorf("erasure: keep the report: %w", err)
		}
		return outbox.Write(ctx, tx, outbox.Message{
			ID: ids.NewV7(), TenantID: s.platform.ID, AggregateType: Aggregate, AggregateID: r.ErasureID.String(), AggregateVersion: version,
			EventType: BuildType(s.product), Topic: BuildTopic(s.product), Headers: headers, Payload: payload, CreatedAt: r.OccurredAt,
		})
	})
}
