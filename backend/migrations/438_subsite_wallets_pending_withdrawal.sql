SET LOCAL lock_timeout = '5s';

ALTER TABLE subsite_wallets
    ADD COLUMN IF NOT EXISTS pending_withdrawal NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (pending_withdrawal >= 0);
