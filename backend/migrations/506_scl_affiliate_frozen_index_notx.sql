-- 非阻塞创建 subsite_commission_ledger 分站冻结返利部分索引，支持 Channel B / 回收在 L3 预锁防 AB-BA 死锁。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_scl_subsite_affiliate_frozen
    ON subsite_commission_ledger (subsite_id, id)
    WHERE funding_scope = 'affiliate' AND status = 'frozen';
