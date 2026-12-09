SET LOCAL lock_timeout = '5s';

ALTER TABLE subsite_group_configs
    ADD COLUMN IF NOT EXISTS allow_image_generation BOOLEAN,
    ADD COLUMN IF NOT EXISTS image_rate_multiplier NUMERIC(12,6)
        CHECK (image_rate_multiplier IS NULL OR image_rate_multiplier > 0);
