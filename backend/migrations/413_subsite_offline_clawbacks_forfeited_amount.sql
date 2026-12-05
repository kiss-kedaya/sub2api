SET LOCAL lock_timeout = '5s';

ALTER TABLE subsite_offline_clawbacks
    ADD COLUMN IF NOT EXISTS forfeited_amount NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (forfeited_amount >= 0);
