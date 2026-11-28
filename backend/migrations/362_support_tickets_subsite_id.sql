-- 工单归属分站字段（单表 support_tickets），支撑分站长仅查看并回复本分站下级工单。
-- 索引由 366_support_tickets_subsite_id_index_notx.sql 独立非阻塞创建。
SET LOCAL lock_timeout = '5s';

ALTER TABLE support_tickets
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE SET NULL;
