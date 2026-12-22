SET LOCAL lock_timeout = '5s';

-- Subsite features are now opt-in (default false) on fresh installations.
-- Preserve existing deployments that already run non-closed subsites or
-- explicitly enabled self-service subsite applications so upgrades never
-- unexpectedly disable live subsites.
INSERT INTO settings (key, value, updated_at)
SELECT 'subsite_enabled', 'true', NOW()
WHERE NOT EXISTS (SELECT 1 FROM settings WHERE key = 'subsite_enabled')
  AND (
    EXISTS (SELECT 1 FROM subsites WHERE status <> 'closed' LIMIT 1)
    OR EXISTS (
      SELECT 1 FROM settings
      WHERE key = 'subsite_self_apply_enabled'
        AND trim(value) <> ''
        AND lower(trim(value)) NOT IN ('false', '0', 'no', 'off', 'disabled')
    )
  )
ON CONFLICT (key) DO NOTHING;
