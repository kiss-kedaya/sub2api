SET LOCAL lock_timeout = '5s';
-- 自助分站开通申请表（新建独立表，不修改既有热表；外键引用 users / subsites 会在建表期间短暂获取 SHARE ROW EXCLUSIVE 锁，由首行 lock_timeout 限制等待上限）

CREATE TABLE IF NOT EXISTS subsite_applications (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    site_name VARCHAR(120) NOT NULL,
    apply_reason TEXT NOT NULL DEFAULT '',
    status VARCHAR(20) NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'approved', 'rejected', 'closed')),
    qualification_type VARCHAR(32) NOT NULL
        CHECK (qualification_type IN ('cumulative_recharge', 'balance_fee')),
    threshold_snapshot NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (threshold_snapshot >= 0),
    total_recharged_snapshot NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (total_recharged_snapshot >= 0),
    fee_amount NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (fee_amount >= 0),
    fee_paid_at TIMESTAMPTZ NULL,
    fee_ref_id VARCHAR(128) NULL,
    fee_refunded_at TIMESTAMPTZ NULL,
    refund_ref_id VARCHAR(128) NULL,
    subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE SET NULL,
    reviewed_by BIGINT NULL REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at TIMESTAMPTZ NULL,
    review_note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 同一用户同时仅允许一条待审核申请（并发提交/重入硬门禁）
CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_applications_pending_user
    ON subsite_applications (user_id)
    WHERE status = 'pending';

-- 扣款与退款外部流水号唯一索引（live_wallet outbox 幂等键）
CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_applications_fee_ref
    ON subsite_applications (fee_ref_id)
    WHERE fee_ref_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_applications_refund_ref
    ON subsite_applications (refund_ref_id)
    WHERE refund_ref_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_subsite_applications_user_id
    ON subsite_applications (user_id, id DESC);

CREATE INDEX IF NOT EXISTS idx_subsite_applications_status_created
    ON subsite_applications (status, created_at DESC, id DESC);
