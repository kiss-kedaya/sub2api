-- Non-transactional migration: CREATE INDEX CONCURRENTLY avoids blocking writes
-- on usage_zero_output_diagnostics during account profile index creation.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_zero_output_diag_account_created_at
    ON usage_zero_output_diagnostics (account_id, created_at DESC);
