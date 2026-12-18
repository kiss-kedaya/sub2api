SET LOCAL lock_timeout = '5s';

-- Shared user-scoped payout account table (1:1 by user_id) for main-site affiliate
-- withdrawals and subsite owner withdrawals. Omits inline FK on hot table users to
-- guarantee zero lock contention on users during blue-green migration.
CREATE TABLE IF NOT EXISTS user_payout_accounts (
    user_id BIGINT PRIMARY KEY,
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

-- Idempotent backfill from existing subsite_payout_accounts (subsites.owner_user_id is UNIQUE).
INSERT INTO user_payout_accounts (
    user_id,
    usdt_network, usdt_address, usdt_label,
    alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,
    alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height, alipay_qr_updated_at,
    last_verified_method, last_verified_at,
    created_at, updated_at
)
SELECT s.owner_user_id,
       spa.usdt_network, spa.usdt_address, spa.usdt_label,
       spa.alipay_account_name, spa.alipay_qr_data, spa.alipay_qr_mime, spa.alipay_qr_sha256,
       spa.alipay_qr_size_bytes, spa.alipay_qr_width, spa.alipay_qr_height, spa.alipay_qr_updated_at,
       spa.last_verified_method, spa.last_verified_at,
       spa.created_at, spa.updated_at
FROM subsite_payout_accounts spa
JOIN subsites s ON s.id = spa.subsite_id
ON CONFLICT (user_id) DO NOTHING;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE user_payout_accounts TO sub2api_app;
    END IF;
END $$;
