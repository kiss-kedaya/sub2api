-- User personal webhook notification channels (Feishu robot, WeCom robot).
-- Webhook URLs and optional signing secrets are encrypted at rest by the
-- application layer (SecretEncryptor); plaintext never reaches storage.
-- No inline FK against the hot users table so deployment acquires zero locks on users.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS user_notification_channels (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL,
    channel_type VARCHAR(32) NOT NULL,
    webhook_url_encrypted TEXT NOT NULL DEFAULT '',
    secret_encrypted TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_user_notification_channels_user_channel UNIQUE (user_id, channel_type),
    CONSTRAINT chk_user_notification_channels_type CHECK (channel_type IN ('feishu', 'wecom'))
);

CREATE INDEX IF NOT EXISTS idx_user_notification_channels_user_enabled
    ON user_notification_channels (user_id)
    WHERE enabled = TRUE;
