-- Drop obsolete max_markup_ratio CHECK (1.0..20.0) constraint on subsites.
-- Billing no longer caps subsite markup ratio (uncapped subsite pricing invariant);
-- the column is retained for backward compatibility with existing API schemas.
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    constraint_name text;
BEGIN
    FOR constraint_name IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'subsites'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) ILIKE '%max_markup_ratio%'
    LOOP
        EXECUTE format('ALTER TABLE subsites DROP CONSTRAINT IF EXISTS %I', constraint_name);
    END LOOP;
END $$;
