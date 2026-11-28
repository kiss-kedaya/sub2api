-- 分组开放分销白名单与 L0 平台分销底价倍率（单表 groups）。
SET LOCAL lock_timeout = '5s';

ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS subsite_distributable BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS subsite_min_rate_multiplier NUMERIC(12,6) NULL
        CHECK (subsite_min_rate_multiplier IS NULL OR subsite_min_rate_multiplier > 0);
