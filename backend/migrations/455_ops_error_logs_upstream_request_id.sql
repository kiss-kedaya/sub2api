SET LOCAL lock_timeout = '5s';

ALTER TABLE ops_error_logs
    ADD COLUMN IF NOT EXISTS upstream_request_id VARCHAR(128);
