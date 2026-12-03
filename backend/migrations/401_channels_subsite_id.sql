SET LOCAL lock_timeout = '5s';

ALTER TABLE channels
    ADD COLUMN IF NOT EXISTS subsite_id BIGINT NULL;

DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'fk_channels_subsite_id'
    ) THEN
        ALTER TABLE channels
            ADD CONSTRAINT fk_channels_subsite_id
            FOREIGN KEY (subsite_id) REFERENCES subsites(id) ON DELETE RESTRICT NOT VALID;
    END IF;
END $$;

COMMENT ON COLUMN channels.subsite_id IS
    'Owning subsite ID for self-operated subsite channels; NULL for main-site platform channels';

-- Upgrade reconciliation: detach any legacy main-site channel bindings that pointed
-- to subsite self-operated groups/accounts before channels became tenant-scoped, so
-- editing an upgraded main-site channel never gets wedged by ErrSubsiteSelfOperatedIsolation.
DELETE FROM channel_groups cg
USING channels c, groups g
WHERE cg.channel_id = c.id
  AND cg.group_id = g.id
  AND c.subsite_id IS NULL
  AND g.subsite_id IS NOT NULL;

UPDATE channel_account_stats_pricing_rules r
SET
    group_ids = COALESCE((
        SELECT ARRAY_AGG(gid ORDER BY ord)
        FROM unnest(r.group_ids) WITH ORDINALITY AS t(gid, ord)
        WHERE NOT EXISTS (
            SELECT 1 FROM groups g WHERE g.id = t.gid AND g.subsite_id IS NOT NULL
        )
    ), ARRAY[]::BIGINT[]),
    account_ids = COALESCE((
        SELECT ARRAY_AGG(aid ORDER BY ord)
        FROM unnest(r.account_ids) WITH ORDINALITY AS t(aid, ord)
        WHERE NOT EXISTS (
            SELECT 1 FROM accounts a WHERE a.id = t.aid AND a.subsite_id IS NOT NULL
        )
    ), ARRAY[]::BIGINT[])
FROM channels c
WHERE r.channel_id = c.id
  AND c.subsite_id IS NULL
  AND (
      EXISTS (SELECT 1 FROM unnest(r.group_ids) gid JOIN groups g ON g.id = gid WHERE g.subsite_id IS NOT NULL)
      OR EXISTS (SELECT 1 FROM unnest(r.account_ids) aid JOIN accounts a ON a.id = aid WHERE a.subsite_id IS NOT NULL)
  );
