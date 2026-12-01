-- Drop usage_logs request-ID pg_trgm GIN indexes that are no longer needed by default queries.
-- Default usage_logs request_id searches (usage_log_repo_query.go) use exact = / IN (default and =id)
-- or case-sensitive prefix LIKE (...%) and explicit *id substring search is opt-in only.
-- Every one of these five columns has a dedicated btree index:
--   idx_usage_logs_request_id_api_key_unique (request_id, api_key_id) from 027
--   idx_usage_logs_upstream_request_id       (upstream_request_id)    from 233
--   idx_usage_logs_response_request_id       (response_request_id)    from 348
--   idx_usage_logs_client_request_id         (client_request_id)      from 348
--   idx_usage_logs_response_msg_id           (response_msg_id)        from 348
-- Non-transactional (*_notx.sql): only pure DROP INDEX CONCURRENTLY IF EXISTS statements on usage_logs.

DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_request_id_trgm;
DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_upstream_request_id_trgm;
DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_response_request_id_trgm;
DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_client_request_id_trgm;
DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_response_msg_id_trgm;
