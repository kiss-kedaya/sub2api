SET LOCAL lock_timeout = '5s';

ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS disabled_by_scope VARCHAR(32) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS disabled_by_subsite_id BIGINT,
    ADD COLUMN IF NOT EXISTS disable_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS disabled_at TIMESTAMPTZ;
