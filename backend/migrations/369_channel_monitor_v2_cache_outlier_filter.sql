SET LOCAL lock_timeout = '5s';

-- Precomputed outlier-filtered cache token totals per fixed rollup bucket.
-- NULL indicates a pre-migration row (readers COALESCE to raw cache_read_tokens / total).
-- Non-NULL 0 indicates a post-migration row where every user on that model was excluded
-- as a low-cache outlier in the group bucket.
ALTER TABLE channel_monitor_v2_metrics_rollup
    ADD COLUMN IF NOT EXISTS cache_filtered_read_tokens BIGINT,
    ADD COLUMN IF NOT EXISTS cache_filtered_total_tokens BIGINT;
