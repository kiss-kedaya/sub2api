CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_scheduled_test_results_created_id
    ON scheduled_test_results (created_at DESC, id DESC);
