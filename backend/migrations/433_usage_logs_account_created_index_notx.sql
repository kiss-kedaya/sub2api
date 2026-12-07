-- Ensure idx_usage_logs_account_created_at exists on both non-partitioned and
-- partitioned usage_logs layouts. migrations_runner.go drops any leftover
-- invalid index before retrying and, when usage_logs is partitioned, creates
-- the parent index (ON ONLY + per-partition CONCURRENTLY + ATTACH PARTITION)
-- so future partitions created by createUsageLogsPartition inherit it too.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_account_created_at
    ON usage_logs (account_id, created_at);
