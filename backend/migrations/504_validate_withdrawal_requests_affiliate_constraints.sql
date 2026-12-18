SET LOCAL lock_timeout = '5s';

-- Validate subsite_withdrawal_requests affiliate source constraints with SHARE UPDATE EXCLUSIVE.
ALTER TABLE subsite_withdrawal_requests
    VALIDATE CONSTRAINT subsite_withdrawal_requests_source_type_check;

ALTER TABLE subsite_withdrawal_requests
    VALIDATE CONSTRAINT subsite_withdrawal_requests_source_subsite_check;
