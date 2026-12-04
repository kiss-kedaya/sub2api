SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS invoice_request_redeem_codes (
    id                   BIGSERIAL PRIMARY KEY,
    invoice_request_id   BIGINT NOT NULL REFERENCES invoice_requests(id) ON DELETE CASCADE,
    redeem_code_id       BIGINT NOT NULL REFERENCES redeem_codes(id) ON DELETE RESTRICT,
    user_id              BIGINT NOT NULL,
    code_display         VARCHAR(64) NOT NULL DEFAULT '',
    redeem_type          VARCHAR(32) NOT NULL,
    item_pay_amount_cny  NUMERIC(20, 2) NOT NULL CHECK (item_pay_amount_cny >= 0.01),
    item_credited_amount NUMERIC(20, 8) NOT NULL CHECK (item_credited_amount > 0),
    active               BOOLEAN NOT NULL DEFAULT TRUE,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_invoice_request_redeem_codes_active
    ON invoice_request_redeem_codes (redeem_code_id)
    WHERE active = TRUE;

CREATE UNIQUE INDEX IF NOT EXISTS uq_invoice_request_redeem_codes_req_code
    ON invoice_request_redeem_codes (invoice_request_id, redeem_code_id);

CREATE INDEX IF NOT EXISTS idx_invoice_request_redeem_codes_request_id
    ON invoice_request_redeem_codes (invoice_request_id);

CREATE INDEX IF NOT EXISTS idx_invoice_request_redeem_codes_user_active
    ON invoice_request_redeem_codes (user_id, redeem_code_id)
    WHERE active = TRUE;
