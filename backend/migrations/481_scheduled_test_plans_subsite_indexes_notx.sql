CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_stp_subsite_enabled_next_run
    ON scheduled_test_plans (subsite_id, enabled, next_run_at)
    WHERE subsite_id IS NOT NULL;

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_stp_subsite_account_quality
    ON scheduled_test_plans (account_id)
    WHERE subsite_id IS NOT NULL AND quality_check_enabled = TRUE;
