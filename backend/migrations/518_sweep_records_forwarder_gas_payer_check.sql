SET LOCAL lock_timeout = '5s';

-- Mode 3 CREATE2 forwarder sweeps are funded directly by the gas-only operator EOA
-- without a separate Mode 1 gas top-up transaction: gas_raw_tx/gas_nonce/gas_tx_hash/gas_amount
-- stay empty while gas_payer records the operator address alongside sweep_raw_tx so nonce and
-- in-flight fee hydration remain accurate across restarts.
ALTER TABLE sweep_records DROP CONSTRAINT IF EXISTS sweep_job_payload_check;
ALTER TABLE sweep_records ADD CONSTRAINT sweep_job_payload_check CHECK
    (job_version = 0 OR (
      ((gas_raw_tx = '' AND gas_nonce = '' AND gas_tx_hash = '' AND gas_amount = ''
        AND NOT gas_confirmed AND (gas_payer = '' OR sweep_raw_tx <> ''))
       OR (gas_raw_tx <> '' AND gas_tx_hash <> '' AND gas_nonce ~ '^[0-9]+$'
           AND gas_payer <> '' AND gas_amount ~ '^[1-9][0-9]*$'))
      AND ((sweep_raw_tx = '' AND sweep_nonce = '' AND sweep_tx_hash = '')
       OR (sweep_raw_tx <> '' AND sweep_tx_hash <> '' AND sweep_nonce ~ '^[0-9]+$'))
      AND (status IN ('manual_review', 'failed')
       OR (status = 'planned' AND gas_raw_tx = '' AND sweep_raw_tx = '')
       OR (status = 'gas_pending' AND gas_raw_tx <> '' AND NOT gas_confirmed AND sweep_raw_tx = '')
       OR (status = 'gas_confirmed' AND gas_confirmed AND gas_raw_tx <> '' AND sweep_raw_tx = '')
       OR (status IN ('sweep_pending', 'swept') AND sweep_raw_tx <> '')))) NOT VALID;
ALTER TABLE sweep_records VALIDATE CONSTRAINT sweep_job_payload_check;
