CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_batch_image_jobs_team_id ON batch_image_jobs (team_id, created_at DESC) WHERE team_id IS NOT NULL;
