-- Append-only tenant-isolated record of changes to subsite_group_configs.rate_multiplier.
-- It only feeds the "rate changed" display hints on user-facing channel status and API key
-- pages for subsite viewers; billing and request routing never read it.
--
-- Rows are written by a row trigger on subsite_group_configs whenever a published
-- (OLD.enabled = TRUE AND NEW.enabled = TRUE) group's retail rate changes, so every writer
-- (single edit, batch quick setup, manual SQL) is captured in the same transaction without
-- exposing hidden/draft wholesale floor rates on first publish.
--
-- There is deliberately no foreign key: history must never block a group config edit or
-- delete, and precision matches subsite_group_configs.rate_multiplier NUMERIC(12,6).
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsite_group_rate_history (
    id         BIGSERIAL PRIMARY KEY,
    subsite_id BIGINT NOT NULL,
    group_id   BIGINT NOT NULL,
    old_rate   NUMERIC(12, 6) NOT NULL,
    new_rate   NUMERIC(12, 6) NOT NULL,
    changed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subsite_group_rate_history_subsite_group_changed
    ON subsite_group_rate_history (subsite_id, group_id, changed_at DESC);

CREATE OR REPLACE FUNCTION record_subsite_group_rate_history()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog
AS $$
BEGIN
    IF OLD.enabled IS TRUE AND NEW.enabled IS TRUE AND NEW.rate_multiplier IS DISTINCT FROM OLD.rate_multiplier THEN
        EXECUTE format(
            'INSERT INTO %I.subsite_group_rate_history (subsite_id, group_id, old_rate, new_rate) VALUES ($1, $2, $3, $4)',
            TG_TABLE_SCHEMA
        ) USING NEW.subsite_id, NEW.group_id, OLD.rate_multiplier, NEW.rate_multiplier;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_subsite_group_configs_rate_history ON subsite_group_configs;
CREATE TRIGGER trg_subsite_group_configs_rate_history
AFTER UPDATE OF rate_multiplier ON subsite_group_configs
FOR EACH ROW
WHEN (OLD.rate_multiplier IS DISTINCT FROM NEW.rate_multiplier)
EXECUTE FUNCTION record_subsite_group_rate_history();

-- Explicit grants for the non-superuser runtime role (matches 444_usage_logs_partition_helpers.sql)
-- using the active migration schema so AFTER UPDATE trigger writes never fail with permission denied.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'sub2api_app') THEN
        EXECUTE format('GRANT SELECT, INSERT ON TABLE %I.subsite_group_rate_history TO sub2api_app', current_schema());
        EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE %I.subsite_group_rate_history_id_seq TO sub2api_app', current_schema());
    END IF;
END
$$;
