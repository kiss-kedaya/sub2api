SET LOCAL lock_timeout = '5s';

-- Subsite-owner notes on downstream users. Stored separately from users.notes so
-- platform admin notes are never exposed to or overwritten by subsite owners, and
-- so user management/usage display can join a small tenant-scoped table.
-- Additive new table with zero hot-table locks.
CREATE TABLE IF NOT EXISTS subsite_user_notes (
    subsite_id BIGINT NOT NULL,
    user_id    BIGINT NOT NULL,
    note       TEXT NOT NULL DEFAULT '',
    updated_by BIGINT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (subsite_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_subsite_user_notes_user_id
    ON subsite_user_notes (user_id);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subsite_user_notes TO sub2api_app;
    END IF;
END $$;
