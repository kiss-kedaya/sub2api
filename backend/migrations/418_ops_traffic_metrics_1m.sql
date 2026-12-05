SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS ops_traffic_metrics_1m (
    scope                             SMALLINT NOT NULL CHECK (scope IN (0, 1, 2)),
    bucket_start                      TIMESTAMPTZ NOT NULL,
    platform                          VARCHAR(32) NOT NULL DEFAULT '',
    group_id                          BIGINT NOT NULL DEFAULT 0,

    success_count                     BIGINT NOT NULL DEFAULT 0,
    metered_requests                  BIGINT NOT NULL DEFAULT 0,
    zero_cost_requests                BIGINT NOT NULL DEFAULT 0,
    token_consumed                    BIGINT NOT NULL DEFAULT 0,
    actual_cost_sum                   NUMERIC(20, 10) NOT NULL DEFAULT 0,

    error_count_total                 BIGINT NOT NULL DEFAULT 0,
    business_limited_count            BIGINT NOT NULL DEFAULT 0,
    error_count_sla                   BIGINT NOT NULL DEFAULT 0,
    upstream_error_count_excl_429_529 BIGINT NOT NULL DEFAULT 0,
    upstream_429_count                BIGINT NOT NULL DEFAULT 0,
    upstream_529_count                BIGINT NOT NULL DEFAULT 0,
    upstream_5xx_count                BIGINT NOT NULL DEFAULT 0,
    gateway_5xx_count                 BIGINT NOT NULL DEFAULT 0,
    account_switch_count              BIGINT NOT NULL DEFAULT 0,

    duration_sample_count             BIGINT NOT NULL DEFAULT 0,
    duration_sum_ms                   BIGINT NOT NULL DEFAULT 0,
    duration_max_ms                   INT,
    duration_hist                     BIGINT[] NOT NULL DEFAULT '{}',

    ttft_sample_count                 BIGINT NOT NULL DEFAULT 0,
    ttft_sum_ms                       BIGINT NOT NULL DEFAULT 0,
    ttft_max_ms                       INT,
    ttft_hist                         BIGINT[] NOT NULL DEFAULT '{}',

    computed_at                       TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (scope, bucket_start, platform, group_id)
);

CREATE INDEX IF NOT EXISTS idx_ops_traffic_metrics_1m_platform_bucket
    ON ops_traffic_metrics_1m (platform, bucket_start DESC)
    WHERE scope = 1;

CREATE INDEX IF NOT EXISTS idx_ops_traffic_metrics_1m_group_bucket
    ON ops_traffic_metrics_1m (group_id, bucket_start DESC)
    WHERE scope = 2;

CREATE INDEX IF NOT EXISTS idx_ops_traffic_metrics_1m_bucket_start
    ON ops_traffic_metrics_1m (bucket_start);
