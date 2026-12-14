-- Non-transactional (*_notx.sql): only pure CREATE INDEX CONCURRENTLY IF NOT EXISTS on billing_balance_settlements.
-- Extends the personal unsettled partial index predicate to cover status IN (0, 1, 2, 3) AND user_id > 0
-- so personal unsettled settlement queries match the partial index instead of falling back to Parallel Seq Scan.

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_billing_balance_settlements_user_unsettled_v2
    ON billing_balance_settlements (user_id)
    WHERE status IN (0, 1, 2, 3) AND user_id > 0;
