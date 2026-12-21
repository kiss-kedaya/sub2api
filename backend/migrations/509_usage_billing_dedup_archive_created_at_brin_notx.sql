-- usage_billing_dedup_archive 按时间追加归档旧账务幂等键。
-- 使用 BRIN 索引支撑按 created_at 的冷留存有界批量清理，避免全表扫描与高写放大。
-- 使用 CONCURRENTLY 避免阻塞归档写入（*_notx.sql 不混用 SET LOCAL）。

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_billing_dedup_archive_created_at_brin
    ON usage_billing_dedup_archive
    USING BRIN (created_at);
