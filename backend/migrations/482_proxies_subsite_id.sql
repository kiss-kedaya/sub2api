SET LOCAL lock_timeout = '5s';

ALTER TABLE proxies
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT REFERENCES subsites(id) ON DELETE RESTRICT;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE proxies TO sub2api_app;
        GRANT USAGE, SELECT ON SEQUENCE proxies_id_seq TO sub2api_app;
    END IF;
END $$;
