SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    tbl text;
    rollup_tables text[] := ARRAY[
        'usage_dashboard_hourly_dirty_buckets',
        'usage_account_daily',
        'usage_api_key_model_hourly',
        'usage_api_key_model_daily',
        'usage_account_hourly_dimensions',
        'usage_group_hourly_dimensions',
        'usage_account_model_hourly',
        'usage_account_model_daily',
        'usage_group_model_hourly',
        'usage_group_model_daily',
        'usage_api_key_hourly',
        'usage_api_key_daily',
        'usage_account_hourly',
        'usage_subsite_hourly',
        'usage_subsite_hourly_invalidations'
    ];
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'sub2api_app') THEN
        FOREACH tbl IN ARRAY rollup_tables LOOP
            IF to_regclass(format('%I.%I', current_schema(), tbl)) IS NOT NULL THEN
                EXECUTE format(
                    'GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE %I.%I TO sub2api_app',
                    current_schema(),
                    tbl
                );
            END IF;
        END LOOP;
    END IF;
END
$$;
