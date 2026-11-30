-- 非事务执行（*_notx.sql）：仅含纯 CREATE INDEX CONCURRENTLY IF NOT EXISTS，不阻塞热表写入。
-- 仅服务于按 team_id 查询未结算行（GetTeamEffectiveBalance / WithdrawFromTeamAtomic / LoadLiveTeamBalanceInitializationSnapshot）。
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_billing_balance_settlements_team_unsettled
    ON billing_balance_settlements (team_id)
    WHERE status IN (0, 1, 2, 3) AND team_id IS NOT NULL;
