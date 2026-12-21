//go:build unit

package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_GetWalletBySubsiteID_SplitsPaidWithdrawnAndClawbackDeducted(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &subsiteRepository{db: db}
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	// Subsite 37 production scenario: total_withdrawn=0.84, 0 paid withdrawals,
	// 4 settled invite_rebate_excess deductions totaling 0.84.
	mock.ExpectQuery(`(?s)SELECT w\.subsite_id,.*FROM subsite_withdrawal_requests r\s+WHERE r\.subsite_id = \$1\s+AND r\.source_type = 'subsite'\s+AND r\.status = 'paid'.*FROM subsite_commission_ledger l\s+WHERE l\.subsite_id = \$1\s+AND l\.status = 'settled'\s+AND l\.source_type IN \('invite_rebate_excess', 'invite_rebate_reversal'\).*FROM subsite_wallets w\s+WHERE w\.subsite_id = \$1`).
		WithArgs(int64(37)).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "frozen_commission", "available_commission", "pending_withdrawal",
			"total_earned", "total_withdrawn", "paid_withdrawn", "clawback_deducted",
			"debt_balance", "updated_at",
		}).AddRow(int64(37), 0.0, 12.5, 0.0, 13.34, 0.84, 0.0, 0.84, 0.0, now))

	w, err := repo.GetWalletBySubsiteID(context.Background(), 37)
	require.NoError(t, err)
	require.NotNil(t, w)
	require.Equal(t, int64(37), w.SubsiteID)
	require.InDelta(t, 0.84, w.TotalWithdrawn, 1e-9)
	require.InDelta(t, 0.0, w.PaidWithdrawn, 1e-9)
	require.InDelta(t, 0.84, w.ClawbackDeducted, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepo_GetWalletsBySubsiteIDs_SplitsPaidWithdrawnAndClawbackBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &subsiteRepository{db: db}
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`(?s)SELECT w\.subsite_id,.*FROM subsite_withdrawal_requests\s+WHERE subsite_id = ANY\(\$1\)\s+AND source_type = 'subsite'\s+AND status = 'paid'\s+GROUP BY subsite_id.*FROM subsite_commission_ledger\s+WHERE subsite_id = ANY\(\$1\)\s+AND status = 'settled'\s+AND source_type IN \('invite_rebate_excess', 'invite_rebate_reversal'\)\s+GROUP BY subsite_id.*WHERE w\.subsite_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{37, 42})).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "frozen_commission", "available_commission", "pending_withdrawal",
			"total_earned", "total_withdrawn", "paid_withdrawn", "clawback_deducted",
			"debt_balance", "updated_at",
		}).
			AddRow(int64(37), 0.0, 10.0, 0.0, 10.84, 0.84, 0.0, 0.84, 0.0, now).
			AddRow(int64(42), 5.0, 20.0, 10.0, 136.2, 101.2, 100.0, 1.2, 0.0, now))

	wallets, err := repo.GetWalletsBySubsiteIDs(context.Background(), []int64{37, 42})
	require.NoError(t, err)
	require.Len(t, wallets, 2)

	require.InDelta(t, 0.84, wallets[37].TotalWithdrawn, 1e-9)
	require.InDelta(t, 0.0, wallets[37].PaidWithdrawn, 1e-9)
	require.InDelta(t, 0.84, wallets[37].ClawbackDeducted, 1e-9)

	require.InDelta(t, 101.2, wallets[42].TotalWithdrawn, 1e-9)
	require.InDelta(t, 100.0, wallets[42].PaidWithdrawn, 1e-9)
	require.InDelta(t, 1.2, wallets[42].ClawbackDeducted, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPayoutRepo_AffiliateSummaryAndSnapshot_ComputesPaidWithdrawnAndUnifiedSplit(t *testing.T) {
	t.Run("GetAffiliateWithdrawalSummary strictly sums paid affiliate requests", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &subsiteRepository{db: db}
		mock.ExpectQuery(`(?s)SELECT COALESCE\(ua\.aff_quota, 0\)::double precision,.*SELECT SUM\(amount\)\s+FROM subsite_withdrawal_requests\s+WHERE owner_user_id = \$1\s+AND source_type = 'affiliate'\s+AND status = 'paid'`).
			WithArgs(int64(288)).
			WillReturnRows(sqlmock.NewRows([]string{
				"available_commission", "frozen_commission", "pending_withdrawal",
				"total_withdrawn", "paid_withdrawn", "debt_balance", "pending_count",
			}).AddRow(50.0, 10.0, 15.0, 80.0, 80.0, 0.0, int64(1)))

		summary, err := repo.GetAffiliateWithdrawalSummary(context.Background(), 288, 10.0)
		require.NoError(t, err)
		require.InDelta(t, 80.0, summary.TotalWithdrawn, 1e-9)
		require.InDelta(t, 80.0, summary.PaidWithdrawn, 1e-9)
		require.InDelta(t, 0.0, summary.ClawbackDeducted, 1e-9)
		require.Equal(t, int64(1), summary.PendingCount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetAffiliateWithdrawalSnapshot populates paid_withdrawn and unified subsite split", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &subsiteRepository{db: db}
		now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

		mock.ExpectQuery(`(?s)SELECT EXISTS\(.*SELECT SUM\(amount\)\s+FROM subsite_withdrawal_requests\s+WHERE owner_user_id = \$1\s+AND source_type = 'affiliate'\s+AND status = 'paid'`).
			WithArgs(int64(288)).
			WillReturnRows(sqlmock.NewRows([]string{
				"has_history", "legacy_pending", "paid_withdrawn", "debt_balance",
			}).AddRow(false, int64(0), 0.0, 0.0))

		mock.ExpectQuery(`(?s)SELECT w\.subsite_id,.*FROM subsite_wallets w\s+WHERE w\.subsite_id = \$1`).
			WithArgs(int64(37)).
			WillReturnRows(sqlmock.NewRows([]string{
				"subsite_id", "frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "paid_withdrawn", "clawback_deducted",
				"debt_balance", "updated_at",
			}).AddRow(int64(37), 0.0, 25.0, 0.0, 25.84, 0.84, 0.0, 0.84, 0.0, now))

		snap, err := repo.GetAffiliateWithdrawalSnapshot(context.Background(), 288, 37)
		require.NoError(t, err)
		require.InDelta(t, 0.0, snap.PaidWithdrawn, 1e-9)
		require.InDelta(t, 0.0, snap.ClawbackDeducted, 1e-9)
		require.NotNil(t, snap.UnifiedWalletSummary)
		require.InDelta(t, 0.84, snap.UnifiedWalletSummary.TotalWithdrawn, 1e-9)
		require.InDelta(t, 0.0, snap.UnifiedWalletSummary.PaidWithdrawn, 1e-9)
		require.InDelta(t, 0.84, snap.UnifiedWalletSummary.ClawbackDeducted, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_WalletQueriesNeverDoubleCountTransfersOrRedeemIssues(t *testing.T) {
	// Ensure our wallet split SQL strictly scopes clawback_deducted to invite_rebate_excess/reversal
	// and never mixes in sub_user_transfer or redeem_code_issue.
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(func(expectedSQL, actualSQL string) error {
		require.NotContains(t, actualSQL, "sub_user_transfer")
		require.NotContains(t, actualSQL, "redeem_code_issue")
		require.NotContains(t, actualSQL, "transfer_to_balance")
		require.True(t, strings.Contains(actualSQL, "invite_rebate_excess"))
		require.True(t, strings.Contains(actualSQL, "status = 'paid'"))
		return nil
	})))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &subsiteRepository{db: db}
	now := time.Now().UTC()

	mock.ExpectQuery("wallet").
		WithArgs(int64(37)).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "frozen_commission", "available_commission", "pending_withdrawal",
			"total_earned", "total_withdrawn", "paid_withdrawn", "clawback_deducted",
			"debt_balance", "updated_at",
		}).AddRow(int64(37), 0.0, 5.0, 0.0, 5.84, 0.84, 0.0, 0.84, 0.0, now))

	w, err := repo.GetWalletBySubsiteID(context.Background(), 37)
	require.NoError(t, err)
	require.InDelta(t, 0.0, w.PaidWithdrawn, 1e-9)
	require.InDelta(t, 0.84, w.ClawbackDeducted, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}
