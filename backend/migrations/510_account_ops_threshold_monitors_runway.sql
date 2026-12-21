SET LOCAL lock_timeout = '5s';

ALTER TABLE account_ops_threshold_monitors
  ADD COLUMN IF NOT EXISTS last_alert_sent_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS repeat_count INT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS eta_state JSONB NOT NULL DEFAULT '{}'::jsonb;
