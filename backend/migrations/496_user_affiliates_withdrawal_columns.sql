SET LOCAL lock_timeout = '5s';

-- Add affiliate withdrawal accounting columns to user_affiliates (metadata-only on PG11+).
ALTER TABLE user_affiliates
    ADD COLUMN IF NOT EXISTS aff_pending_withdrawal NUMERIC(20, 8) NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS aff_total_withdrawn NUMERIC(20, 8) NOT NULL DEFAULT 0;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'user_affiliates'::regclass
          AND conname = 'user_affiliates_aff_pending_withdrawal_nonneg'
    ) THEN
        ALTER TABLE user_affiliates
            ADD CONSTRAINT user_affiliates_aff_pending_withdrawal_nonneg
            CHECK (aff_pending_withdrawal >= 0) NOT VALID;
    END IF;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'user_affiliates'::regclass
          AND conname = 'user_affiliates_aff_total_withdrawn_nonneg'
    ) THEN
        ALTER TABLE user_affiliates
            ADD CONSTRAINT user_affiliates_aff_total_withdrawn_nonneg
            CHECK (aff_total_withdrawn >= 0) NOT VALID;
    END IF;
END $$;
