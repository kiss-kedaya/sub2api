SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS usage_api_key_model_hourly (
    bucket_start TIMESTAMPTZ NOT NULL,
    api_key_id BIGINT NOT NULL,
    model TEXT NOT NULL,
    user_id BIGINT NOT NULL DEFAULT 0,
    total_requests BIGINT NOT NULL DEFAULT 0,
    input_tokens BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0,
    cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens BIGINT NOT NULL DEFAULT 0,
    total_cost NUMERIC(20, 10) NOT NULL DEFAULT 0,
    actual_cost NUMERIC(20, 10) NOT NULL DEFAULT 0,
    account_cost NUMERIC(28, 16) NOT NULL DEFAULT 0,
    total_duration_ms BIGINT NOT NULL DEFAULT 0,
    duration_count BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (bucket_start, api_key_id, model)
);

CREATE INDEX IF NOT EXISTS idx_usage_api_key_model_hourly_api_key_bucket
    ON usage_api_key_model_hourly (api_key_id, bucket_start DESC);
