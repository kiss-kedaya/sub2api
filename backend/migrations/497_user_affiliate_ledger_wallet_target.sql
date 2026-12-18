SET LOCAL lock_timeout = '5s';

-- Track settlement wallet target separately from invitee subsite_id attribution.
-- wallet_subsite_id intentionally omits inline FK to avoid locking subsites.
ALTER TABLE user_affiliate_ledger
    ADD COLUMN IF NOT EXISTS wallet_target VARCHAR(16) NOT NULL DEFAULT 'affiliate',
    ADD COLUMN IF NOT EXISTS wallet_subsite_id BIGINT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'user_affiliate_ledger'::regclass
          AND conname = 'user_affiliate_ledger_wallet_target_check'
    ) THEN
        ALTER TABLE user_affiliate_ledger
            ADD CONSTRAINT user_affiliate_ledger_wallet_target_check
            CHECK (wallet_target IN ('affiliate', 'subsite')) NOT VALID;
    END IF;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'user_affiliate_ledger'::regclass
          AND conname = 'user_affiliate_ledger_wallet_target_subsite_check'
    ) THEN
        ALTER TABLE user_affiliate_ledger
            ADD CONSTRAINT user_affiliate_ledger_wallet_target_subsite_check
            CHECK (
                (wallet_target = 'affiliate' AND wallet_subsite_id IS NULL)
                OR (wallet_target = 'subsite' AND wallet_subsite_id IS NOT NULL AND wallet_subsite_id > 0)
            ) NOT VALID;
    END IF;
END $$;
