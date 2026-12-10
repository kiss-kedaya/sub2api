-- Extend usage_zero_output_diagnostics with 3-tier progress, vendor fingerprint,
-- waiver reason, pre-waive cost, stop reason, delivered content bytes, and raw usage JSON.
SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_zero_output_diagnostics
    ADD COLUMN IF NOT EXISTS upstream_progress VARCHAR(16),
    ADD COLUMN IF NOT EXISTS vendor_fingerprint VARCHAR(32),
    ADD COLUMN IF NOT EXISTS waive_reason VARCHAR(64),
    ADD COLUMN IF NOT EXISTS pre_waive_cost NUMERIC(20,10),
    ADD COLUMN IF NOT EXISTS stop_reason VARCHAR(64),
    ADD COLUMN IF NOT EXISTS delivered_content_bytes BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS raw_usage_json JSONB;

CREATE INDEX IF NOT EXISTS idx_usage_zero_output_diag_account_created_at
    ON usage_zero_output_diagnostics (account_id, created_at DESC);
