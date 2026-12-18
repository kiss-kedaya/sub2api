SET LOCAL lock_timeout = '5s';

-- Validate subsite_commission_ledger source_type v2 constraint with SHARE UPDATE EXCLUSIVE.
ALTER TABLE subsite_commission_ledger
    VALIDATE CONSTRAINT subsite_commission_ledger_source_type_v2_check;
