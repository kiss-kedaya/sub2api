-- Non-transactional migration: CREATE INDEX CONCURRENTLY cannot run inside a transaction
-- and avoids blocking concurrent writes on hot ops_error_logs.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ops_error_logs_upstream_request_id
    ON ops_error_logs (upstream_request_id)
    WHERE upstream_request_id IS NOT NULL;
