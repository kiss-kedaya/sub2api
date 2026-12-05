package migrations

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCryptoSharedOrdersMigration415(t *testing.T) {
	raw, err := os.ReadFile("415_crypto_shared_orders.sql")
	require.NoError(t, err)

	sqlText := string(raw)
	lines := strings.Split(strings.ReplaceAll(sqlText, "\r\n", "\n"), "\n")
	require.NotEmpty(t, lines)
	require.Equal(t, "SET LOCAL lock_timeout = '5s';", strings.TrimSpace(lines[0]),
		"first line must enforce 5s lock_timeout")

	upper := strings.ToUpper(sqlText)
	require.NotContains(t, upper, "ALTER TABLE", "migration 415 must be purely additive with zero ALTER on existing hot tables")

	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS crypto_shared_orders",
		"uq_crypto_shared_orders_order_no",
		"uq_crypto_shared_orders_active_slot",
		"uq_crypto_shared_orders_tx_log",
		"idx_crypto_shared_orders_user_created",
		"idx_crypto_shared_orders_user_active",
		"idx_crypto_shared_orders_status_expires",
		"idx_crypto_shared_orders_slot_cooldown",
		"INCLUDE (payable_raw_units)",
		"idx_crypto_shared_orders_chain_expires",
		"INCLUDE (receive_address, token_contract, cooldown_until)",
		"CHECK (status IN ('pending', 'confirming', 'paid', 'expired', 'cancelled'))",
	} {
		require.Contains(t, sqlText, want)
	}
}
