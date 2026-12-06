SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    ADD COLUMN IF NOT EXISTS usage_ranking_public_enabled BOOLEAN NOT NULL DEFAULT FALSE;
