//go:build unit

package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestP02_BillingCache_InflightFenceAndPrefetchVisibility(t *testing.T) {
	_, cache, svc := newInflightTestEnv(t, false, 60)
	ctx := context.Background()
	userID := int64(777)
	require.NoError(t, cache.SetUserBalance(ctx, userID, 500.0))

	// Initially unfenced.
	fenced, err := cache.HasActiveInflightBalanceFence(ctx, userID)
	require.NoError(t, err)
	require.False(t, fenced)
	pf := cache.PrefetchBillingEligibility(ctx, userID, "", 0)
	require.True(t, pf.InflightFenceChecked)
	require.False(t, pf.InflightFenceActive)
	require.NoError(t, pf.InflightFenceErr)

	// Acquire fence -> both direct check and pipelined prefetch see active fence immediately,
	// even though InflightReservation.Enabled is false!
	acquired, release, err := svc.AcquireUserInflightBalanceFence(ctx, userID, 10*time.Second)
	require.NoError(t, err)
	require.True(t, acquired)

	fenced, err = cache.HasActiveInflightBalanceFence(ctx, userID)
	require.NoError(t, err)
	require.True(t, fenced)
	pf = cache.PrefetchBillingEligibility(ctx, userID, "", 0)
	require.True(t, pf.InflightFenceChecked)
	require.True(t, pf.InflightFenceActive)
	require.NoError(t, pf.InflightFenceErr)

	// CheckBillingEligibility rejects gateway admission while fence is held with PREAUTH=false.
	gid := int64(10)
	group := &service.Group{ID: gid, SubscriptionType: service.SubscriptionTypeStandard}
	user := &service.User{ID: userID, Status: service.StatusActive, Balance: 500.0}
	key := &service.APIKey{ID: 1, UserID: userID, GroupID: &gid, User: user, Group: group}
	require.ErrorIs(t, svc.CheckBillingEligibility(ctx, user, key, group, nil, service.PlatformOpenAI), service.ErrInsufficientBalance)

	// Release fence -> admission succeeds again.
	release()
	fenced, err = cache.HasActiveInflightBalanceFence(ctx, userID)
	require.NoError(t, err)
	require.False(t, fenced)
	require.NoError(t, svc.CheckBillingEligibility(ctx, user, key, group, nil, service.PlatformOpenAI))
}

