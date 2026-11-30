SET LOCAL lock_timeout = '5s';
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS team_id BIGINT NULL;
