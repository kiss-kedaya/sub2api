-- 公告分站隔离与主站重要公告下发开关（单表 announcements）。
-- 索引由 364_announcements_subsite_id_index_notx.sql 独立非阻塞创建。
SET LOCAL lock_timeout = '5s';

ALTER TABLE announcements
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE CASCADE;

ALTER TABLE announcements
    ADD COLUMN IF NOT EXISTS show_on_subsites BOOLEAN NOT NULL DEFAULT FALSE;
