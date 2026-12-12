-- Non-transactional (*_notx.sql): only pure DROP INDEX CONCURRENTLY IF EXISTS statements on usage_logs.
-- Drops two proven dead/redundant btree indexes on usage_logs without blocking writes:
--   1. idx_usage_logs_upstream_model_mismatch_created_at (from 195): 0 scans over 9 days of live traffic
--   2. idx_usage_logs_account_id (from 001): strictly prefix-covered by idx_usage_logs_account_created_at (account_id, created_at)

DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_upstream_model_mismatch_created_at;
DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_account_id;
