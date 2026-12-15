SET LOCAL lock_timeout = '5s';

ALTER TABLE subsite_domains
    ADD COLUMN IF NOT EXISTS domain_type VARCHAR(24) NOT NULL DEFAULT 'custom'
        CHECK (domain_type IN ('custom', 'wildcard')),
    ADD COLUMN IF NOT EXISTS wildcard_base_domain VARCHAR(253) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS wildcard_prefix VARCHAR(63) NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_subsite_domains_subsite_type_status
    ON subsite_domains (subsite_id, domain_type, status);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subsite_domains TO sub2api_app;
        GRANT USAGE, SELECT ON SEQUENCE subsite_domains_id_seq TO sub2api_app;
    END IF;
END $$;
