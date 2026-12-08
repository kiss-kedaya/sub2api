SET LOCAL lock_timeout = '5s';

ALTER TABLE subsite_group_configs
    ADD COLUMN IF NOT EXISTS hide_description BOOLEAN NOT NULL DEFAULT FALSE;
