-- tenant_id is the platform tenant, the owner of the erasure: the rows outlive the tenant they erase.
CREATE TABLE tenant_erasures (
    erasure_id       uuid        PRIMARY KEY,
    tenant_id        uuid        NOT NULL,
    erased_tenant_id uuid        NOT NULL,
    simulated_at     timestamptz,
    baseline         jsonb,
    report           jsonb,
    report_version   bigint      NOT NULL DEFAULT 0,
    reported_at      timestamptz,
    lease_holder     uuid,
    leased_until     timestamptz
);

ALTER TABLE tenant_erasures ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_erasures FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_erasures_tenant ON tenant_erasures
    USING (tenant_id = NULLIF(current_setting('kumi.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('kumi.tenant_id', true), '')::uuid);
