SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsite_offline_clawbacks (
    id               BIGSERIAL PRIMARY KEY,
    subsite_id       BIGINT NOT NULL REFERENCES subsites(id),
    user_id          BIGINT NOT NULL REFERENCES users(id),
    owner_user_id    BIGINT NOT NULL REFERENCES users(id),
    actor_user_id    BIGINT NOT NULL REFERENCES users(id),
    channel          VARCHAR(16) NOT NULL CHECK (channel IN ('bonus', 'balance')),
    idempotency_key  VARCHAR(128) NOT NULL,
    zero_out         BOOLEAN NOT NULL DEFAULT FALSE,
    requested_amount NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (requested_amount >= 0),
    amount           NUMERIC(20, 8) NOT NULL CHECK (amount > 0),
    debt_offset      NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (debt_offset >= 0),
    owner_refunded   NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (owner_refunded >= 0),
    reason           VARCHAR(500) NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_subsite_offline_clawbacks_subsite_idemp
    ON subsite_offline_clawbacks (subsite_id, idempotency_key);

CREATE INDEX IF NOT EXISTS idx_subsite_offline_clawbacks_subsite_user_channel
    ON subsite_offline_clawbacks (subsite_id, user_id, channel, created_at DESC);
