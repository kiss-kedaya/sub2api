package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInvoiceRequestsMigrationInvariants(t *testing.T) {
	checkFile := func(name string, mustContain []string, mustNotContain []string) {
		raw, err := FS.ReadFile(name)
		require.NoError(t, err)

		normalized := strings.Join(strings.Fields(string(raw)), " ")
		lockIdx := strings.Index(normalized, "SET LOCAL lock_timeout = '5s';")
		require.NotEqual(t, -1, lockIdx, "%s must set lock_timeout", name)

		firstDDL := strings.Index(strings.ToUpper(normalized), "CREATE TABLE")
		require.NotEqual(t, -1, firstDDL, "%s must contain CREATE TABLE", name)
		require.Less(t, lockIdx, firstDDL, "%s: SET LOCAL lock_timeout must precede DDL", name)

		require.NotContains(t, strings.ToUpper(normalized), "ALTER TABLE", "%s must not alter existing hot tables", name)
		require.NotContains(t, strings.ToUpper(normalized), "CONCURRENTLY", "%s must not use CONCURRENTLY inside tx", name)

		for _, fragment := range mustContain {
			require.Contains(t, normalized, fragment, "%s missing %s", name, fragment)
		}
		for _, forbidden := range mustNotContain {
			require.NotContains(t, normalized, forbidden, "%s must not lock second hot table (%s)", name, forbidden)
		}
	}

	// 406 touches only users as an existing hot table.
	checkFile(
		"406_invoice_requests.sql",
		[]string{
			"CREATE TABLE IF NOT EXISTS invoice_requests",
			"CREATE TABLE IF NOT EXISTS invoice_webhook_events",
			"REFERENCES users(id)",
			"uq_invoice_requests_user_idempotency ON invoice_requests (user_id, idempotency_key) WHERE idempotency_key <> ''",
		},
		[]string{"REFERENCES payment_orders(id)"},
	)

	// 407 touches only payment_orders as an existing hot table.
	checkFile(
		"407_invoice_request_orders.sql",
		[]string{
			"CREATE TABLE IF NOT EXISTS invoice_request_orders",
			"REFERENCES payment_orders(id)",
			"uq_invoice_request_orders_active_order ON invoice_request_orders (payment_order_id) WHERE active = TRUE",
			"uq_invoice_request_orders_req_order ON invoice_request_orders (invoice_request_id, payment_order_id)",
		},
		[]string{"REFERENCES users(id)"},
	)

	// 408 touches only redeem_codes as an existing hot table.
	checkFile(
		"408_invoice_request_redeem_codes.sql",
		[]string{
			"CREATE TABLE IF NOT EXISTS invoice_request_redeem_codes",
			"REFERENCES invoice_requests(id) ON DELETE CASCADE",
			"REFERENCES redeem_codes(id) ON DELETE RESTRICT",
			"CHECK (item_pay_amount_cny >= 0.01)",
			"CHECK (item_credited_amount > 0)",
			"CREATE UNIQUE INDEX IF NOT EXISTS uq_invoice_request_redeem_codes_active ON invoice_request_redeem_codes (redeem_code_id) WHERE active = TRUE",
			"CREATE UNIQUE INDEX IF NOT EXISTS uq_invoice_request_redeem_codes_req_code ON invoice_request_redeem_codes (invoice_request_id, redeem_code_id)",
		},
		[]string{"REFERENCES users(id)", "REFERENCES payment_orders(id)"},
	)
}
