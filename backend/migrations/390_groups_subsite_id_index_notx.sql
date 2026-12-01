CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_groups_subsite_id
    ON groups (subsite_id)
    WHERE subsite_id IS NOT NULL AND deleted_at IS NULL;
