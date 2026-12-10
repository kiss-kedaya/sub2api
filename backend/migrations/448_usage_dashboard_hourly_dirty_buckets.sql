SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS usage_dashboard_hourly_dirty_buckets (
    bucket_start TIMESTAMPTZ PRIMARY KEY,
    dirty_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    reason TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_usage_dashboard_hourly_dirty_buckets_dirty_at
    ON usage_dashboard_hourly_dirty_buckets (dirty_at ASC);
