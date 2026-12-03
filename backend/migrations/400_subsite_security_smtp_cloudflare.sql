SET LOCAL lock_timeout = '5s';

ALTER TABLE subsite_security_configs
    ADD COLUMN IF NOT EXISTS smtp_provider VARCHAR(24) NOT NULL DEFAULT 'smtp',
    ADD COLUMN IF NOT EXISTS smtp_cloudflare_account_id VARCHAR(64) NOT NULL DEFAULT '';
