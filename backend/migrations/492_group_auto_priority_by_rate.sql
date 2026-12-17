-- 仅触碰 groups 一张热表；控制锁等待时间，避免与看板或网关并发查询死锁。
SET LOCAL lock_timeout = '5s';

ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS auto_priority_by_rate_enabled BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN groups.auto_priority_by_rate_enabled IS
    'When enabled, automatically reorders bound account priorities (1..N by lowest effective cost rate multiplier) whenever a bound account rate multiplier changes (default FALSE).';
