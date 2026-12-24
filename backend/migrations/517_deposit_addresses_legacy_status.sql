-- Allow 'legacy' status on deposit_addresses so retired Mode 1 (hd_eoa)
-- addresses remain scanned and auto-credited after a user is seamlessly
-- upgraded to a Mode 3 (create2_forwarder) EVM address, while keeping
-- admin-'disabled' addresses non-creditable.
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    constraint_name text;
BEGIN
    FOR constraint_name IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'deposit_addresses'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) ILIKE '%status%'
    LOOP
        EXECUTE format('ALTER TABLE deposit_addresses DROP CONSTRAINT IF EXISTS %I', constraint_name);
    END LOOP;
END $$;

ALTER TABLE deposit_addresses
    ADD CONSTRAINT deposit_addresses_status_check
    CHECK (status = ANY (ARRAY['active'::text, 'legacy'::text, 'disabled'::text]));
