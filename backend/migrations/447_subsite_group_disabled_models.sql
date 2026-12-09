SET LOCAL lock_timeout = '5s';

ALTER TABLE subsite_group_configs
    ADD COLUMN IF NOT EXISTS disabled_models JSONB NOT NULL DEFAULT '[]'::jsonb;
