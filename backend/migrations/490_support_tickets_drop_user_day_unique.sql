-- 移除每用户每日仅限 1 条工单的数据库唯一约束，改由应用层在 support_ticket_user_locks 行锁下按配置执行每日上限（#1231）。
-- 普通索引已由 489_support_tickets_user_day_index_notx.sql 提前非阻塞建立。
SET LOCAL lock_timeout = '5s';

ALTER TABLE support_tickets
    DROP CONSTRAINT IF EXISTS support_tickets_user_day_unique;
