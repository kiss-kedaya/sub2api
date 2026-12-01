SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsite_bonus_wallets (
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    balance NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (balance >= 0),
    total_redeemed NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (total_redeemed >= 0),
    total_consumed NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (total_consumed >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (subsite_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_subsite_bonus_wallets_user
    ON subsite_bonus_wallets (user_id);

CREATE TABLE IF NOT EXISTS subsite_bonus_ledger (
    id BIGSERIAL PRIMARY KEY,
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    action VARCHAR(32) NOT NULL CHECK (action IN ('redeem', 'consume', 'clamp_consume', 'refund', 'adjust')),
    amount NUMERIC(20, 8) NOT NULL,
    balance_before NUMERIC(20, 8) NOT NULL CHECK (balance_before >= 0),
    balance_after NUMERIC(20, 8) NOT NULL CHECK (balance_after >= 0),
    redeem_code_id BIGINT NULL REFERENCES redeem_codes(id) ON DELETE SET NULL,
    request_id VARCHAR(128) NULL,
    usage_log_id BIGINT NULL,
    group_id BIGINT NULL,
    remark TEXT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_bonus_ledger_request_idemp
    ON subsite_bonus_ledger (subsite_id, user_id, action, request_id)
    WHERE request_id IS NOT NULL AND request_id <> '';

CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_bonus_ledger_redeem_code
    ON subsite_bonus_ledger (redeem_code_id)
    WHERE redeem_code_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_subsite_bonus_ledger_subsite_user_created
    ON subsite_bonus_ledger (subsite_id, user_id, created_at DESC, id DESC);
