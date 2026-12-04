SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS invoice_request_orders (
    id                    BIGSERIAL PRIMARY KEY,
    invoice_request_id    BIGINT NOT NULL REFERENCES invoice_requests(id) ON DELETE CASCADE,
    payment_order_id      BIGINT NOT NULL REFERENCES payment_orders(id),
    user_id               BIGINT NOT NULL,
    order_out_trade_no    VARCHAR(64) NOT NULL DEFAULT '',
    order_type            VARCHAR(20) NOT NULL DEFAULT 'balance',
    order_pay_amount_cny  NUMERIC(20, 2) NOT NULL CHECK (order_pay_amount_cny >= 0.01),
    order_credited_amount NUMERIC(20, 8) NOT NULL DEFAULT 0,
    active                BOOLEAN NOT NULL DEFAULT TRUE,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_invoice_request_orders_active_order
    ON invoice_request_orders (payment_order_id)
    WHERE active = TRUE;

CREATE UNIQUE INDEX IF NOT EXISTS uq_invoice_request_orders_req_order
    ON invoice_request_orders (invoice_request_id, payment_order_id);

CREATE INDEX IF NOT EXISTS idx_invoice_request_orders_req
    ON invoice_request_orders (invoice_request_id);

CREATE INDEX IF NOT EXISTS idx_invoice_request_orders_user_active
    ON invoice_request_orders (user_id, payment_order_id)
    WHERE active = TRUE;
