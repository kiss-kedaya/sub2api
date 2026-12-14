-- Non-transactional (*_notx.sql): only pure CREATE INDEX CONCURRENTLY IF NOT EXISTS on media_billing_jobs.
-- Covers ListRecoveryMediaBillingJobs (status IN ('creating', 'reconciliation')) so empty recovery polls use an index instead of Seq Scan.

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_media_billing_jobs_recovery_available_at
    ON media_billing_jobs (available_at, created_at)
    WHERE status IN ('creating', 'reconciliation');
