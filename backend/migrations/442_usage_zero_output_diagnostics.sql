-- Bounded, redacted raw upstream response diagnostics for billed zero-output LLM requests.
-- No inline FK against hot usage_logs so deployment acquires zero locks on usage_logs.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS usage_zero_output_diagnostics (
    id BIGSERIAL PRIMARY KEY,
    usage_log_id BIGINT NOT NULL DEFAULT 0,
    request_id VARCHAR(128) NOT NULL DEFAULT '',
    client_request_id VARCHAR(128) NOT NULL DEFAULT '',
    account_id BIGINT NOT NULL DEFAULT 0,
    group_id BIGINT NOT NULL DEFAULT 0,
    model VARCHAR(128) NOT NULL DEFAULT '',
    platform VARCHAR(64) NOT NULL DEFAULT '',
    phase VARCHAR(64) NOT NULL DEFAULT '',
    request_written BOOLEAN NOT NULL DEFAULT false,
    upstream_status INT NOT NULL DEFAULT 0,
    upstream_request_id VARCHAR(128) NOT NULL DEFAULT '',
    upstream_headers JSONB,
    upstream_body_snippet TEXT NOT NULL DEFAULT '',
    body_bytes_total BIGINT NOT NULL DEFAULT 0,
    body_truncated BOOLEAN NOT NULL DEFAULT false,
    sse_event_count INT NOT NULL DEFAULT 0,
    last_sse_event_type VARCHAR(128) NOT NULL DEFAULT '',
    response_bytes BIGINT NOT NULL DEFAULT 0,
    downstream_bytes BIGINT NOT NULL DEFAULT 0,
    duration_ms INT NOT NULL DEFAULT 0,
    error_summary TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_usage_zero_output_diag_usage_log_id
    ON usage_zero_output_diagnostics (usage_log_id)
    WHERE usage_log_id > 0;

CREATE INDEX IF NOT EXISTS idx_usage_zero_output_diag_request_id
    ON usage_zero_output_diagnostics (request_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_usage_zero_output_diag_client_request_id
    ON usage_zero_output_diagnostics (client_request_id, created_at DESC)
    WHERE client_request_id <> '';

CREATE INDEX IF NOT EXISTS idx_usage_zero_output_diag_created_at
    ON usage_zero_output_diagnostics (created_at);
