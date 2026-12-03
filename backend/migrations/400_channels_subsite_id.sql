SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '10min';

ALTER TABLE channels
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL REFERENCES subsites(id) ON DELETE RESTRICT;

DROP INDEX IF EXISTS idx_channels_name;

CREATE UNIQUE INDEX IF NOT EXISTS idx_channels_main_name_unique
    ON channels (name) WHERE subsite_id IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_channels_subsite_name_unique
    ON channels (subsite_id, name) WHERE subsite_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_channels_subsite_id
    ON channels (subsite_id) WHERE subsite_id IS NOT NULL;

COMMENT ON COLUMN channels.subsite_id IS
    'Owning subsite ID for self-operated subsite channels; NULL for main-site platform channels';
