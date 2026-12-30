//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_SoftDeleteSubsiteUserAtomic(t *testing.T) {
	ctx := context.Background()

	allFalseRow := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{
			"owns_subsite", "has_debt", "has_pending_settlement", "has_bonus_wallet",
			"has_bonus_ledger", "has_payment_orders", "has_crypto_deposits", "has_redeem_codes",
			"has_usage_logs", "has_subscriptions", "has_teams", "has_commission_records",
			"has_clawback_records", "has_affiliate_records", "has_withdrawals", "has_invoices",
		}).AddRow(false, false, false, false, false, false, false, false, false, false, false, false, false, false, false, false)
	}

	t.Run("happy path acquires advisory lock + FOR UPDATE, verifies all zero invariants, tombstones api_keys, cleans auth identities, and soft-deletes user", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteUserDeleteAdvisoryLockSQL)).
			WithArgs(int64(7), int64(301)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)FROM users\s+WHERE id = \$1\s+AND subsite_id = \$2\s+AND deleted_at IS NULL\s+FOR UPDATE`).
			WithArgs(int64(301), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "email", "role", "balance", "frozen_balance", "total_recharged", "subsite_id",
			}).AddRow(int64(301), "zombie@sub.test", service.RoleUser, "0.00000000", "0.00000000", "0.00000000", int64(7)))
		mock.ExpectQuery(`(?s)EXISTS \(SELECT 1 FROM subsites WHERE owner_user_id = \$2 LIMIT 1\).*EXISTS \(SELECT 1 FROM invoice_requests WHERE user_id = \$2 LIMIT 1\)`).
			WithArgs(int64(7), int64(301)).
			WillReturnRows(allFalseRow())
		mock.ExpectQuery(`(?s)SELECT id, COALESCE\(key_hash, ''\), COALESCE\(key, ''\)\s+FROM api_keys\s+WHERE user_id = \$1 AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(301)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "key_hash", "key"}).
				AddRow(int64(901), "hash-901", "").
				AddRow(int64(902), "hash-902", ""))
		mock.ExpectExec(`(?s)UPDATE api_keys\s+SET key = NULL, key_hash = NULL, deleted_at = \$1, updated_at = \$1\s+WHERE id = ANY\(\$2\) AND deleted_at IS NULL`).
			WithArgs(sqlmock.AnyArg(), pq.Array([]int64{901, 902})).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`DELETE FROM api_key_hashes WHERE api_key_id = ANY\(\$1\)`).
			WithArgs(pq.Array([]int64{901, 902})).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`DELETE FROM api_key_secrets WHERE api_key_id = ANY\(\$1\)`).
			WithArgs(pq.Array([]int64{901, 902})).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT id FROM auth_identities WHERE user_id = \$1 ORDER BY id ASC`).
			WithArgs(int64(301)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(`UPDATE users SET deleted_at = \$1, updated_at = \$2 WHERE id = \$3 AND deleted_at IS NULL`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(301)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.SoftDeleteSubsiteUserAtomic(ctx, 7, 10, 301)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, int64(301), res.UserID)
		require.Equal(t, "zombie@sub.test", res.Email)
		require.Equal(t, 2, res.RevokedKeysCount)
		require.Equal(t, []string{"hash-901", "hash-902"}, res.RevokedKeyHashes)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects user with balance, frozen_balance, payment_orders, usage_logs, or invoices with structured reasons and rolls back", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteUserDeleteAdvisoryLockSQL)).
			WithArgs(int64(7), int64(302)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)FROM users\s+WHERE id = \$1\s+AND subsite_id = \$2\s+AND deleted_at IS NULL\s+FOR UPDATE`).
			WithArgs(int64(302), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "email", "role", "balance", "frozen_balance", "total_recharged", "subsite_id",
			}).AddRow(int64(302), "active@sub.test", service.RoleUser, "1.50000000", "0.25000000", "10.00000000", int64(7)))
		mock.ExpectQuery(`(?s)EXISTS \(SELECT 1 FROM subsites WHERE owner_user_id = \$2 LIMIT 1\)`).
			WithArgs(int64(7), int64(302)).
			WillReturnRows(sqlmock.NewRows([]string{
				"owns_subsite", "has_debt", "has_pending_settlement", "has_bonus_wallet",
				"has_bonus_ledger", "has_payment_orders", "has_crypto_deposits", "has_redeem_codes",
				"has_usage_logs", "has_subscriptions", "has_teams", "has_commission_records",
				"has_clawback_records", "has_affiliate_records", "has_withdrawals", "has_invoices",
			}).AddRow(false, false, false, false, true, true, false, false, true, false, false, false, false, false, false, true))
		mock.ExpectRollback()

		_, err = repo.SoftDeleteSubsiteUserAtomic(ctx, 7, 10, 302)
		var notDel *service.SubsiteUserNotDeletableError
		require.ErrorAs(t, err, &notDel)
		require.Contains(t, notDel.Reasons, service.SoftDeleteBlockNonZeroBalance)
		require.Contains(t, notDel.Reasons, service.SoftDeleteBlockNonZeroFrozenBalance)
		require.Contains(t, notDel.Reasons, service.SoftDeleteBlockHasRecharged)
		require.Contains(t, notDel.Reasons, service.SoftDeleteBlockHasBonusLedger)
		require.Contains(t, notDel.Reasons, service.SoftDeleteBlockHasPaymentOrders)
		require.Contains(t, notDel.Reasons, service.SoftDeleteBlockHasUsageLogs)
		require.Contains(t, notDel.Reasons, service.SoftDeleteBlockHasInvoices)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("cross-subsite target returns ErrSubsiteUserNotMember", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteUserDeleteAdvisoryLockSQL)).
			WithArgs(int64(7), int64(999)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)FROM users\s+WHERE id = \$1\s+AND subsite_id = \$2\s+AND deleted_at IS NULL\s+FOR UPDATE`).
			WithArgs(int64(999), int64(7)).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, err = repo.SoftDeleteSubsiteUserAtomic(ctx, 7, 10, 999)
		require.ErrorIs(t, err, service.ErrSubsiteUserNotMember)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_EnrichSubsiteUsersSoftDeleteEligibility_BatchAndFailClosed(t *testing.T) {
	ctx := context.Background()

	t.Run("batched query runs only for zero-footprint candidates and sets exact flags", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		users := []service.SubsiteUserSummary{
			{ID: 1, Balance: 5.0},
			{ID: 2, Balance: 0.0}, // candidate -> clean
			{ID: 3, Balance: 0.0}, // candidate -> blocked by payment_orders
		}
		mock.ExpectQuery(`(?s)SELECT u\.id, 'non_user_role' AS reason`).
			WithArgs(int64(7), pq.Array([]int64{2, 3})).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "reason"}).AddRow(int64(3), service.SoftDeleteBlockHasPaymentOrders))

		repo.enrichSubsiteUsersSoftDeleteEligibility(ctx, 7, users, map[int64]float64{}, map[int64]decimal.Decimal{})
		require.False(t, users[0].CanSoftDelete)
		require.Equal(t, []string{service.SoftDeleteBlockNonZeroBalance}, users[0].SoftDeleteBlockReasons)
		require.True(t, users[1].CanSoftDelete)
		require.Empty(t, users[1].SoftDeleteBlockReasons)
		require.False(t, users[2].CanSoftDelete)
		require.Equal(t, []string{service.SoftDeleteBlockHasPaymentOrders}, users[2].SoftDeleteBlockReasons)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fails closed on transient DB query error", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		users := []service.SubsiteUserSummary{{ID: 2, Balance: 0.0}}
		mock.ExpectQuery(`(?s)SELECT u\.id, 'non_user_role' AS reason`).
			WithArgs(int64(7), pq.Array([]int64{2})).
			WillReturnError(sql.ErrConnDone)

		repo.enrichSubsiteUsersSoftDeleteEligibility(ctx, 7, users, map[int64]float64{}, map[int64]decimal.Decimal{})
		require.False(t, users[0].CanSoftDelete)
		require.Equal(t, []string{service.SoftDeleteBlockCheckUnavailable}, users[0].SoftDeleteBlockReasons)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("batch SQL mirrors single-delete billing_balance_settlements and clawback owner checks", func(t *testing.T) {
		require.Contains(t, subsiteUserSoftDeleteBlockersBatchSQL, "FROM billing_balance_settlements bbs")
		require.Contains(t, subsiteUserSoftDeleteBlockersBatchSQL, "bbs.user_id > 0")
		require.Contains(t, subsiteUserSoftDeleteBlockersBatchSQL, "bbs.team_id IS NULL")
		require.Contains(t, subsiteUserSoftDeleteBlockersBatchSQL, "bbs.status IN (0, 1, 2, 3)")
		require.Contains(t, subsiteUserSoftDeleteBlockersBatchSQL, "soc.owner_user_id = ANY($2)")

		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		users := []service.SubsiteUserSummary{{ID: 42, Balance: 0.0}}
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements bbs`).
			WithArgs(int64(7), pq.Array([]int64{42})).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "reason"}).
				AddRow(int64(42), service.SoftDeleteBlockHasPendingSettlement))

		// Even when unsettledByID[42] is 0 (e.g. expired status 0/1 or pg-direct-hold status 2),
		// the batch query catches the billing_balance_settlements row and matches TX DELETE.
		repo.enrichSubsiteUsersSoftDeleteEligibility(ctx, 7, users, map[int64]float64{}, map[int64]decimal.Decimal{})
		require.False(t, users[0].CanSoftDelete)
		require.Equal(t, []string{service.SoftDeleteBlockHasPendingSettlement}, users[0].SoftDeleteBlockReasons)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
