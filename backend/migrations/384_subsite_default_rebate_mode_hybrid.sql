-- Change default subsite rebate_mode from 'spread_only' to 'hybrid' (consumption spread + invite rebate).
SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    ALTER COLUMN rebate_mode SET DEFAULT 'hybrid';
