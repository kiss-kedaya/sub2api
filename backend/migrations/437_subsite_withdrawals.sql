SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsite_payout_accounts (
    subsite_id BIGINT PRIMARY KEY REFERENCES subsites(id) ON DELETE CASCADE,
    usdt_network VARCHAR(24) NOT NULL DEFAULT '' CHECK (usdt_network IN ('', 'trc20', 'erc20', 'bep20', 'polygon', 'solana')),
    usdt_address VARCHAR(128) NOT NULL DEFAULT '',
    usdt_label VARCHAR(80) NOT NULL DEFAULT '',
    alipay_account_name VARCHAR(80) NOT NULL DEFAULT '',
    alipay_qr_data BYTEA NULL,
    alipay_qr_mime VARCHAR(32) NOT NULL DEFAULT '',
    alipay_qr_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    alipay_qr_size_bytes INT NOT NULL DEFAULT 0 CHECK (alipay_qr_size_bytes >= 0),
    alipay_qr_width INT NOT NULL DEFAULT 0 CHECK (alipay_qr_width >= 0),
    alipay_qr_height INT NOT NULL DEFAULT 0 CHECK (alipay_qr_height >= 0),
    alipay_qr_updated_at TIMESTAMPTZ NULL,
    last_verified_method VARCHAR(24) NOT NULL DEFAULT '',
    last_verified_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS subsite_withdrawal_requests (
    id BIGSERIAL PRIMARY KEY,
    request_no VARCHAR(48) NOT NULL UNIQUE,
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    owner_user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    idempotency_key VARCHAR(128) NOT NULL DEFAULT '',
    amount NUMERIC(20,8) NOT NULL CHECK (amount > 0),
    payout_method VARCHAR(24) NOT NULL CHECK (payout_method IN ('usdt', 'alipay')),
    snapshot_usdt_network VARCHAR(24) NOT NULL DEFAULT '',
    snapshot_usdt_address VARCHAR(128) NOT NULL DEFAULT '',
    snapshot_usdt_label VARCHAR(80) NOT NULL DEFAULT '',
    snapshot_alipay_account_name VARCHAR(80) NOT NULL DEFAULT '',
    snapshot_alipay_qr_data BYTEA NULL,
    snapshot_alipay_qr_mime VARCHAR(32) NOT NULL DEFAULT '',
    snapshot_alipay_qr_sha256 VARCHAR(64) NOT NULL DEFAULT '',
    snapshot_alipay_qr_width INT NOT NULL DEFAULT 0 CHECK (snapshot_alipay_qr_width >= 0),
    snapshot_alipay_qr_height INT NOT NULL DEFAULT 0 CHECK (snapshot_alipay_qr_height >= 0),
    owner_note TEXT NOT NULL DEFAULT '',
    status VARCHAR(24) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'paid', 'rejected', 'cancelled')),
    reviewed_by BIGINT NULL REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at TIMESTAMPTZ NULL,
    paid_by BIGINT NULL REFERENCES users(id) ON DELETE SET NULL,
    paid_at TIMESTAMPTZ NULL,
    payout_reference VARCHAR(200) NOT NULL DEFAULT '',
    admin_note TEXT NOT NULL DEFAULT '',
    reject_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_subsite_withdrawal_requests_subsite_idempotency
    ON subsite_withdrawal_requests (subsite_id, idempotency_key)
    WHERE idempotency_key <> '';

CREATE INDEX IF NOT EXISTS idx_subsite_withdrawal_requests_subsite_created
    ON subsite_withdrawal_requests (subsite_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_subsite_withdrawal_requests_status_created
    ON subsite_withdrawal_requests (status, created_at DESC, id DESC);
