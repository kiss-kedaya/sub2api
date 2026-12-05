SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS crypto_shared_orders (
    id                     BIGSERIAL PRIMARY KEY,
    order_no               TEXT NOT NULL,
    user_id                BIGINT NOT NULL,
    subsite_id             BIGINT,
    chain                  TEXT NOT NULL,
    token_symbol           TEXT NOT NULL,
    token_contract         TEXT NOT NULL,
    token_decimals         INT NOT NULL,
    receive_address        TEXT NOT NULL,
    base_amount            NUMERIC(38,18) NOT NULL,
    payable_amount         NUMERIC(38,18) NOT NULL,
    payable_raw_units      NUMERIC(78,0) NOT NULL,
    credit_rate            NUMERIC(20,8) NOT NULL,
    credit_base_rate       NUMERIC(20,8) NOT NULL,
    credit_bonus_percent   NUMERIC(10,4) NOT NULL DEFAULT 0,
    credit_rate_source     TEXT NOT NULL DEFAULT 'custom',
    credit_rate_at         TIMESTAMPTZ NOT NULL,
    expected_credit        NUMERIC(20,6) NOT NULL,
    status                 TEXT NOT NULL DEFAULT 'pending',
    tx_hash                TEXT NOT NULL DEFAULT '',
    log_index              INT NOT NULL DEFAULT -1,
    from_address           TEXT NOT NULL DEFAULT '',
    block_number           BIGINT NOT NULL DEFAULT 0,
    block_hash             TEXT NOT NULL DEFAULT '',
    block_timestamp        TIMESTAMPTZ,
    confirmations          INT NOT NULL DEFAULT 0,
    required_confirmations INT NOT NULL DEFAULT 0,
    payment_order_id       BIGINT,
    deposit_tx_id          BIGINT,
    manual_confirmed_by    BIGINT,
    manual_confirm_note    TEXT NOT NULL DEFAULT '',
    expires_at             TIMESTAMPTZ NOT NULL,
    cooldown_until         TIMESTAMPTZ NOT NULL,
    cancelled_at           TIMESTAMPTZ,
    paid_at                TIMESTAMPTZ,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT crypto_shared_orders_status_check
        CHECK (status IN ('pending', 'confirming', 'paid', 'expired', 'cancelled'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_crypto_shared_orders_order_no
    ON crypto_shared_orders (order_no);

CREATE UNIQUE INDEX IF NOT EXISTS uq_crypto_shared_orders_active_slot
    ON crypto_shared_orders (chain, lower(receive_address), lower(token_contract), payable_raw_units)
    WHERE status IN ('pending', 'confirming');

CREATE UNIQUE INDEX IF NOT EXISTS uq_crypto_shared_orders_tx_log
    ON crypto_shared_orders (chain, lower(tx_hash), log_index)
    WHERE tx_hash <> '' AND log_index >= 0;

CREATE INDEX IF NOT EXISTS idx_crypto_shared_orders_user_created
    ON crypto_shared_orders (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_crypto_shared_orders_user_active
    ON crypto_shared_orders (user_id, created_at DESC)
    WHERE status IN ('pending', 'confirming');

CREATE INDEX IF NOT EXISTS idx_crypto_shared_orders_status_expires
    ON crypto_shared_orders (status, expires_at)
    WHERE status IN ('pending', 'confirming');

CREATE INDEX IF NOT EXISTS idx_crypto_shared_orders_slot_cooldown
    ON crypto_shared_orders (chain, lower(receive_address), lower(token_contract), cooldown_until DESC)
    INCLUDE (payable_raw_units);

CREATE INDEX IF NOT EXISTS idx_crypto_shared_orders_chain_expires
    ON crypto_shared_orders (chain, expires_at DESC)
    INCLUDE (receive_address, token_contract, cooldown_until);
