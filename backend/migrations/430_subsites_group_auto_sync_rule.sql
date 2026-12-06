SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    ADD COLUMN IF NOT EXISTS group_auto_sync_rule JSONB NOT NULL DEFAULT '{}'::jsonb;
