-- Append-only tenant-isolated record of subsite group publish/hide (enabled) transitions.
-- It only feeds the owner console's "上架/下架记录" list; billing and request routing never read it.
--
-- Rows are written by a row trigger on subsite_group_configs so every writer (single edit,
-- batch quick setup, auto-sync, manual SQL) is captured in the same transaction. Inserting a
-- published row records a listing, deleting a published row records a delisting, and updating
-- enabled records the transition. Hidden drafts (enabled = FALSE) never appear in history
-- until they are published.
--
-- There is deliberately no foreign key: history must never block a group config edit or
-- delete.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS subsite_group_toggle_history (
    id          BIGSERIAL PRIMARY KEY,
    subsite_id  BIGINT NOT NULL,
    group_id    BIGINT NOT NULL,
    old_enabled BOOLEAN NOT NULL,
    new_enabled BOOLEAN NOT NULL,
    changed_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subsite_group_toggle_history_subsite_changed
    ON subsite_group_toggle_history (subsite_id, changed_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS idx_subsite_group_toggle_history_subsite_group
    ON subsite_group_toggle_history (subsite_id, group_id, changed_at DESC);

CREATE OR REPLACE FUNCTION record_subsite_group_toggle_history()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog
AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.enabled IS TRUE THEN
            EXECUTE format(
                'INSERT INTO %I.subsite_group_toggle_history (subsite_id, group_id, old_enabled, new_enabled) VALUES ($1, $2, FALSE, TRUE)',
                TG_TABLE_SCHEMA
            ) USING NEW.subsite_id, NEW.group_id;
        END IF;
        RETURN NEW;
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.enabled IS TRUE THEN
            EXECUTE format(
                'INSERT INTO %I.subsite_group_toggle_history (subsite_id, group_id, old_enabled, new_enabled) VALUES ($1, $2, TRUE, FALSE)',
                TG_TABLE_SCHEMA
            ) USING OLD.subsite_id, OLD.group_id;
        END IF;
        RETURN OLD;
    ELSE
        IF OLD.enabled IS DISTINCT FROM NEW.enabled THEN
            EXECUTE format(
                'INSERT INTO %I.subsite_group_toggle_history (subsite_id, group_id, old_enabled, new_enabled) VALUES ($1, $2, $3, $4)',
                TG_TABLE_SCHEMA
            ) USING NEW.subsite_id, NEW.group_id, COALESCE(OLD.enabled, FALSE), COALESCE(NEW.enabled, FALSE);
        END IF;
        RETURN NEW;
    END IF;
END;
$$;

DROP TRIGGER IF EXISTS trg_subsite_group_configs_toggle_history ON subsite_group_configs;
CREATE TRIGGER trg_subsite_group_configs_toggle_history
AFTER INSERT OR UPDATE OF enabled OR DELETE ON subsite_group_configs
FOR EACH ROW
EXECUTE FUNCTION record_subsite_group_toggle_history();

-- Explicit grants for the non-superuser runtime role (matches 446_subsite_group_rate_history.sql)
-- using the active migration schema so trigger writes never fail with permission denied.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'sub2api_app') THEN
        EXECUTE format('GRANT SELECT, INSERT ON TABLE %I.subsite_group_toggle_history TO sub2api_app', current_schema());
        EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE %I.subsite_group_toggle_history_id_seq TO sub2api_app', current_schema());
    END IF;
END
$$;
