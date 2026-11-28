-- 非阻塞创建 support_tickets.subsite_id 部分索引（与 362 配套）。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_support_tickets_subsite_id
    ON support_tickets (subsite_id)
    WHERE subsite_id IS NOT NULL;
