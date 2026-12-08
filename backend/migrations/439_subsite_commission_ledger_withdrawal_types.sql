SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    r RECORD;
BEGIN
    FOR r IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'subsite_commission_ledger'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) ILIKE '%source_type%'
    LOOP
        EXECUTE format('ALTER TABLE subsite_commission_ledger DROP CONSTRAINT %I', r.conname);
    END LOOP;
END $$;

ALTER TABLE subsite_commission_ledger
    ADD CONSTRAINT subsite_commission_ledger_source_type_check
    CHECK (source_type IN (
        'usage', 'media', 'batch_image', 'video', 'ws', 'tool',
        'refund_reversal', 'thaw', 'transfer_to_balance',
        'redeem_code_issue', 'redeem_code_revoke', 'sub_user_transfer',
        'admin_adjust',
        'invite_rebate_excess', 'invite_rebate_reversal',
        'withdrawal_request', 'withdrawal_refund'
    ));
