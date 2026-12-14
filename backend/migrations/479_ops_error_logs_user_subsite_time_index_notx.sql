-- Non-transactional (*_notx.sql): CREATE INDEX CONCURRENTLY avoids blocking hot writes on ops_error_logs.
-- Covers only subsite customer client-visible errors (~1.93% of rows, ~10-15 MB vs 264 MB full index).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ops_error_logs_user_subsite_time
    ON ops_error_logs (user_subsite_id, created_at DESC, id DESC)
    WHERE user_subsite_id IS NOT NULL
      AND (COALESCE(status_code, 0) >= 400 OR error_type::text = 'cyber_policy'::text);
