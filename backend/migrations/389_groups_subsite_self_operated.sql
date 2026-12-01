SET LOCAL lock_timeout = '5s';

ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE RESTRICT,
    ADD COLUMN IF NOT EXISTS self_operated_funding_mode VARCHAR(20) NULL;

ALTER TABLE groups
    DROP CONSTRAINT IF EXISTS chk_groups_self_operated_funding_mode;

ALTER TABLE groups
    ADD CONSTRAINT chk_groups_self_operated_funding_mode
    CHECK (self_operated_funding_mode IS NULL OR self_operated_funding_mode IN ('bonus_only', 'balance_only'));
