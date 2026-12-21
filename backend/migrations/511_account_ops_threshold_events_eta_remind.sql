SET LOCAL lock_timeout = '5s';

ALTER TABLE account_ops_threshold_events
  DROP CONSTRAINT IF EXISTS account_ops_threshold_events_kind_check,
  ADD CONSTRAINT account_ops_threshold_events_kind_check
    CHECK (kind IN ('balance_threshold', 'quota_threshold', 'balance_eta'));

ALTER TABLE account_ops_threshold_events
  DROP CONSTRAINT IF EXISTS account_ops_threshold_events_phase_check,
  ADD CONSTRAINT account_ops_threshold_events_phase_check
    CHECK (phase IN ('alert', 'recovery', 'remind'));
