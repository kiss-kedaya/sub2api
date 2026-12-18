-- 非阻塞创建主站返利提现幂等唯一索引与多来源提现查询复合索引。
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_swr_affiliate_idempotency
    ON subsite_withdrawal_requests (owner_user_id, idempotency_key)
    WHERE source_type = 'affiliate' AND idempotency_key <> '';

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_swr_owner_source_created
    ON subsite_withdrawal_requests (owner_user_id, source_type, created_at DESC, id DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_swr_source_status_created
    ON subsite_withdrawal_requests (source_type, status, created_at DESC, id DESC);
