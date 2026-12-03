CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_channels_main_name_unique
    ON channels (name) WHERE subsite_id IS NULL;

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_channels_subsite_name_unique
    ON channels (subsite_id, name) WHERE subsite_id IS NOT NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_channels_subsite_id
    ON channels (subsite_id) WHERE subsite_id IS NOT NULL;

DROP INDEX CONCURRENTLY IF EXISTS idx_channels_name;
