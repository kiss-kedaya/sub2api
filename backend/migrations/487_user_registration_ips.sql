SET LOCAL lock_timeout = '5s';

-- Track client IP keys for self-registered users so administrators can enforce
-- configurable per-IP registration limits without locking or altering users.
CREATE TABLE IF NOT EXISTS user_registration_ips (
    id BIGSERIAL PRIMARY KEY,
    ip_key VARCHAR(64) NOT NULL,
    raw_ip VARCHAR(64) NOT NULL DEFAULT '',
    user_id BIGINT NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_user_registration_ips_ip_created
    ON user_registration_ips (ip_key, created_at DESC);
