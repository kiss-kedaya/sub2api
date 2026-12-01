SET LOCAL lock_timeout = '5s';

ALTER TABLE media_billing_jobs
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL,
    ADD COLUMN IF NOT EXISTS subsite_self_operated BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS subsite_funding_mode VARCHAR(20) NULL;
