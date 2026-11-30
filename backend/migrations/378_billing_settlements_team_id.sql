SET LOCAL lock_timeout = '5s';
ALTER TABLE billing_balance_settlements ADD COLUMN IF NOT EXISTS team_id BIGINT NULL;