func TestP02_SubsiteRepo_AsyncBillingAndProvisionalDepositGuards(t *testing.T) {
	ctx := context.Background()

	guardCases := []struct {
		name        string
		media       bool
		geminiCache bool
		batchImage  bool
		provisional bool
		wantErr     error
	}{
		{name: "unsettled media_billing_jobs", media: true, wantErr: service.ErrSubsiteUnsettledPersonalBilling},
		{name: "unsettled gemini_cached_contents", geminiCache: true, wantErr: service.ErrSubsiteUnsettledPersonalBilling},
		{name: "unsettled batch_image_jobs", batchImage: true, wantErr: service.ErrSubsiteUnsettledPersonalBilling},
		{name: "0-conf provisional deposit_transactions", provisional: true, wantErr: service.ErrSubsiteProvisionalDepositPending},
	}

	for _, gc := range guardCases {
		t.Run("ClawbackUserBalanceAtomic/"+gc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

			mock.ExpectBegin()
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
				WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
			mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
				WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
				WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
			mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
				WithArgs(int64(10)).WillReturnError(sql.ErrNoRows)
			mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
				WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
				WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
				WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
			mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text`).
				WithArgs(int64(10), int64(101)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
					AddRow(int64(10), "50.00000000", nil, "user", "0.00000000").
					AddRow(int64(101), "100.00000000", int64(7), "user", "0.00000000"))
			mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
				WithArgs(int64(7), "k-guard-cb").WillReturnError(sql.ErrNoRows)
			mock.ExpectQuery(`(?s)FROM media_billing_jobs.*FROM gemini_cached_contents.*FROM batch_image_jobs.*FROM deposit_transactions`).
				WithArgs(int64(101)).
				WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(gc.media, gc.geminiCache, gc.batchImage, gc.provisional))
			mock.ExpectRollback()

			_, err = repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
				SubsiteID:      7,
				OwnerUserID:    10,
				ActorUserID:    10,
				TargetUserID:   101,
				Amount:         decimal.NewFromInt(10),
				Reason:         "guard test",
				IdempotencyKey: "k-guard-cb",
			})
			require.ErrorIs(t, err, gc.wantErr)
			require.NoError(t, mock.ExpectationsWereMet())
		})

		t.Run("DisableSubsiteUserAndReclaimAtomic/"+gc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
				WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
				WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
			mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
				WithArgs(int64(10)).WillReturnError(sql.ErrNoRows)
			mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
				WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
				WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
				WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
			mock.ExpectQuery(`SELECT id, balance::text, status, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text`).
				WithArgs(int64(10), int64(101)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig"}).
					AddRow(int64(10), "50.00000000", "active", nil, "user", "0.00000000").
					AddRow(int64(101), "100.00000000", "active", int64(7), "user", "0.00000000"))
			mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_disable_reclaims`)).
				WithArgs(int64(7), "k-guard-dr").WillReturnError(sql.ErrNoRows)
			mock.ExpectQuery(`(?s)FROM media_billing_jobs.*FROM gemini_cached_contents.*FROM batch_image_jobs.*FROM deposit_transactions`).
				WithArgs(int64(101)).
				WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(gc.media, gc.geminiCache, gc.batchImage, gc.provisional))
			mock.ExpectRollback()

			_, err = repo.DisableSubsiteUserAndReclaimAtomic(ctx, service.SubsiteDisableAndReclaimAtomicInput{
				SubsiteID:      7,
				OwnerUserID:    10,
				ActorUserID:    10,
				TargetUserID:   101,
				ReclaimMode:    service.SubsiteDisableReclaimModeOwnerFunded,
				Reason:         "guard test",
				IdempotencyKey: "k-guard-dr",
			})
			require.ErrorIs(t, err, gc.wantErr)
			require.NoError(t, mock.ExpectationsWereMet())
		})

		t.Run("TransferFromOwnerToSubUserAtomic/"+gc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			repo := NewSubsiteRepository(db)

			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
				WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
				WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
				WithArgs(int64(7), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id IN ($1, $2) AND deleted_at IS NULL ORDER BY id ASC FOR UPDATE`)).
				WithArgs(int64(100), int64(900)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)).AddRow(int64(900)))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
				WithArgs(int64(100), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)))
			mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
				WithArgs(int64(7), service.SubsiteLedgerSourceSubUserTransfer, "xfer:guard", int64(100), service.SubsiteCommissionFundingScopeBalance, "-10.00000000", service.SubsiteLedgerStatusSettled, "topup").
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(705)))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
				WithArgs(int64(900)).WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance", "balance_disabled"}).AddRow("100.00000000", "0.00000000", false))
			mock.ExpectQuery(`(?s)FROM media_billing_jobs.*FROM gemini_cached_contents.*FROM batch_image_jobs.*FROM deposit_transactions`).
				WithArgs(int64(900)).
				WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(gc.media, gc.geminiCache, gc.batchImage, gc.provisional))
			mock.ExpectRollback()

			err = repo.TransferFromOwnerToSubUserAtomic(ctx, service.SubsiteOwnerTransferInput{
				SubsiteID:          7,
				OwnerUserID:        900,
				TargetUserID:       100,
				Amount:             decimal.NewFromInt(10),
				FundingSource:      "balance",
				DailyTransferLimit: decimal.NewFromInt(1000),
				Note:               "topup",
				RefID:              "xfer:guard",
			})
			require.ErrorIs(t, err, gc.wantErr)
			require.NoError(t, mock.ExpectationsWereMet())
		})

		t.Run("IssueSubsiteRedeemCodesAtomic/"+gc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			repo := NewSubsiteRepository(db)

			code := service.RedeemCode{
				CodeHash:   "hash-guard-1",
				CodePrefix: "SUBGUARD",
				Type:       service.RedeemTypeBalance,
				Value:      10,
				Status:     service.StatusUnused,
				Notes:      "guard",
			}
			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
				WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
				WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
				WithArgs(int64(7), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
			mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
				WithArgs(int64(7), service.SubsiteLedgerSourceRedeemCodeIssue, "issue:guard", int64(50), "-10.00000000", service.SubsiteLedgerStatusSettled, "batch").
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(805)))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
				WithArgs(int64(50)).WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance", "balance_disabled"}).AddRow("100.00000000", "0.00000000", false))
			mock.ExpectQuery(`(?s)FROM media_billing_jobs.*FROM gemini_cached_contents.*FROM batch_image_jobs.*FROM deposit_transactions`).
				WithArgs(int64(50)).
				WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(gc.media, gc.geminiCache, gc.batchImage, gc.provisional))
			mock.ExpectRollback()

			err = repo.IssueSubsiteRedeemCodesAtomic(ctx, service.SubsiteIssueRedeemCodesInput{
				SubsiteID:          7,
				OwnerUserID:        50,
				UnitValue:          decimal.NewFromInt(10),
				Codes:              []service.RedeemCode{code},
				FundingSource:      "balance",
				DailyTransferLimit: decimal.NewFromInt(1000),
				Note:               "batch",
				RefID:              "issue:guard",
			})
			require.ErrorIs(t, err, gc.wantErr)
			require.NoError(t, mock.ExpectationsWereMet())
		})

		t.Run("CreateSubsiteApplicationAtomic/"+gc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			repo := NewSubsiteRepository(db)

			mock.ExpectBegin()
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR UPDATE`)).
				WithArgs(int64(15)).WillReturnError(sql.ErrNoRows)
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, status, subsite_id, balance::text, frozen_balance::text, total_recharged::text, balance_disabled`)).
				WithArgs(int64(15)).
				WillReturnRows(sqlmock.NewRows([]string{"id", "status", "subsite_id", "balance", "frozen_balance", "total_recharged", "balance_disabled"}).
					AddRow(int64(15), service.StatusActive, nil, "300.00000000", "0.00000000", "0.00000000", false))
			mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM subsite_applications WHERE user_id = $1 AND status = 'pending' FOR UPDATE`)).
				WithArgs(int64(15)).WillReturnError(sql.ErrNoRows)
			mock.ExpectQuery(`(?s)FROM media_billing_jobs.*FROM gemini_cached_contents.*FROM batch_image_jobs.*FROM deposit_transactions`).
				WithArgs(int64(15)).
				WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(gc.media, gc.geminiCache, gc.batchImage, gc.provisional))
			mock.ExpectRollback()

			_, err = repo.CreateSubsiteApplicationAtomic(ctx, service.SubmitSubsiteApplicationAtomicInput{
				UserID:            15,
				SiteName:          "GuardSite",
				ApplyReason:       "Guard test",
				MinTotalRecharged: decimal.NewFromInt(1000),
				BalanceFee:        decimal.NewFromInt(188),
				FeeRefID:          "subsite-app-fee:15:guard",
			})
			require.ErrorIs(t, err, gc.wantErr)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}

	t.Run("Trap2_NeverDoubleSubtractsFrozenBalance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := NewSubsiteRepository(db)

		// Owner has balance=50 (already net of frozen_balance=45!) and unsettled=0 -> transferring 45 MUST succeed.
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT subsite_id FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"subsite_id"}).AddRow(int64(7)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COALESCE(SUM(ABS(spread_amount)), 0)::text`)).
			WithArgs(int64(7), sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id IN ($1, $2) AND deleted_at IS NULL ORDER BY id ASC FOR UPDATE`)).
			WithArgs(int64(100), int64(900)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)).AddRow(int64(900)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT id FROM users WHERE id = $1 AND subsite_id = $2 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(100), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(100)))
		mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_commission_ledger`)).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubUserTransfer, "xfer:frozen-net", int64(100), service.SubsiteCommissionFundingScopeBalance, "-45.00000000", service.SubsiteLedgerStatusSettled, "net").
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(706)))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT balance::text, frozen_balance::text, balance_disabled FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`)).
			WithArgs(int64(900)).WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance", "balance_disabled"}).AddRow("50.00000000", "45.00000000", false))
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(900)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(900)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL`)).
			WithArgs("45.00000000", int64(900)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE users SET balance = balance + $1, updated_at = NOW() WHERE id = $2 AND subsite_id = $3 AND deleted_at IS NULL`)).
			WithArgs("45.00000000", int64(100), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		err = repo.TransferFromOwnerToSubUserAtomic(ctx, service.SubsiteOwnerTransferInput{
			SubsiteID:          7,
			OwnerUserID:        900,
			TargetUserID:       100,
			Amount:             decimal.NewFromInt(45),
			FundingSource:      "balance",
			DailyTransferLimit: decimal.NewFromInt(1000),
			Note:               "net",
			RefID:              "xfer:frozen-net",
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestP05a_SubsiteRepoClawback_ProtectsInvoicedSubsiteRedeemPrincipal(t *testing.T) {
	ctx := context.Background()
	d := func(v string) decimal.Decimal { return decimal.RequireFromString(v) }

	t.Run("computeProtectedClawbackLimits caps both Tier 1 and Tier 2 against invoiced subsite redeem principal", func(t *testing.T) {
		// Pure invoiced subsite redeem: bal=100, invoiced=100 -> spendable stays 100, maxDeductible=0.
		w, ref, forf, maxDed, _ := computeProtectedClawbackLimits(d("100"), d("0"), d("0"), d("0"), d("100"))
		require.True(t, w.Equal(d("100")))
		require.True(t, ref.Equal(d("0")))
		require.True(t, forf.Equal(d("0")))
		require.True(t, maxDed.Equal(d("0")))

		// Mixed: bal=230 (50 uninvoiced transfer + 100 invoiced redeem + 80 online), ownerNetFunded=50, invoiced=100
		// -> clawbackable=130, maxRefundable=50, maxForfeitable=80, maxDeductible=130.
		w, ref, forf, maxDed, _ = computeProtectedClawbackLimits(d("230"), d("0"), d("50"), d("0"), d("100"))
		require.True(t, w.Equal(d("230")))
		require.True(t, ref.Equal(d("50")))
		require.True(t, forf.Equal(d("80")))
		require.True(t, maxDed.Equal(d("130")))
	})

	t.Run("GetSubsiteUserClawbackPreview and ClawbackUserBalanceAtomic exclude invoiced subsite redeem principal", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		// Preview: bal=120, transfer=20, uninvoiced redeem=0, invoiced redeem=100 -> maxRefundable=20, maxForfeitable=0, maxBalanceClawback=20.
		mock.ExpectQuery(`SELECT email, COALESCE\(username, ''\), role, status, balance_disabled, subsite_id, balance::text, COALESCE\(subsite_pre_migration_balance, 0\)::text`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"email", "username", "role", "status", "balance_disabled", "subsite_id", "balance", "pre_mig"}).
				AddRow("inv@sub7.test", "inv", "user", "active", false, int64(7), "120.00000000", "0.00000000"))
		mock.ExpectQuery(`SELECT balance::text\s+FROM subsite_bonus_wallets`).
			WithArgs(int64(7), int64(101)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("20.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes rc\s+LEFT JOIN invoice_request_redeem_codes irrc.*LEFT JOIN invoice_requests ir`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "100.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT debt_balance::text\s+FROM subsite_wallets`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))

		prev, err := repo.GetSubsiteUserClawbackPreview(ctx, 7, 10, 101)
		require.NoError(t, err)
		require.InDelta(t, 120.0, prev.AvailableBalance, 1e-9)
		require.InDelta(t, 20.0, prev.OwnerNetFunded, 1e-9)
		require.InDelta(t, 20.0, prev.MaxRefundableClawback, 1e-9)
		require.InDelta(t, 0.0, prev.ForfeitableBalance, 1e-9)
		require.InDelta(t, 20.0, prev.MaxBalanceClawback, 1e-9)

		// Clawback requesting 50 (> 20 uninvoiced deductible) MUST fail closed!
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "120.00000000", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-invoiced-block").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("20.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes rc\s+LEFT JOIN invoice_request_redeem_codes irrc.*LEFT JOIN invoice_requests ir`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "100.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectRollback()

		_, err = repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(50),
			Reason:         "attempt clawback invoiced",
			IdempotencyKey: "k-invoiced-block",
		})
		require.Error(t, err)
		require.Equal(t, "CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE", infraerrors.Reason(err))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestP1V05_SubsiteRepo_WildcardBaseDomainRevocationFailClosed(t *testing.T) {
	ctx := context.Background()

	tenantCols := []string{
		"id", "owner_user_id", "status", "domain", "domain_status",
		"domain_type", "wildcard_base_domain",
		"site_name", "site_subtitle", "logo_url", "contact_url", "footer_text",
		"model_plaza_description", "show_main_announcements", "show_self_operated_monitor", "show_rate_change_hints", "usage_ranking_public_enabled",
		"api_key_platform_order", "channel_status_group_order", "default_smart_routing_enabled",
		"rebate_mode", "invite_rebate_enabled", "invite_rebate_rate_percent",
		"max_markup_ratio", "commission_freeze_days", "daily_transfer_limit",
	}

	t.Run("GetTenantByDomain allows active wildcard base and rejects revoked wildcard base", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		// 1. Allowed base -> succeeds and populates DomainType + WildcardBaseDomain.
		mock.ExpectQuery(`(?s)SELECT s\.id, s\.owner_user_id, s\.status, d\.domain, d\.status,\s+COALESCE\(d\.domain_type, 'custom'\), COALESCE\(d\.wildcard_base_domain, ''\)`).
			WithArgs("nova.sites.pool.net").
			WillReturnRows(sqlmock.NewRows(tenantCols).AddRow(
				int64(10), int64(100), service.SubsiteStatusActive, "nova.sites.pool.net", service.SubsiteDomainStatusActive,
				service.SubsiteDomainTypeWildcard, "sites.pool.net",
				"Nova", "", "", "", "",
				"", false, false, true, false,
				[]byte(`[]`), []byte(`[]`), false,
				"spread_only", false, nil,
				2.0, 7, 1000.0,
			))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
			WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`["sites.pool.net"]`))

		got, err := repo.GetTenantByDomain(ctx, "nova.sites.pool.net")
		require.NoError(t, err)
		require.Equal(t, int64(10), got.ID)
		require.Equal(t, service.SubsiteDomainTypeWildcard, got.DomainType)
		require.Equal(t, "sites.pool.net", got.WildcardBaseDomain)

		// 2. Removed base -> fail closed with ErrSubsiteDomainNotFound!
		mock.ExpectQuery(`(?s)FROM subsite_domains d`).
			WithArgs("nova.sites.pool.net").
			WillReturnRows(sqlmock.NewRows(tenantCols).AddRow(
				int64(10), int64(100), service.SubsiteStatusActive, "nova.sites.pool.net", service.SubsiteDomainStatusActive,
				service.SubsiteDomainTypeWildcard, "sites.pool.net",
				"Nova", "", "", "", "",
				"", false, false, true, false,
				[]byte(`[]`), []byte(`[]`), false,
				"spread_only", false, nil,
				2.0, 7, 1000.0,
			))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
			WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`["other.pool.org"]`))

		got, err = repo.GetTenantByDomain(ctx, "nova.sites.pool.net")
		require.Nil(t, got)
		require.ErrorIs(t, err, service.ErrSubsiteDomainNotFound)

		// 3. Settings DB error -> fail closed (returns error, never leaks tenant).
		mock.ExpectQuery(`(?s)FROM subsite_domains d`).
			WithArgs("nova.sites.pool.net").
			WillReturnRows(sqlmock.NewRows(tenantCols).AddRow(
				int64(10), int64(100), service.SubsiteStatusActive, "nova.sites.pool.net", service.SubsiteDomainStatusActive,
				service.SubsiteDomainTypeWildcard, "sites.pool.net",
				"Nova", "", "", "", "",
				"", false, false, true, false,
				[]byte(`[]`), []byte(`[]`), false,
				"spread_only", false, nil,
				2.0, 7, 1000.0,
			))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
			WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
			WillReturnError(errors.New("settings read failed"))

		got, err = repo.GetTenantByDomain(ctx, "nova.sites.pool.net")
		require.Nil(t, got)
		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListActiveDomains and GetPrimaryActiveDomain filter revoked wildcard domains and fall back to custom", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectQuery(`(?s)SELECT d\.domain, COALESCE\(d\.domain_type, 'custom'\), COALESCE\(d\.wildcard_base_domain, ''\)\s+FROM subsite_domains d`).
			WillReturnRows(sqlmock.NewRows([]string{"domain", "domain_type", "wildcard_base_domain"}).
				AddRow("custom.brand.com", service.SubsiteDomainTypeCustom, "").
				AddRow("ok.keep.pool.net", service.SubsiteDomainTypeWildcard, "keep.pool.net").
				AddRow("stale.revoked.pool.net", service.SubsiteDomainTypeWildcard, "revoked.pool.net"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
			WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`["keep.pool.net"]`))

		domains, err := repo.ListActiveDomains(ctx)
		require.NoError(t, err)
		require.Equal(t, []string{"custom.brand.com", "ok.keep.pool.net"}, domains)

		// GetPrimaryActiveDomain skips revoked primary wildcard and falls back to active custom domain.
		mock.ExpectQuery(`(?s)SELECT domain, COALESCE\(domain_type, 'custom'\), COALESCE\(wildcard_base_domain, ''\)\s+FROM subsite_domains\s+WHERE subsite_id = \$1 AND status = 'active'`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"domain", "domain_type", "wildcard_base_domain"}).
				AddRow("stale.revoked.pool.net", service.SubsiteDomainTypeWildcard, "revoked.pool.net").
				AddRow("custom.brand.com", service.SubsiteDomainTypeCustom, ""))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
			WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`["keep.pool.net"]`))

		primary, err := repo.GetPrimaryActiveDomain(ctx, 10)
		require.NoError(t, err)
		require.Equal(t, "custom.brand.com", primary)

		// When only revoked wildcard exists, returns ErrSubsiteDomainNotFound.
		mock.ExpectQuery(`(?s)SELECT domain, COALESCE\(domain_type, 'custom'\), COALESCE\(wildcard_base_domain, ''\)\s+FROM subsite_domains\s+WHERE subsite_id = \$1 AND status = 'active'`).
			WithArgs(int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"domain", "domain_type", "wildcard_base_domain"}).
				AddRow("stale.revoked.pool.net", service.SubsiteDomainTypeWildcard, "revoked.pool.net"))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
			WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
			WillReturnError(sql.ErrNoRows)

		_, err = repo.GetPrimaryActiveDomain(ctx, 11)
		require.ErrorIs(t, err, service.ErrSubsiteDomainNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("DeactivateWildcardDomainsNotInBasesAtomic serializes with advisory lock and evaluates authoritative committed settings", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		// Stale concurrent call passes ["stale.pool.net"], but committed settings already contain
		// ["keep.pool.net","added.pool.net"] -> deactivation MUST use committed settings, preserving added.pool.net!
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteWildcardBaseDomainAdvisoryLockSQL)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
			WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`["keep.pool.net","added.pool.net"]`))
		mock.ExpectExec(`(?s)UPDATE subsite_domains\s+SET status = 'disabled', is_primary = FALSE, updated_at = NOW\(\)\s+WHERE domain_type = \$1\s+AND status NOT IN \('disabled', 'revoked'\)\s+AND NOT \(LOWER\(BTRIM\(COALESCE\(wildcard_base_domain, ''\)\)\) = ANY\(\$2\)\)`).
			WithArgs(service.SubsiteDomainTypeWildcard, pq.Array([]string{"keep.pool.net", "added.pool.net"})).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectCommit()

		n, err := repo.DeactivateWildcardDomainsNotInBasesAtomic(ctx, []string{"stale.pool.net"})
		require.NoError(t, err)
		require.Equal(t, int64(3), n)

		// Full revocation (empty committed allowlist): disables all active/pending wildcard domains.
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteWildcardBaseDomainAdvisoryLockSQL)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT value FROM settings WHERE key = $1`)).
			WithArgs(service.SettingKeySubsiteWildcardBaseDomains).
			WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow(`[]`))
		mock.ExpectExec(`(?s)UPDATE subsite_domains\s+SET status = 'disabled', is_primary = FALSE, updated_at = NOW\(\)\s+WHERE domain_type = \$1\s+AND status NOT IN \('disabled', 'revoked'\)`).
			WithArgs(service.SubsiteDomainTypeWildcard).
			WillReturnResult(sqlmock.NewResult(0, 5))
		mock.ExpectCommit()

		n, err = repo.DeactivateWildcardDomainsNotInBasesAtomic(ctx, []string{"stale-ignored.pool.net"})
		require.NoError(t, err)
		require.Equal(t, int64(5), n)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestP02_BillingCache_RenewInflightBalanceFence_TokenOwnership(t *testing.T) {
	mr, cache, _ := newInflightTestEnv(t, false, 60)
	ctx := context.Background()
	userID := int64(888)

	acquired, err := cache.AcquireInflightBalanceFence(ctx, userID, "tok-owner-a", 1200*time.Millisecond)
	require.NoError(t, err)
	require.True(t, acquired)

	mr.FastForward(900 * time.Millisecond)

	// Wrong token must fail and must NOT extend TTL.
	renewedWrong, err := cache.RenewInflightBalanceFence(ctx, userID, "tok-other-b", 5*time.Second)
	require.NoError(t, err)
	require.False(t, renewedWrong)
	ttlBefore := mr.TTL(userBillingInflightScope.fenceKey(userID))
	require.LessOrEqual(t, ttlBefore, 500*time.Millisecond)

	// Matching owner token must extend TTL cleanly.
	renewedOwner, err := cache.RenewInflightBalanceFence(ctx, userID, "tok-owner-a", 5*time.Second)
	require.NoError(t, err)
	require.True(t, renewedOwner)
	ttlAfter := mr.TTL(userBillingInflightScope.fenceKey(userID))
	require.Greater(t, ttlAfter, 3*time.Second)

	require.NoError(t, cache.ReleaseInflightBalanceFence(ctx, userID, "tok-owner-a"))
	renewedAfterRelease, err := cache.RenewInflightBalanceFence(ctx, userID, "tok-owner-a", 5*time.Second)
	require.NoError(t, err)
	require.False(t, renewedAfterRelease)
}

func TestP02_SubsiteRepo_UnsettledAsyncGuardMatchesPartialIndexesAndMutationToken(t *testing.T) {
	ctx := context.Background()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	// Verify the exact two partial-index predicates from migrations 244 & 477
	// and the mutation_token lease guard from migration 279 are present verbatim
	// so PG18 uses Index Only / Bitmap Index Scans instead of Seq Scan under FOR UPDATE.
	mock.ExpectQuery(
		`(?s)SELECT\s+\(\s*EXISTS\(\s*SELECT 1\s+FROM media_billing_jobs j\s+INNER JOIN api_keys k ON k\.id = j\.api_key_id\s+WHERE j\.user_id = \$1\s+AND k\.team_id IS NULL\s+AND j\.status IN \('submitted', 'ready', 'billed'\)\s*\)\s+OR EXISTS\(\s*SELECT 1\s+FROM media_billing_jobs j\s+INNER JOIN api_keys k ON k\.id = j\.api_key_id\s+WHERE j\.user_id = \$1\s+AND k\.team_id IS NULL\s+AND j\.status IN \('creating', 'reconciliation'\)\s*\)\s*\),\s+EXISTS\(\s*SELECT 1\s+FROM gemini_cached_contents c\s+INNER JOIN api_keys k ON k\.id = c\.api_key_id\s+WHERE c\.user_id = \$1\s+AND k\.team_id IS NULL\s+AND c\.deleted_at IS NULL\s+AND \(c\.charge_intent IS NOT NULL OR c\.mutation_token IS NOT NULL OR NOT c\.billing_ready\)\s*\)`,
	).
		WithArgs(int64(4242)).
		WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))

	require.NoError(t, ensureNoUnsettledPersonalAsyncOrProvisionalTx(ctx, db, 4242))
	require.NoError(t, mock.ExpectationsWereMet())
}
