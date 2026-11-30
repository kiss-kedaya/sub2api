CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_logs_team_created ON usage_logs (team_id, created_at DESC) WHERE team_id IS NOT NULL;
