-- Non-transactional (*_notx.sql): only pure DROP INDEX CONCURRENTLY IF EXISTS on billing_balance_settlements.
-- Drops superseded idx_billing_balance_settlements_user_unsettled after migration 475 creates _v2 covering status IN (0, 1, 2, 3).

DROP INDEX CONCURRENTLY IF EXISTS idx_billing_balance_settlements_user_unsettled;
