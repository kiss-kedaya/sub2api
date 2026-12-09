-- 上游已受理（存在 upstream_request_id）但最终零输出的用量行记为 request_type=7，
-- 与 Claude 违规拒答（type=6）和客户端断开（未受理 / clientDisconnect）区分；
-- 成本已发生，照常计费，只打类型标记。
-- 不放宽约束的话，这类用量行写库会被 usage_logs_request_type_check 拒绝（整条用量丢失）。
-- NOT VALID：usage_logs 是大表，不做全表校验；存量行本来就都在 0..6 内，只约束新写入的行。
-- DROP/ADD CONSTRAINT 需要 usage_logs 的 ACCESS EXCLUSIVE 锁，拿锁期间会让这张表上的新查询全部排队。
-- 限定最长等 5 秒：拿不到就让整个迁移失败回滚（发版在换二进制之前中止，线上实例不受影响），再重试。
SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_logs
    DROP CONSTRAINT IF EXISTS usage_logs_request_type_check;

ALTER TABLE usage_logs
    ADD CONSTRAINT usage_logs_request_type_check
    CHECK (request_type >= 0 AND request_type <= 7) NOT VALID;
