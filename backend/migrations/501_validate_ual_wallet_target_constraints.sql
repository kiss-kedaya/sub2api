SET LOCAL lock_timeout = '5s';

-- Validate user_affiliate_ledger wallet_target constraints with SHARE UPDATE EXCLUSIVE (non-blocking).
ALTER TABLE user_affiliate_ledger
    VALIDATE CONSTRAINT user_affiliate_ledger_wallet_target_check;

ALTER TABLE user_affiliate_ledger
    VALIDATE CONSTRAINT user_affiliate_ledger_wallet_target_subsite_check;
