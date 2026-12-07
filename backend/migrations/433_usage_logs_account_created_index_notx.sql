CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_account_created_at
    ON usage_logs (account_id, created_at);
