SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsite_disable_reclaims (
    id                   BIGSERIAL PRIMARY KEY,
    subsite_id           BIGINT NOT NULL REFERENCES subsites(id),
    user_id              BIGINT NOT NULL REFERENCES users(id),
    owner_user_id        BIGINT NOT NULL REFERENCES users(id),
    actor_user_id        BIGINT NOT NULL REFERENCES users(id),
    idempotency_key      VARCHAR(128) NOT NULL,
    reclaim_mode         VARCHAR(32) NOT NULL CHECK (reclaim_mode IN ('owner_funded', 'all_available')),
    reason               VARCHAR(500) NOT NULL,
    balance_deducted     NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (balance_deducted >= 0),
    before_balance       NUMERIC(20, 8) NOT NULL DEFAULT 0,
    after_balance        NUMERIC(20, 8) NOT NULL DEFAULT 0,
    bonus_deducted       NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (bonus_deducted >= 0),
    before_bonus_balance NUMERIC(20, 8) NOT NULL DEFAULT 0,
    after_bonus_balance  NUMERIC(20, 8) NOT NULL DEFAULT 0,
    debt_offset          NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (debt_offset >= 0),
    owner_refunded       NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (owner_refunded >= 0),
    forfeited_amount     NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (forfeited_amount >= 0),
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_disable_reclaims_subsite_idemp
    ON subsite_disable_reclaims (subsite_id, idempotency_key);
