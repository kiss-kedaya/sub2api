-- 兑换码归属分站字段（单表 redeem_codes），限制分站发码仅本分站下级核销与未核销原路退回。
-- 索引由 367_redeem_codes_subsite_id_index_notx.sql 独立非阻塞创建。
SET LOCAL lock_timeout = '5s';

ALTER TABLE redeem_codes
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE SET NULL;
