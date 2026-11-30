SET LOCAL lock_timeout = '5s';

ALTER TABLE batch_image_jobs
    ADD COLUMN IF NOT EXISTS team_id BIGINT NULL REFERENCES teams(id) ON DELETE SET NULL;
