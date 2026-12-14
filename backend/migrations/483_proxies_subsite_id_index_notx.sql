CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_proxies_subsite_active
    ON proxies (subsite_id, status, id DESC)
    WHERE deleted_at IS NULL;
