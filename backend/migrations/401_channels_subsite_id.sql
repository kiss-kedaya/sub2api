SET LOCAL lock_timeout = '5s';

ALTER TABLE channels
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL;

DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'fk_channels_subsite_id'
    ) THEN
        ALTER TABLE channels
            ADD CONSTRAINT fk_channels_subsite_id
            FOREIGN KEY (subsite_id) REFERENCES subsites(id) ON DELETE RESTRICT NOT VALID;
    END IF;
END $$;

COMMENT ON COLUMN channels.subsite_id IS
    'Owning subsite ID for self-operated subsite channels; NULL for main-site platform channels';
