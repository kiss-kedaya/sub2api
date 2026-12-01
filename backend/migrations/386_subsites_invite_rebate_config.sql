SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    ADD COLUMN IF NOT EXISTS invite_rebate_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN IF NOT EXISTS invite_rebate_rate_percent NUMERIC(10, 4) NULL;

UPDATE subsites
SET invite_rebate_enabled = FALSE
WHERE rebate_mode <> 'hybrid';

ALTER TABLE subsites
    DROP CONSTRAINT IF EXISTS chk_subsites_invite_rebate_rate_percent;

ALTER TABLE subsites
    ADD CONSTRAINT chk_subsites_invite_rebate_rate_percent
    CHECK (invite_rebate_rate_percent IS NULL OR invite_rebate_rate_percent >= 0);
