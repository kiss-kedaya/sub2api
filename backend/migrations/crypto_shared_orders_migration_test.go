package migrations

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// hasAlterTableStmt lexically scans SQL while skipping line comments (--),
// nested block comments (/* ... */), string literals ('...', E'...', $tag$...$tag$),
// and double-quoted identifiers ("...") to detect adjacent ALTER TABLE keywords.
func hasAlterTableStmt(sqlText string) bool {
	n := len(sqlText)
	i := 0
	prevAlter := false

	for i < n {
		ch := sqlText[i]
		// Whitespace separates tokens without resetting keyword sequence.
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f' || ch == '\v' {
			i++
			continue
		}
		// Line comment: -- ... \n (does not reset keyword sequence).
		if ch == '-' && i+1 < n && sqlText[i+1] == '-' {
			i += 2
			for i < n && sqlText[i] != '\n' && sqlText[i] != '\r' {
				i++
			}
			continue
		}
		// Block comment: /* ... */ with PostgreSQL nesting (does not reset keyword sequence).
		if ch == '/' && i+1 < n && sqlText[i+1] == '*' {
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if sqlText[i] == '/' && i+1 < n && sqlText[i+1] == '*' {
					depth++
					i += 2
				} else if sqlText[i] == '*' && i+1 < n && sqlText[i+1] == '/' {
					depth--
					i += 2
				} else {
					i++
				}
			}
			continue
		}
		// Single-quoted string literal (including PostgreSQL E'...' escape strings).
		if ch == '\'' || ((ch == 'E' || ch == 'e') && i+1 < n && sqlText[i+1] == '\'') {
			escaped := ch == 'E' || ch == 'e'
			if escaped {
				i += 2
			} else {
				i++
			}
			for i < n {
				if escaped && sqlText[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if sqlText[i] == '\'' {
					if i+1 < n && sqlText[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			prevAlter = false
			continue
		}
		// Dollar-quoted string literal ($tag$...$tag$).
		if ch == '$' {
			if tag, ok := dollarQuoteTag(sqlText, i); ok {
				i += len(tag)
				if end := strings.Index(sqlText[i:], tag); end >= 0 {
					i += end + len(tag)
				} else {
					i = n
				}
				prevAlter = false
				continue
			}
		}
		// Double-quoted identifier ("...").
		if ch == '"' {
			i++
			for i < n {
				if sqlText[i] == '"' {
					if i+1 < n && sqlText[i+1] == '"' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			prevAlter = false
			continue
		}
		// Unquoted SQL keyword/identifier.
		if isSQLIdentStart(ch) {
			start := i
			i++
			for i < n && (isSQLIdentCont(sqlText[i]) || sqlText[i] == '$') {
				i++
			}
			word := sqlText[start:i]
			if prevAlter && strings.EqualFold(word, "TABLE") {
				return true
			}
			prevAlter = strings.EqualFold(word, "ALTER")
			continue
		}
		// Any other punctuation/operator/digit breaks the ALTER + TABLE pair.
		prevAlter = false
		i++
	}
	return false
}

func TestCryptoSharedOrdersMigration415(t *testing.T) {
	raw, err := os.ReadFile("415_crypto_shared_orders.sql")
	require.NoError(t, err)

	sqlText := string(raw)
	lines := strings.Split(strings.ReplaceAll(sqlText, "\r\n", "\n"), "\n")
	require.NotEmpty(t, lines)
	require.Equal(t, "SET LOCAL lock_timeout = '5s';", strings.TrimSpace(lines[0]),
		"first line must enforce 5s lock_timeout")

	require.False(t, hasAlterTableStmt(sqlText), "migration 415 must be purely additive with zero ALTER on existing hot tables")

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

func TestHasAlterTableStmtDetectsMultilineTokens(t *testing.T) {
	require.True(t, hasAlterTableStmt("ALTER TABLE users ADD COLUMN x INT;"))
	require.True(t, hasAlterTableStmt("alter\n\tTABLE deposit_transactions ADD COLUMN x INT;"))
	require.True(t, hasAlterTableStmt("ALTER /* note */ TABLE users ADD COLUMN x INT;"))
	require.True(t, hasAlterTableStmt("ALTER -- inline comment\nTABLE users ADD COLUMN x INT;"))
	require.False(t, hasAlterTableStmt("CREATE TABLE IF NOT EXISTS crypto_shared_orders (id BIGSERIAL);"))
	require.False(t, hasAlterTableStmt("/* multi-line block comment:\n   ALTER TABLE users ADD COLUMN x INT;\n   /* nested ALTER TABLE foo */\n*/\nCREATE TABLE IF NOT EXISTS crypto_shared_orders (id BIGSERIAL);"))
	require.False(t, hasAlterTableStmt("-- ALTER TABLE users\nINSERT INTO notes(body) VALUES ('ALTER TABLE users');"))
	require.False(t, hasAlterTableStmt("SELECT $$ALTER TABLE users$$;"))
}
