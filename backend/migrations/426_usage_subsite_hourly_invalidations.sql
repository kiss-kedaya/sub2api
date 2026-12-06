SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS usage_subsite_hourly_invalidations (
    subsite_id BIGINT NOT NULL,
    bucket_start TIMESTAMPTZ NOT NULL,
    tx_xid XID8 NOT NULL DEFAULT pg_current_xact_id(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (subsite_id, bucket_start)
);

CREATE INDEX IF NOT EXISTS idx_usage_subsite_hourly_invalidations_bucket_start
    ON usage_subsite_hourly_invalidations (bucket_start);
