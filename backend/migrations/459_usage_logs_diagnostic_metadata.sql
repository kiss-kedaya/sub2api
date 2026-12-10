-- O(1) metadata-only diagnostic columns on usage_logs (PG11+ constant default, no rewrite, no index lock).
SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_logs
    ADD COLUMN IF NOT EXISTS diag_flags SMALLINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS upstream_status_code SMALLINT,
    ADD COLUMN IF NOT EXISTS failover_attempts SMALLINT,
    ADD COLUMN IF NOT EXISTS stop_reason VARCHAR(48);
