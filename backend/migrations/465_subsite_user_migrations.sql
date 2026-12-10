SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsite_user_migration_batches (
    id BIGSERIAL PRIMARY KEY,
    subsite_id BIGINT NOT NULL REFERENCES subsites(id),
    owner_user_id BIGINT NOT NULL REFERENCES users(id),
    actor_user_id BIGINT NOT NULL REFERENCES users(id),
    source_type VARCHAR(32) NOT NULL DEFAULT 'inviter_direct',
    status VARCHAR(32) NOT NULL DEFAULT 'completed',
    options_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    matched_count INTEGER NOT NULL DEFAULT 0,
    migrated_count INTEGER NOT NULL DEFAULT 0,
    skipped_count INTEGER NOT NULL DEFAULT 0,
    rolled_back_count INTEGER NOT NULL DEFAULT 0,
    idempotency_key VARCHAR(128) NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    rolled_back_at TIMESTAMPTZ,
    rolled_back_by BIGINT,
    CONSTRAINT uq_subsite_user_migration_batches_idem UNIQUE (subsite_id, idempotency_key)
);

CREATE INDEX IF NOT EXISTS idx_subsite_user_migration_batches_subsite_created
    ON subsite_user_migration_batches (subsite_id, created_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS subsite_user_migration_items (
    id BIGSERIAL PRIMARY KEY,
    batch_id BIGINT NOT NULL REFERENCES subsite_user_migration_batches(id) ON DELETE CASCADE,
    subsite_id BIGINT NOT NULL REFERENCES subsites(id),
    user_id BIGINT NOT NULL REFERENCES users(id),
    status VARCHAR(32) NOT NULL,
    skip_reason VARCHAR(64) NOT NULL DEFAULT '',
    pre_balance_snapshot NUMERIC(20,8) NOT NULL DEFAULT 0,
    pre_total_recharged_snapshot NUMERIC(20,8) NOT NULL DEFAULT 0,
    pre_user_group_rates_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    applied_subsite_group_rates_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    incompatible_keys_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    migrated_at TIMESTAMPTZ,
    rolled_back_at TIMESTAMPTZ,
    CONSTRAINT uq_subsite_user_migration_items_batch_user UNIQUE (batch_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_subsite_user_migration_items_batch_status
    ON subsite_user_migration_items (batch_id, status, id ASC);

CREATE INDEX IF NOT EXISTS idx_subsite_user_migration_items_user_id
    ON subsite_user_migration_items (user_id, id DESC);
