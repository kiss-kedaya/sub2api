SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsite_security_configs (
    subsite_id BIGINT PRIMARY KEY REFERENCES subsites(id) ON DELETE CASCADE,

    captcha_provider VARCHAR(24) NOT NULL DEFAULT 'disabled'
        CHECK (captcha_provider IN ('disabled', 'turnstile', 'tencent', 'aliyun')),
    captcha_public_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    captcha_secrets_enc TEXT NOT NULL DEFAULT '',

    oauth_configs_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    oauth_secrets_enc TEXT NOT NULL DEFAULT '',

    smtp_mode VARCHAR(24) NOT NULL DEFAULT 'inherit_platform'
        CHECK (smtp_mode IN ('inherit_platform', 'custom', 'disabled')),
    smtp_host VARCHAR(255) NOT NULL DEFAULT '',
    smtp_port INTEGER NOT NULL DEFAULT 587 CHECK (smtp_port BETWEEN 1 AND 65535),
    smtp_username VARCHAR(255) NOT NULL DEFAULT '',
    smtp_from_email VARCHAR(255) NOT NULL DEFAULT '',
    smtp_from_name VARCHAR(120) NOT NULL DEFAULT '',
    smtp_use_tls BOOLEAN NOT NULL DEFAULT TRUE,
    smtp_password_enc TEXT NOT NULL DEFAULT '',

    admin_disabled_captcha BOOLEAN NOT NULL DEFAULT FALSE,
    admin_disabled_oauth BOOLEAN NOT NULL DEFAULT FALSE,
    admin_disabled_smtp BOOLEAN NOT NULL DEFAULT FALSE,
    admin_reset_reason VARCHAR(500) NOT NULL DEFAULT '',
    admin_updated_by BIGINT NULL REFERENCES users(id) ON DELETE SET NULL,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
