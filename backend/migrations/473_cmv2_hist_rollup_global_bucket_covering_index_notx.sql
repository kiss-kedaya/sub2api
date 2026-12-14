-- Non-transactional (*_notx.sql): only pure CREATE INDEX CONCURRENTLY IF NOT EXISTS on channel_monitor_v2_latency_histograms_rollup.
-- Ensures the global (user_id = 0) histogram rollup partial index includes sample_count for Index-Only Scans
-- (idempotent no-op when migration 355 is already intact, and repairs nodes where _v2 dropped INCLUDE).

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cmv2_hist_rollup_global_bucket
    ON channel_monitor_v2_latency_histograms_rollup (bucket_seconds, bucket_start, platform, group_id, model, metric, upper_bound_ms)
    INCLUDE (sample_count)
    WHERE user_id = 0;
