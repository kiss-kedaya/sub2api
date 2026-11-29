-- 用户归属分站锚点（单热表 users，索引拆分至 358_users_subsite_id_index_notx.sql）。
-- 数据库级触发器保证 users.subsite_id 一旦非空，严禁被篡改为另一个非空分站 ID（防抢单与跨站跳单）。
SET LOCAL lock_timeout = '5s';

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE RESTRICT;

CREATE OR REPLACE FUNCTION prevent_user_subsite_reassignment()
RETURNS TRIGGER AS $$
BEGIN
    IF OLD.subsite_id IS NOT NULL
       AND NEW.subsite_id IS NOT NULL
       AND NEW.subsite_id <> OLD.subsite_id THEN
        RAISE EXCEPTION 'users.subsite_id cannot be reassigned from % to %', OLD.subsite_id, NEW.subsite_id
            USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_users_subsite_id_immutable ON users;
CREATE TRIGGER trg_users_subsite_id_immutable
    BEFORE UPDATE OF subsite_id ON users
    FOR EACH ROW
    EXECUTE FUNCTION prevent_user_subsite_reassignment();
