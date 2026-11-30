SET LOCAL lock_timeout = '5s';

ALTER TABLE batch_image_jobs
    ADD COLUMN IF NOT EXISTS team_id BIGINT NULL REFERENCES teams(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_batch_image_jobs_team_id
    ON batch_image_jobs (team_id)
    WHERE team_id IS NOT NULL;
