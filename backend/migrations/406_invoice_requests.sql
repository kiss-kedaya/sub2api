SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS invoice_requests (
    id                    BIGSERIAL PRIMARY KEY,
    invoice_no            VARCHAR(64) NOT NULL UNIQUE,
    user_id               BIGINT NOT NULL REFERENCES users(id),
    user_email            VARCHAR(255) NOT NULL DEFAULT '',
    idempotency_key       VARCHAR(128) NOT NULL DEFAULT '',
    status                VARCHAR(32) NOT NULL CHECK (status IN (
        'PENDING_REVIEW', 'SUBMITTING', 'QUEUED', 'UNKNOWN', 'PENDING', 'COMPLETED', 'REJECTED', 'CANCELLED'
    )),
    upstream_invoice_id   VARCHAR(128) NOT NULL DEFAULT '',
    upstream_status       VARCHAR(32) NOT NULL DEFAULT '',
    red_flush_status      VARCHAR(32) NOT NULL DEFAULT 'NONE',
    downloadable          BOOLEAN NOT NULL DEFAULT FALSE,
    upstream_refunded     BOOLEAN NOT NULL DEFAULT FALSE,
    order_count           INT NOT NULL CHECK (order_count > 0),
    invoice_amount_cny    NUMERIC(20, 2) NOT NULL CHECK (invoice_amount_cny >= 0.01),
    credited_amount_total NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (credited_amount_total >= 0),
    upstream_fee_rate     NUMERIC(10, 4) NOT NULL DEFAULT 0 CHECK (upstream_fee_rate >= 0),
    surcharge_fee_rate    NUMERIC(10, 4) NOT NULL DEFAULT 1 CHECK (surcharge_fee_rate >= 0),
    user_fee_rate         NUMERIC(10, 4) NOT NULL DEFAULT 0 CHECK (user_fee_rate >= 0),
    cny_to_balance_rate   NUMERIC(20, 8) NOT NULL DEFAULT 1 CHECK (cny_to_balance_rate > 0),
    fee_amount_cny        NUMERIC(20, 2) NOT NULL DEFAULT 0 CHECK (fee_amount_cny >= 0),
    fee_balance_amount    NUMERIC(20, 8) NOT NULL DEFAULT 0 CHECK (fee_balance_amount >= 0),
    upstream_charge_cny   NUMERIC(20, 2) NOT NULL DEFAULT 0 CHECK (upstream_charge_cny >= 0),
    fee_deducted          BOOLEAN NOT NULL DEFAULT FALSE,
    fee_refunded          BOOLEAN NOT NULL DEFAULT FALSE,
    fee_refunded_at       TIMESTAMPTZ,
    fee_refund_reason     VARCHAR(500) NOT NULL DEFAULT '',
    buyer_name            VARCHAR(255) NOT NULL,
    buyer_tax_id          VARCHAR(64) NOT NULL DEFAULT '',
    category              VARCHAR(16) NOT NULL DEFAULT 'normal' CHECK (category IN ('normal', 'special')),
    seller                VARCHAR(32) NOT NULL DEFAULT 'default',
    tax_rate              VARCHAR(16) NOT NULL DEFAULT 'EXEMPT',
    item_name             VARCHAR(255) NOT NULL,
    specification         VARCHAR(255) NOT NULL DEFAULT '',
    unit                  VARCHAR(64) NOT NULL DEFAULT '',
    remark                VARCHAR(500) NOT NULL DEFAULT '',
    reviewed_by           BIGINT,
    reviewed_at           TIMESTAMPTZ,
    reject_reason         VARCHAR(500) NOT NULL DEFAULT '',
    submitted_at          TIMESTAMPTZ,
    completed_at          TIMESTAMPTZ,
    last_error            TEXT NOT NULL DEFAULT '',
    last_synced_at        TIMESTAMPTZ,
    last_webhook_sequence BIGINT NOT NULL DEFAULT 0,
    upstream_snapshot     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_invoice_requests_user_idempotency
    ON invoice_requests (user_id, idempotency_key)
    WHERE idempotency_key <> '';

CREATE INDEX IF NOT EXISTS idx_invoice_requests_user_created
    ON invoice_requests (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_invoice_requests_status_created
    ON invoice_requests (status, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_invoice_requests_upstream_id
    ON invoice_requests (upstream_invoice_id)
    WHERE upstream_invoice_id <> '';

CREATE TABLE IF NOT EXISTS invoice_webhook_events (
    event_id    VARCHAR(128) PRIMARY KEY,
    event_type  VARCHAR(64) NOT NULL,
    sequence    BIGINT NOT NULL DEFAULT 0,
    invoice_no  VARCHAR(64) NOT NULL DEFAULT '',
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_invoice_webhook_events_invoice_no
    ON invoice_webhook_events (invoice_no, received_at DESC);
