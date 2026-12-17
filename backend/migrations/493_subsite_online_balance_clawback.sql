SET LOCAL lock_timeout = '5s';

-- Option B: Super-admin-only per-subsite switch allowing subsite owners to claw back
-- uninvoiced, non-refunded online balance recharges paid on their own subsite.
-- Small table (<500 rows); PostgreSQL 11+ ADD COLUMN with constant DEFAULT is metadata-only.
ALTER TABLE subsites
    ADD COLUMN IF NOT EXISTS allow_online_balance_clawback BOOLEAN NOT NULL DEFAULT FALSE;

-- Per-order / per-deposit online clawback audit ledger enforcing:
--   1) Online refund cap reduction (prevents double refund via payment gateway after clawback)
--   2) Exact Tier 1a vs Tier 1b separation in owner_net_funded accounting
--   3) Proportional invite rebate reversal auditability
CREATE TABLE IF NOT EXISTS subsite_online_order_clawbacks (
    id              BIGSERIAL PRIMARY KEY,
    subsite_id      BIGINT NOT NULL,
    clawback_id     BIGINT NOT NULL REFERENCES subsite_offline_clawbacks(id) ON DELETE CASCADE,
    user_id         BIGINT NOT NULL,
    source_type     VARCHAR(32) NOT NULL CHECK (source_type IN ('payment_order', 'crypto_deposit')),
    source_id       BIGINT NOT NULL,
    amount          NUMERIC(20, 8) NOT NULL CHECK (amount > 0),
    rebate_reversed NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (rebate_reversed >= 0),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subsite_online_order_clawbacks_source
    ON subsite_online_order_clawbacks (source_type, source_id);

CREATE INDEX IF NOT EXISTS idx_subsite_online_order_clawbacks_subsite_user
    ON subsite_online_order_clawbacks (subsite_id, user_id);

CREATE INDEX IF NOT EXISTS idx_subsite_online_order_clawbacks_clawback_id
    ON subsite_online_order_clawbacks (clawback_id);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subsite_online_order_clawbacks TO sub2api_app;
        GRANT USAGE, SELECT ON SEQUENCE subsite_online_order_clawbacks_id_seq TO sub2api_app;
    END IF;
END $$;
