-- 支付订单归属分站字段（单表 payment_orders），用于分站回跳白名单、分站充值汇总与退款分润回冲。
-- 索引由 365_payment_orders_subsite_id_index_notx.sql 独立非阻塞创建。
SET LOCAL lock_timeout = '5s';

ALTER TABLE payment_orders
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE SET NULL;
