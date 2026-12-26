SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    ADD COLUMN IF NOT EXISTS show_rate_change_hints BOOLEAN NOT NULL DEFAULT TRUE;
