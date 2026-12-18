-- 非阻塞创建 user_affiliate_ledger 仅主站返利钱包的冻结解冻部分索引，与分站长直入分站钱包行隔离。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ual_affiliate_frozen_thaw
    ON user_affiliate_ledger (user_id, frozen_until)
    WHERE wallet_target = 'affiliate' AND frozen_until IS NOT NULL;
