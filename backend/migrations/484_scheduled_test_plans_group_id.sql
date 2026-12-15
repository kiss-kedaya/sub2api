SET LOCAL lock_timeout = '5s';

ALTER TABLE scheduled_test_plans
    ADD COLUMN IF NOT EXISTS group_id BIGINT REFERENCES groups(id) ON DELETE SET NULL;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE scheduled_test_plans TO sub2api_app;
    END IF;
END $$;
