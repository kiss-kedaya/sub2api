-- 非事务执行（*_notx.sql）：仅含纯 CREATE INDEX CONCURRENTLY IF NOT EXISTS，不阻塞 api_keys 热表写入。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_api_keys_team_id
    ON api_keys (team_id, created_at DESC)
    WHERE team_id IS NOT NULL AND deleted_at IS NULL;
