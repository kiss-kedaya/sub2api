SET LOCAL lock_timeout = '5s';

ALTER TABLE scheduled_test_plans
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT REFERENCES subsites(id) ON DELETE CASCADE;

UPDATE scheduled_test_plans p
SET subsite_id = a.subsite_id
FROM accounts a
WHERE p.account_id = a.id
  AND a.subsite_id IS NOT NULL
  AND p.subsite_id IS NULL;

WITH ranked AS (
    SELECT id,
           ROW_NUMBER() OVER (
               PARTITION BY account_id
               ORDER BY enabled DESC, id DESC
           ) AS rn
    FROM scheduled_test_plans
    WHERE subsite_id IS NOT NULL
      AND quality_check_enabled = TRUE
)
UPDATE scheduled_test_plans p
SET quality_check_enabled = FALSE,
    enabled = FALSE
FROM ranked r
WHERE p.id = r.id
  AND r.rn > 1;

CREATE TABLE IF NOT EXISTS subsite_scheduled_test_audit_gates (
    subsite_id      BIGINT PRIMARY KEY REFERENCES subsites(id) ON DELETE CASCADE,
    next_allowed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'sub2api_app') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE subsite_scheduled_test_audit_gates TO sub2api_app;
    END IF;
END $$;
