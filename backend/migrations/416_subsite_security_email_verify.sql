SET LOCAL lock_timeout = '5s';

-- Subsites keep registration email verification disabled by default (isolated from
-- main-site settings.email_verify_enabled). Owners may opt in per-subsite after
-- configuring custom Cloudflare Email Service / SMTP or inheriting platform mail.
ALTER TABLE subsite_security_configs
    ADD COLUMN IF NOT EXISTS email_verify_enabled BOOLEAN NOT NULL DEFAULT FALSE;
