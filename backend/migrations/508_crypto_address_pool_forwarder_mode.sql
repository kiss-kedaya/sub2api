SET LOCAL lock_timeout = '5s';

-- Add optional CREATE2 minimal-proxy forwarder metadata columns to crypto_address_pool.
-- Metadata-only fast defaults on PG11+ (zero table rewrite); existing rows remain 'hd_eoa'.
ALTER TABLE crypto_address_pool
    ADD COLUMN IF NOT EXISTS address_kind TEXT NOT NULL DEFAULT 'hd_eoa',
    ADD COLUMN IF NOT EXISTS forwarder_salt TEXT,
    ADD COLUMN IF NOT EXISTS forwarder_hub TEXT,
    ADD COLUMN IF NOT EXISTS forwarder_init_code_hash TEXT;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'crypto_address_pool'::regclass
          AND conname = 'crypto_address_pool_address_kind_check'
    ) THEN
        ALTER TABLE crypto_address_pool
            ADD CONSTRAINT crypto_address_pool_address_kind_check
            CHECK (address_kind IN ('hd_eoa', 'create2_forwarder')) NOT VALID;
    END IF;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'crypto_address_pool'::regclass
          AND conname = 'crypto_address_pool_forwarder_fields_check'
    ) THEN
        ALTER TABLE crypto_address_pool
            ADD CONSTRAINT crypto_address_pool_forwarder_fields_check
            CHECK (
                (address_kind = 'hd_eoa' AND forwarder_salt IS NULL AND forwarder_hub IS NULL AND forwarder_init_code_hash IS NULL)
                OR (address_kind = 'create2_forwarder' AND chain_family = 'evm' AND forwarder_salt IS NOT NULL AND forwarder_hub IS NOT NULL AND forwarder_init_code_hash IS NOT NULL)
            ) NOT VALID;
    END IF;
END $$;
