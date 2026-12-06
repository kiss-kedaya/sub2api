SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    ADD COLUMN IF NOT EXISTS show_self_operated_monitor BOOLEAN NOT NULL DEFAULT TRUE;
