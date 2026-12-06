SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS usage_subsite_hourly (
    bucket_start TIMESTAMPTZ NOT NULL,
    subsite_id BIGINT NOT NULL,
    total_requests BIGINT NOT NULL DEFAULT 0,
    input_tokens BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0,
    cache_creation_tokens BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens BIGINT NOT NULL DEFAULT 0,
    total_cost NUMERIC(20, 10) NOT NULL DEFAULT 0,
    actual_cost NUMERIC(20, 10) NOT NULL DEFAULT 0,
    owner_cost NUMERIC(20, 8) NOT NULL DEFAULT 0,
    total_duration_ms BIGINT NOT NULL DEFAULT 0,
    duration_count BIGINT NOT NULL DEFAULT 0,
    computed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (subsite_id, bucket_start)
);

CREATE INDEX IF NOT EXISTS idx_usage_subsite_hourly_bucket_start
    ON usage_subsite_hourly (bucket_start);
