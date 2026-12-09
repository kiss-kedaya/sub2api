SET LOCAL lock_timeout = '5s';

ALTER TABLE subsite_group_configs
    ADD COLUMN IF NOT EXISTS allow_image_generation BOOLEAN,
    ADD COLUMN IF NOT EXISTS image_rate_multiplier NUMERIC(12,6);

DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_subsite_group_configs_image_rate_positive'
    ) THEN
        ALTER TABLE subsite_group_configs
            ADD CONSTRAINT chk_subsite_group_configs_image_rate_positive
            CHECK (image_rate_multiplier IS NULL OR image_rate_multiplier > 0) NOT VALID;
    END IF;
END $$;

ALTER TABLE subsite_group_configs
    VALIDATE CONSTRAINT chk_subsite_group_configs_image_rate_positive;
