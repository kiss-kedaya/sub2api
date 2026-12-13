-- Non-transactional (*_notx.sql): only pure CREATE INDEX CONCURRENTLY IF NOT EXISTS on channel_monitor_v2_latency_histograms_rollup.
-- Slim partial btree replacement for idx_cmv2_hist_rollup_user_bucket (from 424) without the 6-column INCLUDE payload
-- so 1m/5m/1h rollup writes avoid duplicating TEXT columns while preserving fast GetUsers lookup (WHERE user_id > 0).

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cmv2_hist_rollup_user_bucket_slim
    ON channel_monitor_v2_latency_histograms_rollup (bucket_seconds, user_id, bucket_start)
    WHERE user_id > 0;
