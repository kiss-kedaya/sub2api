SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_account_hourly_dimensions
    DROP CONSTRAINT IF EXISTS usage_account_hourly_dimensions_type_check;

ALTER TABLE usage_account_hourly_dimensions
    ADD CONSTRAINT usage_account_hourly_dimensions_type_check
    CHECK (dimension_type IN (
        'model',
        'model_upstream',
        'model_mapping',
        'inbound_endpoint',
        'upstream_endpoint',
        'endpoint_path'
    )) NOT VALID;
