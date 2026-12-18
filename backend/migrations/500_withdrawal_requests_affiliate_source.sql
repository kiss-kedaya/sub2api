SET LOCAL lock_timeout = '5s';

-- Generalize subsite_withdrawal_requests to support both subsite and main-site affiliate
-- withdrawals with a single monotonic id/request_no sequence and zero table rewrite.
ALTER TABLE subsite_withdrawal_requests
    ADD COLUMN IF NOT EXISTS source_type VARCHAR(16) NOT NULL DEFAULT 'subsite',
    ALTER COLUMN subsite_id DROP NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'subsite_withdrawal_requests'::regclass
          AND conname = 'subsite_withdrawal_requests_source_type_check'
    ) THEN
        ALTER TABLE subsite_withdrawal_requests
            ADD CONSTRAINT subsite_withdrawal_requests_source_type_check
            CHECK (source_type IN ('subsite', 'affiliate')) NOT VALID;
    END IF;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'subsite_withdrawal_requests'::regclass
          AND conname = 'subsite_withdrawal_requests_source_subsite_check'
    ) THEN
        ALTER TABLE subsite_withdrawal_requests
            ADD CONSTRAINT subsite_withdrawal_requests_source_subsite_check
            CHECK (
                (source_type = 'subsite' AND subsite_id IS NOT NULL)
                OR (source_type = 'affiliate' AND subsite_id IS NULL)
            ) NOT VALID;
    END IF;
END $$;
