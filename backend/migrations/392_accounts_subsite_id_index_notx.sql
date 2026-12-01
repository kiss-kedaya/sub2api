CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_accounts_subsite_id
    ON accounts (subsite_id)
    WHERE subsite_id IS NOT NULL AND deleted_at IS NULL;
