SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsite_user_invite_rates (
    subsite_id BIGINT NOT NULL REFERENCES subsites(id) ON DELETE CASCADE,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    rate_percent NUMERIC(10, 4) NOT NULL CHECK (rate_percent >= 0),
    updated_by BIGINT NULL REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (subsite_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_subsite_user_invite_rates_user
    ON subsite_user_invite_rates (user_id);
