SET LOCAL lock_timeout = '5s';

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS subsite_bound_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS subsite_pre_migration_balance NUMERIC(20,8) NOT NULL DEFAULT 0;
