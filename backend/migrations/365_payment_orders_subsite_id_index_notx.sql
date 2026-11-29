-- 非阻塞创建 payment_orders.subsite_id 部分索引（与 361 配套）。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_payment_orders_subsite_id
    ON payment_orders (subsite_id)
    WHERE subsite_id IS NOT NULL;
