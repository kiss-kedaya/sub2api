SET LOCAL lock_timeout = '5s';

-- Expand subsite_commission_ledger.source_type with 4 affiliate unified-wallet types.
-- Add v2 NOT VALID constraint FIRST, then drop legacy source_type constraints so there
-- is never an unconstrained window and no full-table scan under ACCESS EXCLUSIVE lock.
DO $$
DECLARE
    r RECORD;
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'subsite_commission_ledger'::regclass
          AND conname = 'subsite_commission_ledger_source_type_v2_check'
    ) THEN
        ALTER TABLE subsite_commission_ledger
            ADD CONSTRAINT subsite_commission_ledger_source_type_v2_check
            CHECK (source_type IN (
                'usage', 'media', 'batch_image', 'video', 'ws', 'tool',
                'refund_reversal', 'thaw', 'transfer_to_balance',
                'redeem_code_issue', 'redeem_code_revoke', 'sub_user_transfer',
                'admin_adjust',
                'invite_rebate_excess', 'invite_rebate_reversal',
                'withdrawal_request', 'withdrawal_refund',
                'main_site_invite_rebate', 'subsite_invite_rebate',
                'affiliate_wallet_merge', 'affiliate_rebate_reversal'
            )) NOT VALID;
    END IF;

    FOR r IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'subsite_commission_ledger'::regclass
          AND contype = 'c'
          AND conname <> 'subsite_commission_ledger_source_type_v2_check'
          AND pg_get_constraintdef(oid) ILIKE '%source_type%'
    LOOP
        EXECUTE format('ALTER TABLE subsite_commission_ledger DROP CONSTRAINT %I', r.conname);
    END LOOP;
END $$;
