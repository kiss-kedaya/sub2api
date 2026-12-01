SET LOCAL lock_timeout = '5s';

ALTER TABLE batch_image_jobs
    ADD COLUMN IF NOT EXISTS group_id BIGINT NULL,
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL,
    ADD COLUMN IF NOT EXISTS subsite_self_operated BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS subsite_funding_mode VARCHAR(20) NULL,
    ADD COLUMN IF NOT EXISTS subsite_effective_rate NUMERIC(12, 6) NULL;
