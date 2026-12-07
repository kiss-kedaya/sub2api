SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS usage_account_hourly_dimensions (
    bucket_start TIMESTAMPTZ NOT NULL,
    account_id BIGINT NOT NULL,
    dimension_type TEXT NOT NULL,
    dimension_key TEXT NOT NULL,
    total_requests BIGINT NOT NULL DEFAULT 0,
    input_tokens BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0,
    cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens BIGINT NOT NULL DEFAULT 0,
    total_cost NUMERIC(20, 10) NOT NULL DEFAULT 0,
    actual_cost NUMERIC(20, 10) NOT NULL DEFAULT 0,
    account_cost NUMERIC(20, 10) NOT NULL DEFAULT 0,
    computed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (account_id, bucket_start, dimension_type, dimension_key),
    CONSTRAINT usage_account_hourly_dimensions_type_check
        CHECK (dimension_type IN ('model', 'inbound_endpoint', 'upstream_endpoint'))
);

CREATE INDEX IF NOT EXISTS idx_usage_account_hourly_dimensions_bucket_start
    ON usage_account_hourly_dimensions (bucket_start);
