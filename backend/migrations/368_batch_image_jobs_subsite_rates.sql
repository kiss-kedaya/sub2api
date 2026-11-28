-- 冻结批量生图任务提交时刻的分站底价倍率与分润资格，避免异步结算期改价套利或独立生图倍率误发分润（单表 batch_image_jobs）。
SET LOCAL lock_timeout = '5s';

ALTER TABLE batch_image_jobs
    ADD COLUMN IF NOT EXISTS subsite_floor_rate NUMERIC(12,6) NULL;

ALTER TABLE batch_image_jobs
    ADD COLUMN IF NOT EXISTS subsite_spread_eligible BOOLEAN NULL;
