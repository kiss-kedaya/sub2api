-- Non-transactional (*_notx.sql): only pure DROP INDEX CONCURRENTLY IF EXISTS on channel_monitor_v2_latency_histograms_rollup.
-- Drops the legacy non-covering _v2 index after migration 473 ensures idx_cmv2_hist_rollup_global_bucket with INCLUDE (sample_count) exists.

DROP INDEX CONCURRENTLY IF EXISTS idx_cmv2_hist_rollup_global_bucket_v2;
