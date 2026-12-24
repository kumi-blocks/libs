CREATE TABLE inbox (
    tenant_id    uuid        NOT NULL,
    consumer     text        NOT NULL,
    event_id     uuid        NOT NULL,
    processed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, consumer, event_id)
);

CREATE INDEX inbox_tenant_processed_at_idx ON inbox (tenant_id, processed_at);

ALTER TABLE inbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE inbox FORCE ROW LEVEL SECURITY;
CREATE POLICY inbox_tenant ON inbox
    USING (tenant_id = NULLIF(current_setting('kumi.tenant_id', true), '')::uuid)
    WITH CHECK (tenant_id = NULLIF(current_setting('kumi.tenant_id', true), '')::uuid);
