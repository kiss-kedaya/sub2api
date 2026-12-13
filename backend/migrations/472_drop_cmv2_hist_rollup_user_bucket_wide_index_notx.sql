-- Non-transactional (*_notx.sql): only pure DROP INDEX CONCURRENTLY IF EXISTS on channel_monitor_v2_latency_histograms_rollup.
-- Drops the wide INCLUDE covering index idx_cmv2_hist_rollup_user_bucket (from 424) after migration 471 builds
-- the slim partial index idx_cmv2_hist_rollup_user_bucket_slim.

DROP INDEX CONCURRENTLY IF EXISTS idx_cmv2_hist_rollup_user_bucket;
