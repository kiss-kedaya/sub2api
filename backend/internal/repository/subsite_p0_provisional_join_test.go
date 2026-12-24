//go:build unit

package repository

import (
	"context"
	"database/sql"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func newProvisionalJoinSQLiteDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`
		CREATE TABLE media_billing_jobs (user_id INTEGER, api_key_id INTEGER, status TEXT);
		CREATE TABLE api_keys (id INTEGER, team_id INTEGER);
		CREATE TABLE gemini_cached_contents (user_id INTEGER, api_key_id INTEGER, deleted_at TEXT, charge_intent TEXT, mutation_token TEXT, billing_ready BOOLEAN);
		CREATE TABLE batch_image_jobs (user_id INTEGER, team_id INTEGER, status TEXT);
		CREATE TABLE deposit_transactions (order_id INTEGER, chain TEXT, to_address TEXT, provisional BOOLEAN, status TEXT, revoked_at TEXT);
		CREATE TABLE payment_orders (id INTEGER, user_id INTEGER);
		CREATE TABLE deposit_addresses (user_id INTEGER, chain TEXT, address TEXT);
	`)
	require.NoError(t, err)
	return db
}

func TestProvisionalDepositGuardMatchesFamilyAndAddressCase(t *testing.T) {
	ctx := context.Background()
	const (
		evmChecksum = "0xAbCdEf0123456789aBcDeF0123456789AbCdEf01"
		evmLower    = "0xabcdef0123456789abcdef0123456789abcdef01"
		otherEvm    = "0x1111111111111111111111111111111111111111"
		solExact    = "7xKXtg2CW87d97TXJSDpbD5jBkheTqA83TZRuJosgAsU"
		solWrong    = "7xkxtg2cw87d97txjsdpbd5jbkhetqa83tzrujosgasu"
	)
	cases := []struct {
		name         string
		addressChain string
		address      string
		depositChain string
		toAddress    string
		wantErr      bool
	}{
		{"EVM checksummed deposit_addresses matches lowercase ledger to_address", "evm", evmChecksum, "bsc", evmLower, true},
		{"EVM legacy per-chain deposit_addresses row still matches", "bsc", evmChecksum, "bsc", evmLower, true},
		{"EVM different address does not match", "evm", evmChecksum, "bsc", otherEvm, false},
		{"Solana exact-case matches", "solana", solExact, "solana", solExact, true},
		{"Solana wrong case does not match", "solana", solExact, "solana", solWrong, false},
		{"Solana deposit must not match an EVM deposit_addresses row", "evm", solExact, "solana", solExact, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newProvisionalJoinSQLiteDB(t)
			_, err := db.Exec(`INSERT INTO deposit_addresses (user_id, chain, address) VALUES (?, ?, ?)`,
				101, tc.addressChain, tc.address)
			require.NoError(t, err)
			_, err = db.Exec(`INSERT INTO deposit_transactions (order_id, chain, to_address, provisional, status, revoked_at)
				VALUES (NULL, ?, ?, TRUE, 'credited', NULL)`, tc.depositChain, tc.toAddress)
			require.NoError(t, err)
			err = ensureNoUnsettledPersonalAsyncOrProvisionalTx(ctx, db, 101)
			if tc.wantErr {
				require.ErrorIs(t, err, service.ErrSubsiteProvisionalDepositPending)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
