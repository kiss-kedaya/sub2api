SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_dashboard_hourly_dimension_coverage
    ADD COLUMN IF NOT EXISTS api_key_model_computed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS account_daily_computed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS account_dim_ext_computed_at TIMESTAMPTZ;
