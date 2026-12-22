SET LOCAL lock_timeout = '5s';

ALTER TABLE subsite_group_configs
    ADD COLUMN IF NOT EXISTS ccs_preferred_model VARCHAR(128) NOT NULL DEFAULT '';
