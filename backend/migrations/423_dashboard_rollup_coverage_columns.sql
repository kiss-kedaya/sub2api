SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_dashboard_hourly_dimension_coverage
    ADD COLUMN IF NOT EXISTS api_key_computed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS account_computed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS subsite_computed_at TIMESTAMPTZ;
