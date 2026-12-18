SET LOCAL lock_timeout = '5s';

-- Validate user_affiliates withdrawal accounting constraints with SHARE UPDATE EXCLUSIVE.
ALTER TABLE user_affiliates
    VALIDATE CONSTRAINT user_affiliates_aff_pending_withdrawal_nonneg;

ALTER TABLE user_affiliates
    VALIDATE CONSTRAINT user_affiliates_aff_total_withdrawn_nonneg;
