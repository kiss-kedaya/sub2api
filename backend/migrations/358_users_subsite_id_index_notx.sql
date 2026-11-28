-- 非事务执行（*_notx.sql）：仅含纯 CREATE INDEX CONCURRENTLY IF NOT EXISTS，不阻塞 users 热表写入。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_users_subsite_id
    ON users (subsite_id)
    WHERE subsite_id IS NOT NULL;
