SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_dashboard_hourly_dimension_coverage
    ADD COLUMN IF NOT EXISTS subsite_snapshot TEXT;
