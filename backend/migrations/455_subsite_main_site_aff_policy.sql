SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    ADD COLUMN IF NOT EXISTS main_site_aff_policy VARCHAR(32) NOT NULL DEFAULT 'keep_main_site';

DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_subsites_main_site_aff_policy'
    ) THEN
        ALTER TABLE subsites
            ADD CONSTRAINT chk_subsites_main_site_aff_policy
            CHECK (main_site_aff_policy IN ('keep_main_site', 'auto_bind_subsite')) NOT VALID;
    END IF;
END $$;

ALTER TABLE subsites
    VALIDATE CONSTRAINT chk_subsites_main_site_aff_policy;
