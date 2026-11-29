-- 分站系统核心表（M1–M4 全量新表，纯增量建表，不修改既有热表）：
--   1. subsites: 分站主体、品牌配置、分润/风控参数（默认 spread_only、7天冻结、3倍加价上限）；
--   2. subsite_domains: 自定义域名、DNS 核验令牌与证书状态；
--   3. subsite_group_configs: L1 分站级分组展示名/描述/加价倍率；
--   4. subsite_user_group_rates: L2 分站单用户专属分组倍率；
--   5. subsite_wallets: 分站长分润钱包（冻结/可用/累计/负欠款）；
--   6. subsite_commission_ledger: 幂等分润/解冻/回冲/发码/划转不可变账本；
--   7. subsite_usage_hourly / subsite_usage_daily: 分站增量用量汇总表（禁止看板扫 usage_logs）；
--   8. subsite_audit_logs: 分站长写/高敏操作不可变审计日志（保留 >=90 天）。
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsites (
    id BIGSERIAL PRIMARY KEY,
    owner_user_id BIGINT NOT NULL UNIQUE REFERENCES users(id) ON DELETE RESTRICT,
    status VARCHAR(20) NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'active', 'suspended', 'closed')),
    site_name VARCHAR(120) NOT NULL DEFAULT '',
    site_subtitle VARCHAR(200) NOT NULL DEFAULT '',
    logo_url TEXT NOT NULL DEFAULT '',
    contact_url TEXT NOT NULL DEFAULT '',
    footer_text VARCHAR(500) NOT NULL DEFAULT '',
    show_main_announcements BOOLEAN NOT NULL DEFAULT TRUE,
    auto_approve_domains BOOLEAN NOT NULL DEFAULT FALSE,
    rebate_mode VARCHAR(20) NOT NULL DEFAULT 'spread_only'
        CHECK (rebate_mode IN ('spread_only', 'hybrid')),
    max_markup_ratio NUMERIC(12,6) NOT NULL DEFAULT 3.000000
        CHECK (max_markup_ratio >= 1.0 AND max_markup_ratio <= 20.0),
    commission_freeze_days INTEGER NOT NULL DEFAULT 7
        CHECK (commission_freeze_days >= 0 AND commission_freeze_days <= 365),
    daily_transfer_limit NUMERIC(20,8) NOT NULL DEFAULT 1000.00000000
        CHECK (daily_transfer_limit >= 0),
    admin_note TEXT NOT NULL DEFAULT '',
    approved_at TIMESTAMPTZ NULL,
    approved_by BIGINT NULL REFERENCES users(id) ON DELETE SET NULL,
    suspended_at TIMESTAMPTZ NULL,
    closed_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subsites_status
    ON subsites (status);

