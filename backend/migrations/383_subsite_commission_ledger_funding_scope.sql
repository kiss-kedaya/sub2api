SET LOCAL lock_timeout = '5s';
-- 为 subsite_commission_ledger 增加资金来源维度（personal / team），使个人充值订单退款
-- 仅汇总与回冲个人钱包出资产生的分站差价佣金，绝不误冲团队钱包出资产生的佣金。
-- 团队功能随本版本首次上线，存量分站佣金行均为个人钱包消费，DEFAULT 'personal' 即精确归类既有行。
ALTER TABLE subsite_commission_ledger
    ADD COLUMN IF NOT EXISTS funding_scope VARCHAR(16) NOT NULL DEFAULT 'personal';
