-- 非阻塞创建 announcements.subsite_id 部分索引（与 360 配套）。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_announcements_subsite_id
    ON announcements (subsite_id)
    WHERE subsite_id IS NOT NULL;
