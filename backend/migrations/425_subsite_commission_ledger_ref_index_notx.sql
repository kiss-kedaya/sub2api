CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_subsite_commission_ledger_subsite_ref
    ON subsite_commission_ledger (subsite_id, source_ref_id, id ASC)
    INCLUDE (platform_cost)
    WHERE source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool');
