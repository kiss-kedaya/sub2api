SET LOCAL lock_timeout = '5s';

-- 385_upstream_channels_site_kind.sql
-- Add site_kind ('sub2api' | 'newapi') and optional auth_user_id (New-Api-User
-- header) to upstream_channels. Reuses password_cipher and access_token_cipher
-- for encrypted New API credentials without modifying any other table.
ALTER TABLE upstream_channels
    ADD COLUMN IF NOT EXISTS site_kind VARCHAR(20) NOT NULL DEFAULT 'sub2api' CHECK (site_kind IN ('sub2api', 'newapi')),
    ADD COLUMN IF NOT EXISTS auth_user_id BIGINT NULL CHECK (auth_user_id IS NULL OR auth_user_id > 0);
