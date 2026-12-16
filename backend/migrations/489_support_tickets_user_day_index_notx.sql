-- 非阻塞创建 support_tickets(user_id, creation_day) 普通索引，确保移除唯一约束前查询不退化为全表扫描（与 490 配套）。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_support_tickets_user_creation_day
    ON support_tickets (user_id, creation_day);
