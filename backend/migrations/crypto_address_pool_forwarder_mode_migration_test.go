package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCryptoAddressPoolForwarderModeMigration508(t *testing.T) {
	raw, err := FS.ReadFile("508_crypto_address_pool_forwarder_mode.sql")
	require.NoError(t, err)

	sqlText := string(raw)
	trimmed := strings.TrimSpace(sqlText)
	require.True(t, strings.HasPrefix(trimmed, "SET LOCAL lock_timeout = '5s';"),
		"migration must start with SET LOCAL lock_timeout = '5s';")

	mustContain := []string{
		"ALTER TABLE crypto_address_pool",
		"ADD COLUMN IF NOT EXISTS address_kind TEXT NOT NULL DEFAULT 'hd_eoa'",
		"ADD COLUMN IF NOT EXISTS forwarder_salt TEXT",
		"ADD COLUMN IF NOT EXISTS forwarder_hub TEXT",
		"ADD COLUMN IF NOT EXISTS forwarder_init_code_hash TEXT",
		"crypto_address_pool_address_kind_check",
		"CHECK (address_kind IN ('hd_eoa', 'create2_forwarder')) NOT VALID",
		"crypto_address_pool_forwarder_fields_check",
		"address_kind = 'create2_forwarder' AND chain_family = 'evm'",
	}
	for _, needle := range mustContain {
		require.Contains(t, sqlText, needle)
	}

	lower := strings.ToLower(sqlText)
	for _, forbidden := range []string{"deposit_addresses", "sweep_records", "deposit_transactions", "concurrently", "drop table", "drop column"} {
		require.NotContains(t, lower, forbidden, "migration must only touch single hot table crypto_address_pool additively")
	}
}
