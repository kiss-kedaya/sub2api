SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_logs
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL,
    ADD COLUMN IF NOT EXISTS subsite_funding_mode VARCHAR(20) NULL,
    ADD COLUMN IF NOT EXISTS subsite_bonus_deducted NUMERIC(20, 8) NOT NULL DEFAULT 0;
