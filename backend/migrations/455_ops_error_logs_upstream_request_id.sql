SET LOCAL lock_timeout = '5s';

ALTER TABLE ops_error_logs
    ADD COLUMN IF NOT EXISTS upstream_request_id VARCHAR(128);

CREATE INDEX IF NOT EXISTS idx_ops_error_logs_upstream_request_id
    ON ops_error_logs (upstream_request_id)
    WHERE upstream_request_id IS NOT NULL;
