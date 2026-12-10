SET LOCAL lock_timeout = '5s';

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = 'sub2api_app') THEN
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE %I.subsite_user_migration_batches TO sub2api_app', current_schema());
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE %I.subsite_user_migration_items TO sub2api_app', current_schema());
        EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE %I.subsite_user_migration_batches_id_seq TO sub2api_app', current_schema());
        EXECUTE format('GRANT USAGE, SELECT ON SEQUENCE %I.subsite_user_migration_items_id_seq TO sub2api_app', current_schema());
    END IF;
END
$$;
