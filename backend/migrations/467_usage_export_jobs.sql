SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS usage_export_jobs (
    id BIGSERIAL PRIMARY KEY,
    scope VARCHAR(16) NOT NULL,
    actor_user_id BIGINT NOT NULL,
    subsite_id BIGINT,
    format VARCHAR(8) NOT NULL,
    locale VARCHAR(16) NOT NULL DEFAULT 'zh',
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    filters_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    total_rows BIGINT NOT NULL DEFAULT 0,
    processed_rows BIGINT NOT NULL DEFAULT 0,
    truncated BOOLEAN NOT NULL DEFAULT FALSE,
    file_name VARCHAR(255) NOT NULL DEFAULT '',
    content_type VARCHAR(128) NOT NULL DEFAULT '',
    file_size_bytes BIGINT NOT NULL DEFAULT 0,
    error_message TEXT,
    worker_id VARCHAR(64),
    heartbeat_at TIMESTAMPTZ,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_usage_export_jobs_scope CHECK (scope IN ('user', 'admin')),
    CONSTRAINT chk_usage_export_jobs_format CHECK (format IN ('csv', 'xlsx')),
    CONSTRAINT chk_usage_export_jobs_status CHECK (status IN ('pending', 'running', 'completed', 'failed', 'canceled', 'expired'))
);

CREATE INDEX IF NOT EXISTS idx_usage_export_jobs_actor_scope_created
    ON usage_export_jobs (scope, actor_user_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_usage_export_jobs_pending
    ON usage_export_jobs (created_at ASC, id ASC)
    WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS idx_usage_export_jobs_running_heartbeat
    ON usage_export_jobs (heartbeat_at ASC)
    WHERE status = 'running';

CREATE INDEX IF NOT EXISTS idx_usage_export_jobs_expires
    ON usage_export_jobs (expires_at ASC)
    WHERE status = 'completed' AND expires_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS usage_export_job_files (
    job_id BIGINT PRIMARY KEY REFERENCES usage_export_jobs(id) ON DELETE CASCADE,
    compressed BOOLEAN NOT NULL DEFAULT FALSE,
    raw_size_bytes BIGINT NOT NULL DEFAULT 0,
    sha256 VARCHAR(64) NOT NULL DEFAULT '',
    data BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'sub2api_app') THEN
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE %I.usage_export_jobs TO sub2api_app', current_schema());
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE %I.usage_export_job_files TO sub2api_app', current_schema());
        EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE %I.usage_export_jobs_id_seq TO sub2api_app', current_schema());
    END IF;
END
$$;
