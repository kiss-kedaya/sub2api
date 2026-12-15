SET LOCAL lock_timeout = '5s';

-- Option A: Subsite owner offline funding invite rebate ledger (balance redeem codes
-- and direct sub-user balance transfers). Additive new table with zero hot-table locks.
CREATE TABLE IF NOT EXISTS subsite_owner_funding_rebates (
    id                  BIGSERIAL PRIMARY KEY,
    subsite_id          BIGINT NOT NULL,
    owner_user_id       BIGINT NOT NULL,
    target_user_id      BIGINT NOT NULL,
    source_type         VARCHAR(32) NOT NULL CHECK (source_type IN ('redeem_code', 'sub_user_transfer')),
    source_ref_id       VARCHAR(128) NOT NULL,
    principal_amount    NUMERIC(20, 8) NOT NULL CHECK (principal_amount > 0),
    rebate_rate_percent NUMERIC(10, 4) NOT NULL CHECK (rebate_rate_percent > 0 AND rebate_rate_percent <= 100),
    rebate_amount       NUMERIC(20, 8) NOT NULL CHECK (rebate_amount > 0),
    reversed_principal  NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (reversed_principal >= 0 AND reversed_principal <= principal_amount),
    reversed_rebate     NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (reversed_rebate >= 0 AND reversed_rebate <= rebate_amount),
    affiliate_ledger_id BIGINT NULL,
    frozen_until        TIMESTAMPTZ NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_owner_funding_rebates_source
    ON subsite_owner_funding_rebates (source_type, source_ref_id);

CREATE INDEX IF NOT EXISTS idx_subsite_owner_funding_rebates_owner
    ON subsite_owner_funding_rebates (owner_user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_subsite_owner_funding_rebates_subsite_target_active
    ON subsite_owner_funding_rebates (subsite_id, target_user_id, id DESC)
    WHERE reversed_principal < principal_amount;

CREATE INDEX IF NOT EXISTS idx_subsite_owner_funding_rebates_ledger
    ON subsite_owner_funding_rebates (affiliate_ledger_id)
    WHERE affiliate_ledger_id IS NOT NULL;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subsite_owner_funding_rebates TO sub2api_app;
        GRANT USAGE, SELECT ON SEQUENCE subsite_owner_funding_rebates_id_seq TO sub2api_app;
    END IF;
END $$;