CREATE TABLE IF NOT EXISTS subsite_domains (
    id BIGSERIAL PRIMARY KEY,
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    domain VARCHAR(253) NOT NULL UNIQUE
        CHECK (domain = LOWER(domain) AND domain <> ''),
    verify_token VARCHAR(128) NOT NULL,
    dns_verified_at TIMESTAMPTZ NULL,
    cert_status VARCHAR(24) NOT NULL DEFAULT 'pending_dns'
        CHECK (cert_status IN ('pending_dns', 'pending_cert', 'active', 'error')),
    cert_last_error TEXT NOT NULL DEFAULT '',
    cert_checked_at TIMESTAMPTZ NULL,
    is_primary BOOLEAN NOT NULL DEFAULT FALSE,
    status VARCHAR(24) NOT NULL DEFAULT 'pending_dns'
        CHECK (status IN ('pending_dns', 'dns_verified', 'active', 'disabled', 'revoked')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subsite_domains_subsite_id
    ON subsite_domains (subsite_id);

CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_domains_primary
    ON subsite_domains (subsite_id)
    WHERE is_primary = TRUE;

CREATE TABLE IF NOT EXISTS subsite_group_configs (
    id BIGSERIAL PRIMARY KEY,
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    group_id BIGINT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    display_name VARCHAR(120) NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    rate_multiplier NUMERIC(12,6) NOT NULL CHECK (rate_multiplier > 0),
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_subsite_group_configs_subsite_group UNIQUE (subsite_id, group_id)
);

CREATE INDEX IF NOT EXISTS idx_subsite_group_configs_group_id
    ON subsite_group_configs (group_id);

CREATE TABLE IF NOT EXISTS subsite_user_group_rates (
    id BIGSERIAL PRIMARY KEY,
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    group_id BIGINT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    rate_multiplier NUMERIC(12,6) NOT NULL CHECK (rate_multiplier > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_subsite_user_group_rates_key UNIQUE (subsite_id, user_id, group_id)
);

CREATE INDEX IF NOT EXISTS idx_subsite_user_group_rates_user
    ON subsite_user_group_rates (user_id, group_id);

CREATE TABLE IF NOT EXISTS subsite_wallets (
    subsite_id BIGINT PRIMARY KEY REFERENCES subsites(id) ON DELETE CASCADE,
    frozen_commission NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (frozen_commission >= 0),
    available_commission NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (available_commission >= 0),
    total_earned NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (total_earned >= 0),
    total_withdrawn NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (total_withdrawn >= 0),
    debt_balance NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (debt_balance >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS subsite_commission_ledger (
    id BIGSERIAL PRIMARY KEY,
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    source_type VARCHAR(32) NOT NULL
        CHECK (source_type IN (
            'usage', 'media', 'batch_image', 'video', 'ws', 'tool',
            'refund_reversal', 'thaw', 'transfer_to_balance',
            'redeem_code_issue', 'redeem_code_revoke', 'sub_user_transfer',
            'admin_adjust'
        )),
    source_ref_id VARCHAR(160) NOT NULL,
    user_id BIGINT NULL REFERENCES users(id) ON DELETE SET NULL,
    group_id BIGINT NULL REFERENCES groups(id) ON DELETE SET NULL,
    order_id BIGINT NULL,
    billed_amount NUMERIC(20,8) NOT NULL DEFAULT 0,
    platform_cost NUMERIC(20,8) NOT NULL DEFAULT 0,
    spread_amount NUMERIC(20,8) NOT NULL DEFAULT 0,
    status VARCHAR(20) NOT NULL DEFAULT 'frozen'
        CHECK (status IN ('frozen', 'thawed', 'reversed', 'settled')),
    thaw_at TIMESTAMPTZ NULL,
    thawed_at TIMESTAMPTZ NULL,
    reversed_amount NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (reversed_amount >= 0),
    note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_subsite_commission_ledger_source UNIQUE (source_type, source_ref_id)
);

CREATE INDEX IF NOT EXISTS idx_subsite_commission_ledger_subsite_created
    ON subsite_commission_ledger (subsite_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_subsite_commission_ledger_thaw
    ON subsite_commission_ledger (status, thaw_at)
    WHERE status = 'frozen';

CREATE INDEX IF NOT EXISTS idx_subsite_commission_ledger_user_status
    ON subsite_commission_ledger (subsite_id, user_id, status)
    WHERE user_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS subsite_usage_hourly (
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    bucket_time TIMESTAMPTZ NOT NULL,
    requests BIGINT NOT NULL DEFAULT 0,
    tokens BIGINT NOT NULL DEFAULT 0,
    billed_amount NUMERIC(20,8) NOT NULL DEFAULT 0,
    platform_cost NUMERIC(20,8) NOT NULL DEFAULT 0,
    spread_amount NUMERIC(20,8) NOT NULL DEFAULT 0,
    recharge_amount NUMERIC(20,8) NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (subsite_id, bucket_time)
);

CREATE TABLE IF NOT EXISTS subsite_usage_daily (
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    bucket_date DATE NOT NULL,
    requests BIGINT NOT NULL DEFAULT 0,
    tokens BIGINT NOT NULL DEFAULT 0,
    billed_amount NUMERIC(20,8) NOT NULL DEFAULT 0,
    platform_cost NUMERIC(20,8) NOT NULL DEFAULT 0,
    spread_amount NUMERIC(20,8) NOT NULL DEFAULT 0,
    recharge_amount NUMERIC(20,8) NOT NULL DEFAULT 0,
    new_users BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (subsite_id, bucket_date)
);

CREATE TABLE IF NOT EXISTS subsite_audit_logs (
    id BIGSERIAL PRIMARY KEY,
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    actor_user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    action VARCHAR(64) NOT NULL,
    target_type VARCHAR(32) NOT NULL DEFAULT '',
    target_id VARCHAR(64) NOT NULL DEFAULT '',
    detail_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ip VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subsite_audit_logs_subsite_created
    ON subsite_audit_logs (subsite_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_subsite_audit_logs_created
    ON subsite_audit_logs (created_at);
