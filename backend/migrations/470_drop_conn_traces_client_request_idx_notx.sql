-- Non-transactional (*_notx.sql): only pure DROP INDEX CONCURRENTLY IF EXISTS statement on request_connection_traces.
-- Drops request_connection_traces_client_request_idx (from 276): non-partial btree indexing every empty ''
-- client_request_id across 3-day diagnostic traces. Queries on request_connection_traces always carry a time window
-- and client_request_id lookups can pivot through usage_logs.idx_usage_logs_client_request_id.

DROP INDEX CONCURRENTLY IF EXISTS request_connection_traces_client_request_idx;
