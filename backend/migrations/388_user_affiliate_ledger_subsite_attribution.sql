SET LOCAL lock_timeout = '5s';

ALTER TABLE user_affiliate_ledger
    ADD COLUMN IF NOT EXISTS platform_amount NUMERIC(20, 8) NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS subsite_owner_excess_amount NUMERIC(20, 8) NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS owner_commission_deducted NUMERIC(20, 8) NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS owner_balance_deducted NUMERIC(20, 8) NOT NULL DEFAULT 0;
