-- 非阻塞创建 redeem_codes.subsite_id 部分索引（与 363 配套）。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_redeem_codes_subsite_id
    ON redeem_codes (subsite_id)
    WHERE subsite_id IS NOT NULL;
