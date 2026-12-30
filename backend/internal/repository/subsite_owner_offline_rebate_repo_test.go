//go:build unit

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestAffiliateRepo_AccrueSubsiteOwnerOfflineRebate_AntiArbitrageLocks(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	frozenAt := now.Add(72 * time.Hour)

	expectAdvisoryAndOwnerLock := func(mock sqlmock.Sqlmock, ownerID int64, inviter any) {
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(ownerID).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(ownerID).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT inviter_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(ownerID).
			WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(inviter))
	}

	expectLiveEligibility := func(mock sqlmock.Sqlmock, subsiteID, ownerID, targetID int64, eligible bool) {
		rows := sqlmock.NewRows([]string{"exists"})
		if eligible {
			rows.AddRow(1)
		}
		mock.ExpectQuery(`(?s)SELECT 1\s+FROM subsites s\s+JOIN users u ON u\.id = \$3 AND u\.subsite_id = s\.id AND u\.deleted_at IS NULL\s+JOIN user_affiliates ua ON ua\.user_id = u\.id AND ua\.inviter_id = s\.owner_user_id\s+WHERE s\.id = \$1\s+AND s\.owner_user_id = \$2\s+AND s\.status = 'active'\s+AND s\.rebate_mode = 'hybrid'`).
			WithArgs(subsiteID, ownerID, targetID).
			WillReturnRows(rows)
	}

	expectTargetHeadroom := func(mock sqlmock.Sqlmock, subsiteID, ownerID, targetID int64, transfer, redeem, clawback, targetRebated string) {
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(subsiteID, targetID).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow(transfer))
		mock.ExpectQuery(`(?s)FROM redeem_codes\s+WHERE subsite_id = \$1\s+AND used_by = \$2`).
			WithArgs(subsiteID, targetID).
			WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow(redeem))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(subsiteID, targetID).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow(clawback))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE subsite_id = \$1\s+AND owner_user_id = \$2\s+AND target_user_id = \$3`).
			WithArgs(subsiteID, ownerID, targetID).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow(targetRebated))
	}

	t.Run("Lock #1c under advisory lock + FOR UPDATE: blocks owner with upstream inviter", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectAdvisoryAndOwnerLock(mock, 10, int64(1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceRedeemCode, SourceRefID: "501",
			Principal: decimal.NewFromInt(100), RatePercent: 3.0, FreezeHours: 72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Zero(t, res.RebateAmount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Defense-in-depth: rejects RatePercent > 100 before tx and re-verifies live subsite/target eligibility inside tx", func(t *testing.T) {
		// 1) RatePercent > 100 returns 0 without even starting a transaction.
		repo, mock := newMockAffiliateRepo(t)
		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceRedeemCode, SourceRefID: "rate-over-100",
			Principal: decimal.NewFromInt(100), RatePercent: 101.0, FreezeHours: 72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.NoError(t, mock.ExpectationsWereMet())

		// 2) Subsite flipped to spread_only / suspended or target unbound inside tx -> returns 0 cleanly.
		mock.ExpectBegin()
		expectAdvisoryAndOwnerLock(mock, 10, nil)
		expectLiveEligibility(mock, 7, 10, 101, false)
		mock.ExpectCommit()

		res, err = repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "stale-elig",
			Principal: decimal.NewFromInt(100), RatePercent: 3.0, FreezeHours: 72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Idempotency: duplicate source_type + source_ref_id accrues 0", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectAdvisoryAndOwnerLock(mock, 10, nil)
		expectLiveEligibility(mock, 7, 10, 101, true)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("redeem_code", "501").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceRedeemCode, SourceRefID: "501",
			Principal: decimal.NewFromInt(100), RatePercent: 3.0, FreezeHours: 72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Lock #2: full external cash & target headroom accrues 3% into aff_frozen_quota and filters non-credited crypto deposits", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectAdvisoryAndOwnerLock(mock, 10, nil)
		expectLiveEligibility(mock, 7, 10, 101, true)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "subsite-xfer:7:101:refA").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		// External cash: payment_orders = 200 (with tightened crypto filter d.status <> 'credited'), main-site redeem_codes = 50, already rebated = 100 -> headroom = 150 >= 100.
		mock.ExpectQuery(`(?s)FROM payment_orders po.*order_type = 'balance'.*IN \('COMPLETED', 'PARTIALLY_REFUNDED', 'REFUND_REQUESTED', 'REFUND_PENDING', 'REFUND_FAILED'\).*deposit_transactions d.*d\.status <> 'credited' OR d\.revoked_at IS NOT NULL OR d\.provisional = TRUE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("200.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes.*subsite_id IS NULL.*type IN \('balance', 'admin_balance'\).*NOT LIKE 'pay-%'.*NOT LIKE 'crypto-%'`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("50.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates.*WHERE owner_user_id = \$1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("100.00000000"))
		// Step 3b: target has 100 transfer, 0 clawback, 0 prior rebated -> targetHeadroom = 100 >= 100.
		expectTargetHeadroom(mock, 7, 10, 101, "100.00000000", "0.00000000", "0.00000000", "0.00000000")
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
			WithArgs("3.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'.*make_interval.*'subsite'.*RETURNING id, frozen_until`).
			WithArgs(int64(10), "3.00000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7001), frozenAt))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates.*ON CONFLICT \(source_type, source_ref_id\) DO NOTHING.*RETURNING id`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "subsite-xfer:7:101:refA", "100.00000000", "3.0000", "3.00000000", int64(7001), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(801)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:7001", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "3.00000000", service.SubsiteLedgerStatusFrozen, frozenAt.UTC(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9001)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
			WithArgs("3.00000000", "3.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "subsite-xfer:7:101:refA",
			Principal: decimal.NewFromInt(100), RatePercent: 3.0, FreezeHours: 72,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.True(t, res.Frozen)
		require.InDelta(t, 100.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 3.0, res.RebateAmount, 1e-9)
		require.Equal(t, int64(7001), res.AffiliateLedgerID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Lock #2: partial headroom caps principal and rebate cleanly (blocks wash loops)", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectAdvisoryAndOwnerLock(mock, 10, nil)
		expectLiveEligibility(mock, 7, 10, 101, true)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates`).
			WithArgs("redeem_code", "502").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		// External cash = 100, already rebated = 60 -> headroom = 40 < principal 100 -> rebate = 40 * 3% = 1.20.
		mock.ExpectQuery(`(?s)FROM payment_orders po`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("100.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("60.00000000"))
		expectTargetHeadroom(mock, 7, 10, 101, "0.00000000", "100.00000000", "0.00000000", "0.00000000")
		// FreezeHours == 0 -> routes immediately to subsite_wallets available_commission (history only on user_affiliates).
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
			WithArgs("1.20000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'.*'subsite'.*RETURNING id, frozen_until`).
			WithArgs(int64(10), "1.20000000", int64(101), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7002), nil))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates`).
			WithArgs(int64(7), int64(10), int64(101), "redeem_code", "502", "40.00000000", "3.0000", "1.20000000", int64(7002), nil).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(802)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:7002", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "1.20000000", service.SubsiteLedgerStatusThawed, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9002)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET available_commission = \$1,\s+debt_balance = \$2,\s+total_earned = \$3`).
			WithArgs("1.20000000", "0.00000000", "1.20000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceRedeemCode, SourceRefID: "502",
			Principal: decimal.NewFromInt(100), RatePercent: 3.0, FreezeHours: 0,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.False(t, res.Frozen)
		require.InDelta(t, 40.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 1.2, res.RebateAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Lock #2: zero headroom (commission-to-balance / affiliate-to-balance wash) accrues 0", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectAdvisoryAndOwnerLock(mock, 10, nil)
		expectLiveEligibility(mock, 7, 10, 101, true)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates`).
			WithArgs("sub_user_transfer", "wash-1").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`(?s)FROM payment_orders po`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("100.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("100.00000000"))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "wash-1",
			Principal: decimal.NewFromInt(23), RatePercent: 3.0, FreezeHours: 72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Zero(t, res.RebateAmount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Anti-race Step 3b: full concurrent clawback before rebate tx drives target headroom to 0 (zero rebate)", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectAdvisoryAndOwnerLock(mock, 10, nil)
		expectLiveEligibility(mock, 7, 10, 101, true)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates`).
			WithArgs("sub_user_transfer", "race-full-clawback").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		// Owner still has plenty of external cash headroom ($200).
		mock.ExpectQuery(`(?s)FROM payment_orders po`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("200.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		// Concurrent clawback ALREADY returned $100 between Tx 1 (transfer) and Tx 2 (accrual) -> targetOwnerNetFunded = 0!
		expectTargetHeadroom(mock, 7, 10, 101, "100.00000000", "0.00000000", "100.00000000", "0.00000000")
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "race-full-clawback",
			Principal: decimal.NewFromInt(100), RatePercent: 3.0, FreezeHours: 72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Zero(t, res.RebateAmount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Anti-race Step 3b: partial concurrent clawback clamps rebated principal to retained target net funded", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectAdvisoryAndOwnerLock(mock, 10, nil)
		expectLiveEligibility(mock, 7, 10, 101, true)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates`).
			WithArgs("sub_user_transfer", "race-partial-clawback").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`(?s)FROM payment_orders po`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("200.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		// $100 transferred, $40 already clawed back -> retained targetHeadroom = $60 -> rebate = 60 * 3% = $1.80.
		expectTargetHeadroom(mock, 7, 10, 101, "100.00000000", "0.00000000", "40.00000000", "0.00000000")
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("1.80000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'`).
			WithArgs(int64(10), "1.80000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7004), frozenAt))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "race-partial-clawback", "60.00000000", "3.0000", "1.80000000", int64(7004), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(804)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:7004", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "1.80000000", service.SubsiteLedgerStatusFrozen, frozenAt.UTC(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9004)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
			WithArgs("1.80000000", "1.80000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "race-partial-clawback",
			Principal: decimal.NewFromInt(100), RatePercent: 3.0, FreezeHours: 72,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.InDelta(t, 60.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 1.8, res.RebateAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("per-invitee cap clamps rebate AND scales recorded principal proportionally", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectAdvisoryAndOwnerLock(mock, 10, nil)
		expectLiveEligibility(mock, 7, 10, 101, true)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates`).
			WithArgs("sub_user_transfer", "cap-1").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`(?s)FROM payment_orders po`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("1000.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow("0.00000000"))
		expectTargetHeadroom(mock, 7, 10, 101, "1000.00000000", "0.00000000", "0.00000000", "0.00000000")
		// Cap = 20, existing = 5 -> remainingCap = 15 (< raw 1000 * 3% = 30) -> scaled principal = 500, rebate = 15.
		mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(amount\), 0\)::text FROM user_affiliate_ledger WHERE user_id = \$1 AND source_user_id = \$2 AND action = 'accrue'`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"existing"}).AddRow("5.00000000"))
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("15.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger`).
			WithArgs(int64(10), "15.00000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7003), frozenAt))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "cap-1", "500.00000000", "3.0000", "15.00000000", int64(7003), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(803)))
		mock.ExpectExec(`INSERT INTO subsite_wallets \(subsite_id\) VALUES \(\$1\) ON CONFLICT \(subsite_id\) DO NOTHING`).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:7003", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "15.00000000", service.SubsiteLedgerStatusFrozen, frozenAt.UTC(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9003)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
			WithArgs("15.00000000", "15.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "cap-1",
			Principal: decimal.NewFromInt(1000), RatePercent: 3.0, FreezeHours: 72, PerInviteeCap: 20.0,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.InDelta(t, 500.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 15.0, res.RebateAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepoClawback_Lock3_ProportionalAtomicReversalAndWaterfall(t *testing.T) {
	ctx := context.Background()

	t.Run("mixed Tier-1 + Tier-2 clawback reverses ONLY returnedAmount (debt_offset+owner_refunded), across LIFO rows and frozen->avail->balance waterfall", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		// User has balance=100, unsettled=0, ownerNetFunded=75, owner debt=5.
		// Clawback 95 -> refundable=75 (debt_offset=5, owner_refunded=70), forfeited=20.
		// Active subsite_owner_funding_rebates rows (LIFO):
		//   row 20 (newer): principal=60, rebate=1.80, ledger=200 -> full remaining reversed: 60 / 1.80 (clears frozen_until!)
		//   row 10 (older): principal=40, rebate=1.20, ledger=100 -> partial reversed: 15 / 0.45 (keeps frozen_until!)
		// Total rebate to claw back = 2.25.
		// Owner affiliate state: avail=0.50, frozen=1.00, history=3.00 -> frozenTake=1.00, availTake=0.50, balanceTake=0.75 (from users.balance!).
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		// Advisory lock FIRST, then L1 subsites(SHARE), L2 user_affiliates(owner=10) FOR UPDATE, L3 frozen affiliate SCL
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.5, 1.0, 3.0))
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		// Lock 1: subsite_wallets
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("5.00000000"))
		// Lock 2: users(10, 101)
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users\s+WHERE id IN \(\$1, \$2\) AND deleted_at IS NULL\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "100.00000000", int64(7), "user", "0.00000000"))
		// Idempotency check
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-lock3-1").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		// Limits
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("40.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("35.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		// Clawback balance mutations
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("95.00000000", int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE subsite_wallets\s+SET debt_balance = debt_balance - \$1`).
			WithArgs("5.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
			WithArgs("70.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-lock3-1", false, "95.00000000", "95.00000000", "5.00000000", "70.00000000", "20.00000000", "mixed clawback").
			WillReturnResult(sqlmock.NewResult(1, 1))

		// Lock #3 reversal inside the SAME tx (FOR UPDATE OF sofr on LEFT JOIN):
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates sofr\s+LEFT JOIN user_affiliate_ledger ual ON ual\.id = sofr\.affiliate_ledger_id.*ORDER BY sofr\.id DESC\s+FOR UPDATE OF sofr`).
			WithArgs(int64(7), int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "principal_amount", "rebate_amount", "reversed_principal", "reversed_rebate", "affiliate_ledger_id", "is_still_frozen", "wallet_target", "wallet_subsite_id"}).
				AddRow(int64(20), "60.00000000", "1.80000000", "0.00000000", "0.00000000", int64(200), true, "affiliate", nil).
				AddRow(int64(10), "40.00000000", "1.20000000", "0.00000000", "0.00000000", int64(100), true, "affiliate", nil))
		// Pre-reversal thaw returns 0
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		// Row 20: full remaining reversed (60 / 1.80) + clear frozen_until on ledger 200
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates\s+SET reversed_principal = \$1,\s+reversed_rebate = \$2`).
			WithArgs("60.00000000", "1.80000000", int64(20)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL.*WHERE id = \$1 AND user_id = \$2`).
			WithArgs(int64(200), int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Row 10: partial reversed (15 / 0.45), frozen_until stays intact
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates\s+SET reversed_principal = \$1,\s+reversed_rebate = \$2`).
			WithArgs("15.00000000", "0.45000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Remainder 0.75 clawed back from owner users.balance (50 + 70 - 0.75 = 119.25)
		mock.ExpectQuery(`(?s)UPDATE users\s+SET balance = balance - \$1.*WHERE id = \$2 AND deleted_at IS NULL\s+RETURNING balance::double precision`).
			WithArgs("0.75000000", int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(119.25))
		// Update user_affiliates: avail 0, frozen 0, history -2.25
		mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = \$2,\s+aff_frozen_quota = \$3`).
			WithArgs(int64(10), "0.00000000", "0.00000000", "2.25000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Insert refund_reversal ledger entry (-2.25, source_order_id = NULL)
		mock.ExpectExec(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'`).
			WithArgs(int64(10), "-2.25000000", int64(101), 119.25, "0.00000000", "0.00000000", "0.75000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID:      7,
			OwnerUserID:    10,
			ActorUserID:    10,
			TargetUserID:   101,
			Amount:         decimal.NewFromInt(95),
			Reason:         "mixed clawback",
			IdempotencyKey: "k-lock3-1",
		})
		require.NoError(t, err)
		require.InDelta(t, 5.0, res.DebtOffset, 1e-9)
		require.InDelta(t, 70.0, res.OwnerRefunded, 1e-9)
		require.InDelta(t, 20.0, res.ForfeitedAmount, 1e-9)
		require.InDelta(t, 2.25, res.RebateReversed, 1e-9)
		require.InDelta(t, 0.75, res.RebateBalanceDeducted, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("4-tier deduction order: thawed offline row drains aff_quota BEFORE unrelated aff_frozen_quota (prevents frozen laundering)", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		// Reversed offline row is already thawed (is_still_frozen=false, rebate=3.00).
		// Owner holds aff_quota=3.00 AND unrelated aff_frozen_quota=10.00 (from another invitee's 72h-frozen deposit).
		// Must take 3.00 from aff_quota and leave aff_frozen_quota=10.00 UNTOUCHED!
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(3.0, 10.0, 13.0))
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "100.00000000", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-4tier-thawed").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("100.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("100.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
			WithArgs("100.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-4tier-thawed", false, "100.00000000", "100.00000000", "0.00000000", "100.00000000", "0.00000000", "thawed row reversal").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates sofr\s+LEFT JOIN user_affiliate_ledger ual ON ual\.id = sofr\.affiliate_ledger_id.*FOR UPDATE OF sofr`).
			WithArgs(int64(7), int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "principal_amount", "rebate_amount", "reversed_principal", "reversed_rebate", "affiliate_ledger_id", "is_still_frozen", "wallet_target", "wallet_subsite_id"}).
				AddRow(int64(40), "100.00000000", "3.00000000", "0.00000000", "0.00000000", int64(400), false, "affiliate", nil))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates`).
			WithArgs("100.00000000", "3.00000000", int64(40)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
			WithArgs(int64(400), int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(150.0))
		// CRITICAL ASSERTION: aff_quota becomes 0.00, while unrelated aff_frozen_quota stays 10.00000000!
		mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = \$2,\s+aff_frozen_quota = \$3`).
			WithArgs(int64(10), "0.00000000", "10.00000000", "3.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'`).
			WithArgs(int64(10), "-3.00000000", int64(101), 150.0, "0.00000000", "10.00000000", "10.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
			Amount: decimal.NewFromInt(100), Reason: "thawed row reversal", IdempotencyKey: "k-4tier-thawed",
		})
		require.NoError(t, err)
		require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
		require.Zero(t, res.RebateBalanceDeducted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("4-tier deduction order: mixed frozen+thawed rows cascade ownFrozen -> aff_quota -> otherFrozen -> balance", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		// Row 20 (still frozen): principal=50, rebate=1.50 -> ownFrozenToClawback = 1.50.
		// Row 10 (already thawed): principal=50, rebate=1.50 -> thawed = 1.50.
		// Total rebate to reverse = 3.00.
		// Owner holds aff_quota=0.50, aff_frozen_quota=2.25 (1.50 own + 0.75 unrelated), history=5.00.
		// Exact 4-tier cascade:
		//   1) ownFrozenTake   = 1.50 (rem 1.50)
		//   2) availTake       = 0.50 (rem 1.00)
		//   3) otherFrozenTake = 0.75 (rem 0.25)
		//   4) balanceTake     = 0.25 (from owner users.balance)
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.5, 2.25, 5.0))
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "100.00000000", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-4tier-mixed").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("100.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("100.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
			WithArgs("100.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-4tier-mixed", false, "100.00000000", "100.00000000", "0.00000000", "100.00000000", "0.00000000", "mixed 4-tier").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates sofr\s+LEFT JOIN user_affiliate_ledger ual ON ual\.id = sofr\.affiliate_ledger_id.*FOR UPDATE OF sofr`).
			WithArgs(int64(7), int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "principal_amount", "rebate_amount", "reversed_principal", "reversed_rebate", "affiliate_ledger_id", "is_still_frozen", "wallet_target", "wallet_subsite_id"}).
				AddRow(int64(20), "50.00000000", "1.50000000", "0.00000000", "0.00000000", int64(200), true, "affiliate", nil).
				AddRow(int64(10), "50.00000000", "1.50000000", "0.00000000", "0.00000000", int64(100), false, "affiliate", nil))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates`).
			WithArgs("50.00000000", "1.50000000", int64(20)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
			WithArgs(int64(200), int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates`).
			WithArgs("50.00000000", "1.50000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
			WithArgs(int64(100), int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)UPDATE users\s+SET balance = balance - \$1.*WHERE id = \$2 AND deleted_at IS NULL\s+RETURNING balance::double precision`).
			WithArgs("0.25000000", int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(149.75))
		mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = \$2,\s+aff_frozen_quota = \$3`).
			WithArgs(int64(10), "0.00000000", "0.00000000", "3.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'`).
			WithArgs(int64(10), "-3.00000000", int64(101), 149.75, "0.00000000", "0.00000000", "2.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
			Amount: decimal.NewFromInt(100), Reason: "mixed 4-tier", IdempotencyKey: "k-4tier-mixed",
		})
		require.NoError(t, err)
		require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
		require.InDelta(t, 0.25, res.RebateBalanceDeducted, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("pure Tier-2 forfeiture (debt_offset=0, owner_refunded=0) NEVER reverses offline rebates", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT allow_online_balance_clawback FROM subsites WHERE id = $1`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"allow_online_balance_clawback"}).AddRow(false))
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		// Even when owner HAS a user_affiliates row with frozen quota, pure Tier-2 forfeit MUST NOT query/reverse subsite_owner_funding_rebates!
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(10.0, 5.0, 15.0))
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "60.00000000", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-tier2-only").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("60.00000000", int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-tier2-only", true, "0.00000000", "60.00000000", "0.00000000", "0.00000000", "60.00000000", "forfeit only").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
			ZeroOut: true, Reason: "forfeit only", IdempotencyKey: "k-tier2-only",
		})
		require.NoError(t, err)
		require.InDelta(t, 60.0, res.ForfeitedAmount, 1e-9)
		require.Zero(t, res.RebateReversed)
		require.Zero(t, res.RebateBalanceDeducted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("DisableSubsiteUserAndReclaimAtomic reverses proportional rebate in same tx", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 3.0, 3.0))
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, status, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "status", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", "active", nil, "user", "0.00000000").
				AddRow(int64(101), "100.00000000", "active", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_disable_reclaims`)).
			WithArgs(int64(7), "k-dr-rev-1").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectExec(`UPDATE users\s+SET status = \$1`).
			WithArgs(service.StatusDisabled, int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("100.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("100.00000000", int64(101), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
			WithArgs("100.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "dr:b:k-dr-rev-1", false, "100.00000000", "100.00000000", "0.00000000", "100.00000000", "0.00000000", "disable and reclaim").
			WillReturnResult(sqlmock.NewResult(1, 1))
		// Lock #3 reversal: 100 principal -> 3.00 frozen rebate reversed cleanly.
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates sofr\s+LEFT JOIN user_affiliate_ledger ual ON ual\.id = sofr\.affiliate_ledger_id.*ORDER BY sofr\.id DESC\s+FOR UPDATE OF sofr`).
			WithArgs(int64(7), int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "principal_amount", "rebate_amount", "reversed_principal", "reversed_rebate", "affiliate_ledger_id", "is_still_frozen", "wallet_target", "wallet_subsite_id"}).
				AddRow(int64(30), "100.00000000", "3.00000000", "0.00000000", "0.00000000", int64(300), true, "affiliate", nil))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates`).
			WithArgs("100.00000000", "3.00000000", int64(30)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
			WithArgs(int64(300), int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(150.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(10), "0.00000000", "0.00000000", "3.00000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'`).
			WithArgs(int64(10), "-3.00000000", int64(101), 150.0, "0.00000000", "0.00000000", "0.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_disable_reclaims`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-dr-rev-1", service.SubsiteDisableReclaimModeOwnerFunded, "disable and reclaim", "100.00000000", "100.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "100.00000000", "0.00000000").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.DisableSubsiteUserAndReclaimAtomic(ctx, service.SubsiteDisableAndReclaimAtomicInput{
			SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
			ReclaimMode: service.SubsiteDisableReclaimModeOwnerFunded, Reason: "disable and reclaim", IdempotencyKey: "k-dr-rev-1",
		})
		require.NoError(t, err)
		require.InDelta(t, 100.0, res.OwnerRefunded, 1e-9)
		require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
		require.Zero(t, res.RebateBalanceDeducted)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAffiliateRepo_NullOrderReversalSQLInOverviewAndThaw(t *testing.T) {
	overview := strings.Join(strings.Fields(affiliateUserOverviewSQL), " ")
	require.Contains(t, overview, "JOIN subsite_owner_funding_rebates sofr ON sofr.affiliate_ledger_id = ual.id")
	require.Contains(t, overview, "GREATEST(ual.amount - COALESCE(sofr.reversed_rebate, 0), 0)")
	require.Contains(t, overview, "action = 'refund_reversal' AND wallet_target = 'affiliate' AND source_order_id IS NULL")

	maturedSQL := strings.Join(strings.Fields(thawMaturedFrozenQuotaSQL), " ")
	lockedSQL := strings.Join(strings.Fields(thawLockedFrozenQuotaSQL), " ")
	require.Contains(t, maturedSQL, "sofr_matured AS ( SELECT COALESCE(SUM(GREATEST(mr.amount - COALESCE(sofr.reversed_rebate, 0), 0)), 0) AS amt")
	require.Contains(t, lockedSQL, "sofr_locked AS ( SELECT COALESCE(SUM(GREATEST(lr.amount - COALESCE(sofr.reversed_rebate, 0), 0)), 0) AS amt")
	require.Contains(t, maturedSQL, "unattributed_null_reversals AS")
	require.Contains(t, lockedSQL, "unattributed_null_reversals AS")
}

func TestAffiliateRepo_AccrueSubsiteOwnerOfflineRebate_CommissionAntiLoopGates(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	frozenAt := now.Add(72 * time.Hour)

	expectLocksAndLiveElig := func(mock sqlmock.Sqlmock, subsiteID, ownerID, targetID int64) {
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(ownerID).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(ownerID).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(subsiteID, "active"))
		mock.ExpectQuery(`SELECT inviter_id FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(ownerID).
			WillReturnRows(sqlmock.NewRows([]string{"inviter_id"}).AddRow(nil))
		mock.ExpectQuery(`(?s)SELECT 1\s+FROM subsites s\s+JOIN users u ON u\.id = \$3 AND u\.subsite_id = s\.id AND u\.deleted_at IS NULL\s+JOIN user_affiliates ua ON ua\.user_id = u\.id AND ua\.inviter_id = s\.owner_user_id\s+WHERE s\.id = \$1\s+AND s\.owner_user_id = \$2\s+AND s\.status = 'active'\s+AND s\.rebate_mode = 'hybrid'`).
			WithArgs(subsiteID, ownerID, targetID).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	}

	expectCommissionHeadroomQueries := func(
		mock sqlmock.Sqlmock,
		subsiteID, ownerID int64,
		currentRefID string,
		netEarned, transferAndNegAdj, netInviteExcess, withdrawals, commRedeemCodes, otherCommTransfers, legacyAlreadyRebated string,
	) {
		mock.ExpectQuery(`(?s)WITH earned AS .*other_comm_transfers AS .*scl\.funding_scope = 'commission'.*scl\.funding_scope <> 'balance'.*bal_sofr\.source_ref_id = scl\.source_ref_id.*legacy_unmatched_rebates AS .*FROM earned, transfer_and_neg_adj, net_invite_excess, withdrawals, comm_redeems, other_comm_transfers, legacy_unmatched_rebates`).
			WithArgs(subsiteID, ownerID, currentRefID).
			WillReturnRows(sqlmock.NewRows([]string{
				"net_earned", "transfer_and_neg_adj", "net_invite_excess",
				"withdrawals", "comm_redeems", "other_comm_transfers", "legacy_unmatched_rebates",
			}).AddRow(
				netEarned, transferAndNegAdj, netInviteExcess,
				withdrawals, commRedeemCodes, otherCommTransfers, legacyAlreadyRebated,
			))
	}

	expectCommissionActiveBackingQuery := func(
		mock sqlmock.Sqlmock,
		subsiteID int64,
		netEarned, transferAndNegAdj, netInviteExcess, withdrawals, commRedeemCodes, unrebatedCommTransfers string,
	) {
		mock.ExpectQuery(`(?s)WITH earned AS .*prior_comm_drop_reversals AS .*unrebated_comm_transfers AS .*sofr\.principal_amount - sofr\.reversed_principal.*scl\.funding_scope = 'commission'.*scl\.funding_scope <> 'balance'.*bal_sofr\.source_ref_id = scl\.source_ref_id.*FROM earned, transfer_and_neg_adj, net_invite_excess, withdrawals, comm_redeems, unrebated_comm_transfers`).
			WithArgs(subsiteID, service.SubsiteCommissionDropOwnerRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{
				"net_earned", "transfer_and_neg_adj", "net_invite_excess",
				"withdrawals", "comm_redeems", "unrebated_comm_transfers",
			}).AddRow(
				netEarned, transferAndNegAdj, netInviteExcess,
				withdrawals, commRedeemCodes, unrebatedCommTransfers,
			))
	}

	expectTargetHeadroom := func(mock sqlmock.Sqlmock, subsiteID, ownerID, targetID int64, transfer, redeem, clawback, targetRebated string) {
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(subsiteID, targetID).
			WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow(transfer))
		mock.ExpectQuery(`(?s)FROM redeem_codes\s+WHERE subsite_id = \$1\s+AND used_by = \$2`).
			WithArgs(subsiteID, targetID).
			WillReturnRows(sqlmock.NewRows([]string{"redeem"}).AddRow(redeem))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(subsiteID, targetID).
			WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow(clawback))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE subsite_id = \$1\s+AND owner_user_id = \$2\s+AND target_user_id = \$3`).
			WithArgs(subsiteID, ownerID, targetID).
			WillReturnRows(sqlmock.NewRows([]string{"net"}).AddRow(targetRebated))
	}

	t.Run("input validation rejects commission redeem_code, comm: spoof, and overlong ref before opening tx", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		for _, tc := range []service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			{SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101, FundingSource: "commission", SourceType: service.SubsiteOwnerRebateSourceRedeemCode, SourceRefID: "501", Principal: decimal.NewFromInt(100), RatePercent: 3.0},
			{SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101, FundingSource: "balance", SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "comm:spoof", Principal: decimal.NewFromInt(100), RatePercent: 3.0},
			{SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101, FundingSource: "commission", SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "comm:double", Principal: decimal.NewFromInt(100), RatePercent: 3.0},
			{SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101, FundingSource: "commission", SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: strings.Repeat("x", 124), Principal: decimal.NewFromInt(100), RatePercent: 3.0},
			{SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101, FundingSource: "bonus", SourceType: service.SubsiteOwnerRebateSourceSubUserTransfer, SourceRefID: "ref-1", Principal: decimal.NewFromInt(100), RatePercent: 3.0},
		} {
			res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, tc)
			require.NoError(t, err)
			require.False(t, res.Applied)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Gate (a)+(b)+(d): legitimate brand-new $35 subsite-xfer-comm transfer excludes own currentRefID and accrues exact $1.05 rebate", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:c35").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		// Real thawed earned=150 -> eligibleBase=150; excludes own currentRefID so otherCommTransfers=0 -> headroom=150 >= 35 -> $1.05 rebate!
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:101:c35", "150.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000")
		expectTargetHeadroom(mock, 7, 10, 101, "35.00000000", "0.00000000", "0.00000000", "0.00000000")
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1, updated_at = NOW\(\) WHERE user_id = \$2`).
			WithArgs("1.05000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'.*make_interval.*'subsite'.*RETURNING id, frozen_until`).
			WithArgs(int64(10), "1.05000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7101), frozenAt))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates.*ON CONFLICT \(source_type, source_ref_id\) DO NOTHING.*RETURNING id`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "comm:subsite-xfer-comm:7:101:c35", "35.00000000", "3.0000", "1.05000000", int64(7101), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(8101)))
		// WalletAlreadyLocked=true -> skips INSERT ON CONFLICT and FOR UPDATE!
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1$`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "115.00000000", "0.00000000", "150.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:7101", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "1.05000000", service.SubsiteLedgerStatusFrozen, frozenAt.UTC(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9101)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
			WithArgs("1.05000000", "151.05000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:c35",
			Principal:     decimal.NewFromInt(35),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.True(t, res.Frozen)
		require.InDelta(t, 35.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 1.05, res.RebateAmount, 1e-9)
		require.Equal(t, int64(7101), res.AffiliateLedgerID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("C1-1 Zombie headroom exploit blocked: prior clawed-back subsite-xfer-comm permanently consumes commission headroom", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 102)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:102:launder").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		// Earned $1000 thawed commission, transferred $1000 via subsite-xfer-comm:7:101:prior then clawed back to users[owner].balance
		// (sofr.reversed_principal = 1000 -> legacy=0, BUT subsite_commission_ledger retains the $1000 subsite-xfer-comm debit!).
		// Next attempt to transfer $1000 sees otherCommTransfers=1000 -> headroom = 0!
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:102:launder", "1000.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "1000.00000000", "0.00000000")
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 102,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:102:launder",
			Principal:     decimal.NewFromInt(1000),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Zero(t, res.RebateAmount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("C1-2 Commission-funded redeem codes subtract directly from commission headroom", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:after-redeem").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		// earned=100, commRedeemCodes=70 -> headroom=30 -> $100 transfer capped to $30 ($0.90 rebate)!
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:101:after-redeem", "100.00000000", "0.00000000", "0.00000000", "0.00000000", "70.00000000", "0.00000000", "0.00000000")
		expectTargetHeadroom(mock, 7, 10, 101, "100.00000000", "0.00000000", "0.00000000", "0.00000000")
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("0.90000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'`).
			WithArgs(int64(10), "0.90000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7112), frozenAt))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "comm:subsite-xfer-comm:7:101:after-redeem", "30.00000000", "3.0000", "0.90000000", int64(7112), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(8112)))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1$`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "0.00000000", "100.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:7112", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "0.90000000", service.SubsiteLedgerStatusFrozen, frozenAt.UTC(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9112)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
			WithArgs("0.90000000", "100.90000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:after-redeem",
			Principal:     decimal.NewFromInt(100),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.InDelta(t, 30.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 0.90, res.RebateAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("C1-3 Net invite_rebate_excess subtracts directly from commission headroom", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:after-excess").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		// earned=100, netInviteExcess=60 -> headroom=40 -> $100 transfer capped to $40 ($1.20 rebate)!
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:101:after-excess", "100.00000000", "0.00000000", "60.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000")
		expectTargetHeadroom(mock, 7, 10, 101, "100.00000000", "0.00000000", "0.00000000", "0.00000000")
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("1.20000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'`).
			WithArgs(int64(10), "1.20000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7113), frozenAt))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "comm:subsite-xfer-comm:7:101:after-excess", "40.00000000", "3.0000", "1.20000000", int64(7113), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(8113)))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1$`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "0.00000000", "100.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:7113", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "1.20000000", service.SubsiteLedgerStatusFrozen, frozenAt.UTC(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9113)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
			WithArgs("1.20000000", "101.20000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:after-excess",
			Principal:     decimal.NewFromInt(100),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.InDelta(t, 40.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 1.20, res.RebateAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Issue #491: High-markup / self-operated thawed commission earns full 3% rebate uncapped by platform_cost", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:full999").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		// Issue #491: netEarned=999.00 (high-markup or self-operated thawed commission) earns full 3% rebate ($29.97) with zero platform_cost cap.
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:101:full999", "999.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000")
		expectTargetHeadroom(mock, 7, 10, 101, "999.00000000", "0.00000000", "0.00000000", "0.00000000")
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("29.97000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'`).
			WithArgs(int64(10), "29.97000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7102), frozenAt))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "comm:subsite-xfer-comm:7:101:full999", "999.00000000", "3.0000", "29.97000000", int64(7102), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(8102)))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1$`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "0.00000000", "999.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:7102", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "29.97000000", service.SubsiteLedgerStatusFrozen, frozenAt.UTC(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9102)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
			WithArgs("29.97000000", "1028.97000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:full999",
			Principal:     decimal.NewFromInt(999),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.InDelta(t, 999.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 29.97, res.RebateAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Gate (a) Zero Rebate-on-Rebate: re-transferring thawed affiliate rebate yields 0 headroom", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:rebate-loop").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		// Already earned 100 real commission and transferred 100 via prior subsite-xfer-comm; the $3 affiliate rebate credit is excluded from netEarned -> headroom = 100 - 100 = 0!
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:101:rebate-loop", "100.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "100.00000000", "0.00000000")
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:rebate-loop",
			Principal:     decimal.NewFromInt(3),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Zero(t, res.RebateAmount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Gate (a) Zero thawed consumption commission short-circuits to 0 rebate", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:zero-thawed").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:101:zero-thawed", "0.00000000", "", "", "", "", "", "")
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:zero-thawed",
			Principal:     decimal.NewFromInt(100),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Gate (a) Withdrawals and transfer_to_balance subtract directly from commission headroom", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:outflows").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		// earned=200 -> eligibleBase=200; transfer_to_balance=80, non_rejected_withdrawals=90, others=0 -> headroom=30 -> rebate = 30 * 3% = 0.90!
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:101:outflows", "200.00000000", "80.00000000", "0.00000000", "90.00000000", "0.00000000", "0.00000000", "0.00000000")
		expectTargetHeadroom(mock, 7, 10, 101, "100.00000000", "0.00000000", "0.00000000", "0.00000000")
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("0.90000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'`).
			WithArgs(int64(10), "0.90000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7103), frozenAt))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "comm:subsite-xfer-comm:7:101:outflows", "30.00000000", "3.0000", "0.90000000", int64(7103), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(8103)))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = \$1$`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt", "earned"}).AddRow("0.00000000", "0.00000000", "0.00000000", "200.00000000"))
		mock.ExpectQuery(`(?s)INSERT INTO subsite_commission_ledger.*RETURNING id`).
			WithArgs(int64(7), service.SubsiteLedgerSourceSubsiteInviteRebate, "aff:accrue:7103", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "0.90000000", service.SubsiteLedgerStatusFrozen, frozenAt.UTC(), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9103)))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+total_earned = \$2`).
			WithArgs("0.90000000", "200.90000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:outflows",
			Principal:     decimal.NewFromInt(100),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.InDelta(t, 30.0, res.RebatedPrincipal, 1e-9)
		require.InDelta(t, 0.90, res.RebateAmount, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Gate (d) Atomic debt_balance > 0 under L4 wallet lock blocks commission rebate", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:debt").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("12.50000000"))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:debt",
			Principal:     decimal.NewFromInt(100),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Idempotency: duplicate comm: ref returns 0 cleanly", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:dup").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:dup",
			Principal:     decimal.NewFromInt(100),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Gate (c) Target retention & clawback race: concurrent full clawback clamps commission rebate to 0", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:race-clawback").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:101:race-clawback", "200.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000")
		// Transfer was 100, clawback already returned 100 -> targetOwnerNetFunded = 0 -> accrues 0!
		expectTargetHeadroom(mock, 7, 10, 101, "100.00000000", "0.00000000", "100.00000000", "0.00000000")
		mock.ExpectCommit()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:race-clawback",
			Principal:     decimal.NewFromInt(100),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Gate (c) Clawback reversal of commission-funded subsite-wallet rebate shrinks frozen scl atomically", func(t *testing.T) {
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
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 0.0, 3.0))
		mock.ExpectQuery(`SELECT id\s+FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND status = 'frozen'\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9101)))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`)).
			WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		mock.ExpectQuery(`SELECT id, balance::text, subsite_id, role, COALESCE\(subsite_pre_migration_balance, 0\)::text\s+FROM users`).
			WithArgs(int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "balance", "subsite_id", "role", "pre_mig"}).
				AddRow(int64(10), "50.00000000", nil, "user", "0.00000000").
				AddRow(int64(101), "100.00000000", int64(7), "user", "0.00000000"))
		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_offline_clawbacks`)).
			WithArgs(int64(7), "k-comm-rev-1").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`(?s)FROM media_billing_jobs`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"m", "g", "b", "p"}).AddRow(false, false, false, false))
		mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s`).
			WithArgs(int64(101)).WillReturnRows(sqlmock.NewRows([]string{"unsettled"}).AddRow("0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"transfer"}).AddRow("100.00000000"))
		mock.ExpectQuery(`(?s)FROM redeem_codes`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"uninvoiced", "invoiced"}).AddRow("0.00000000", "0.00000000"))
		mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
			WithArgs(int64(7), int64(101)).WillReturnRows(sqlmock.NewRows([]string{"clawback"}).AddRow("0.00000000"))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance - \$1`).
			WithArgs("100.00000000", int64(101), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE users\s+SET balance = balance \+ \$1`).
			WithArgs("100.00000000", int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_offline_clawbacks`)).
			WithArgs(int64(7), int64(101), int64(10), int64(10), "k-comm-rev-1", false, "100.00000000", "100.00000000", "0.00000000", "100.00000000", "0.00000000", "commission transfer clawback").
			WillReturnResult(sqlmock.NewResult(1, 1))
		// Lock #3 finds the commission-funded sofr row (wallet_target='subsite', wallet_subsite_id=7)
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates sofr\s+LEFT JOIN user_affiliate_ledger ual ON ual\.id = sofr\.affiliate_ledger_id.*FOR UPDATE OF sofr`).
			WithArgs(int64(7), int64(10), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "principal_amount", "rebate_amount", "reversed_principal", "reversed_rebate", "affiliate_ledger_id", "is_still_frozen", "wallet_target", "wallet_subsite_id"}).
				AddRow(int64(8101), "100.00000000", "3.00000000", "0.00000000", "0.00000000", int64(7101), true, "subsite", int64(7)))
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates`).
			WithArgs("100.00000000", "3.00000000", int64(8101)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE user_affiliate_ledger\s+SET frozen_until = NULL`).
			WithArgs(int64(7101), int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(150.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates`).
			WithArgs(int64(10), "0.00000000", "0.00000000", "3.00000000").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*'subsite'.*RETURNING id`).
			WithArgs(int64(10), "-3.00000000", int64(101), 150.0, "0.00000000", "0.00000000", "0.00000000", int64(7), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7201)))
		// reverseAffiliateRebateFromSubsiteWalletTx shrinks frozen scl row 9101 and marks it 'reversed' so thaw can never resurrect it!
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND source_ref_id = ANY\(\$2\)\s+AND status = 'frozen'\s+AND spread_amount > reversed_amount\s+ORDER BY id ASC\s+FOR UPDATE`).
			WithArgs(int64(7), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id", "source_ref_id", "spread_amount", "reversed_amount", "status"}).
				AddRow(int64(9101), "aff:accrue:7101", "3.00000000", "0.00000000", "frozen"))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1$`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt"}).AddRow("3.00000000", "50.00000000", "0.00000000"))
		mock.ExpectExec(`UPDATE subsite_commission_ledger SET reversed_amount = \$1, status = \$2 WHERE id = \$3`).
			WithArgs("3.00000000", service.SubsiteLedgerStatusReversed, int64(9101)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+available_commission = \$2,\s+debt_balance = \$3`).
			WithArgs("0.00000000", "50.00000000", "0.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(7), service.SubsiteLedgerSourceAffiliateRebateReversal, "aff:rev:7201", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "-3.00000000", "3.00000000", service.SubsiteLedgerStatusReversed, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		res, err := repo.ClawbackUserBalanceAtomic(ctx, service.SubsiteBalanceClawbackAtomicInput{
			SubsiteID: 7, OwnerUserID: 10, ActorUserID: 10, TargetUserID: 101,
			Amount: decimal.NewFromInt(100), Reason: "commission transfer clawback", IdempotencyKey: "k-comm-rev-1",
		})
		require.NoError(t, err)
		require.InDelta(t, 100.0, res.OwnerRefunded, 1e-9)
		require.InDelta(t, 3.0, res.RebateReversed, 1e-9)
		require.Zero(t, res.RebateBalanceDeducted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Concurrency idempotency: ON CONFLICT DO NOTHING on comm: insert rolls back cleanly with zero applied", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		expectLocksAndLiveElig(mock, 7, 10, 101)
		mock.ExpectQuery(`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = \$1 AND source_ref_id = \$2 LIMIT 1`).
			WithArgs("sub_user_transfer", "comm:subsite-xfer-comm:7:101:race-dup").
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"debt_balance"}).AddRow("0.00000000"))
		expectCommissionHeadroomQueries(mock, 7, 10, "subsite-xfer-comm:7:101:race-dup", "100.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000")
		expectTargetHeadroom(mock, 7, 10, 101, "100.00000000", "0.00000000", "0.00000000", "0.00000000")
		mock.ExpectExec(`UPDATE user_affiliates SET aff_history_quota = aff_history_quota \+ \$1`).
			WithArgs("3.00000000", int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'accrue'`).
			WithArgs(int64(10), "3.00000000", int64(101), 72, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "frozen_until"}).AddRow(int64(7109), frozenAt))
		// Conflict returns 0 rows -> transaction rolls back cleanly and returns Applied=false, err=nil!
		mock.ExpectQuery(`(?s)INSERT INTO subsite_owner_funding_rebates.*ON CONFLICT \(source_type, source_ref_id\) DO NOTHING.*RETURNING id`).
			WithArgs(int64(7), int64(10), int64(101), "sub_user_transfer", "comm:subsite-xfer-comm:7:101:race-dup", "100.00000000", "3.0000", "3.00000000", int64(7109), frozenAt).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))
		mock.ExpectRollback()

		res, err := repo.AccrueSubsiteOwnerOfflineRebate(ctx, service.AffiliateSubsiteOwnerOfflineRebateRepoInput{
			SubsiteID: 7, OwnerUserID: 10, TargetUserID: 101,
			FundingSource: "commission",
			SourceType:    service.SubsiteOwnerRebateSourceSubUserTransfer,
			SourceRefID:   "subsite-xfer-comm:7:101:race-dup",
			Principal:     decimal.NewFromInt(100),
			RatePercent:   3.0,
			FreezeHours:   72,
		})
		require.NoError(t, err)
		require.False(t, res.Applied)
		require.Zero(t, res.RebateAmount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Origin segregation: admin balance cash-drop strictly filters NOT LIKE 'comm:%' and ignores commission rebates", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("admin_balance_owner_revoke:9911", service.AdminBalanceOwnerRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		// Explicitly verify the SQL filters out commission-funded rows (NOT LIKE 'comm:%').
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE owner_user_id = \$1\s+AND source_ref_id NOT LIKE 'comm:%'`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"already"}).AddRow("0.00000000"))
		mock.ExpectCommit()

		detail, err := repo.ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(ctx, 10, 9911)
		require.NoError(t, err)
		require.Zero(t, detail.TotalReversed)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("M1 Commission-drop reconciliation claws back excess comm:% rebate via 3-tier subsite wallet waterfall", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("subsite_comm_drop_revoke:7:refund:ord-9001", service.SubsiteCommissionDropOwnerRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		// Active comm:% rebated principal = 100.
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE owner_user_id = \$1\s+AND subsite_id = \$2\s+AND source_type = 'sub_user_transfer'\s+AND source_ref_id LIKE 'comm:%'`).
			WithArgs(int64(10), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"already"}).AddRow("100.00000000"))
		mock.ExpectQuery(`SELECT id, status\s+FROM subsites\s+WHERE owner_user_id = \$1\s+AND status IN \('active', 'suspended', 'pending'\)\s+LIMIT 1\s+FOR SHARE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(int64(7), "active"))
		mock.ExpectQuery(`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = \$1 FOR UPDATE`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"aff_quota", "aff_frozen_quota", "aff_history_quota"}).AddRow(0.0, 0.0, 3.0))
		// Order refund dropped thawed earned commission from $100 to $60, plus $20 unrebated commission transfer -> backing = $40 -> excess = $60 ($1.80 rebate)!
		expectCommissionActiveBackingQuery(mock, 7, "60.00000000", "0.00000000", "0.00000000", "0.00000000", "0.00000000", "20.00000000")
		mock.ExpectQuery(`(?s)WITH matured_rows AS`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"net_matured"}).AddRow(0.0))
		// Lock active comm:% rows LIFO (row 8101: principal=100, rebate=3, wallet_target=subsite, subsite_id=7).
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates sofr\s+LEFT JOIN user_affiliate_ledger ual.*sofr\.source_ref_id LIKE 'comm:%'.*ORDER BY sofr\.id DESC\s+FOR UPDATE OF sofr`).
			WithArgs(int64(10), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "subsite_id", "target_user_id", "principal_amount", "rebate_amount",
				"reversed_principal", "reversed_rebate", "affiliate_ledger_id", "is_still_frozen", "wallet_target", "wallet_subsite_id",
			}).AddRow(int64(8101), int64(7), int64(101), "100.00000000", "3.00000000", "0.00000000", "0.00000000", int64(7101), true, "subsite", int64(7)))
		// Partial reversal of row 8101: 60 / 1.80 (frozen_until preserved for remaining 1.20!).
		mock.ExpectExec(`(?s)UPDATE subsite_owner_funding_rebates\s+SET reversed_principal = \$1,\s+reversed_rebate = \$2`).
			WithArgs("60.00000000", "1.80000000", int64(8101)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// L3 prelock matching affiliate scl rows BEFORE L4 subsite_wallets!
		mock.ExpectQuery(`(?s)FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND funding_scope = 'affiliate'\s+AND source_ref_id = ANY\(\$2\)`).
			WithArgs(int64(7), sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id", "source_ref_id", "spread_amount", "reversed_amount", "status"}).
				AddRow(int64(9101), "aff:accrue:7101", "3.00000000", "0.00000000", "frozen"))
		// L4 subsite_wallets reversal (frozen 3.00 -> 1.20, scl row 9101 reversed_amount -> 1.80, status stays frozen)
		mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`)).
			WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = \$1 FOR UPDATE`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"frozen", "avail", "debt"}).AddRow("3.00000000", "50.00000000", "0.00000000"))
		mock.ExpectExec(`UPDATE subsite_commission_ledger SET reversed_amount = \$1, status = \$2 WHERE id = \$3`).
			WithArgs("1.80000000", service.SubsiteLedgerStatusFrozen, int64(9101)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)UPDATE subsite_wallets\s+SET frozen_commission = \$1,\s+available_commission = \$2,\s+debt_balance = \$3`).
			WithArgs("1.20000000", "50.00000000", "0.00000000", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// L6 owner balance snapshot
		mock.ExpectQuery(`SELECT balance::double precision FROM users WHERE id = \$1 LIMIT 1`).
			WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(50.0))
		mock.ExpectExec(`(?s)UPDATE user_affiliates\s+SET aff_quota = \$2,\s+aff_frozen_quota = \$3`).
			WithArgs(int64(10), "0.00000000", "0.00000000", "1.80000000").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`(?s)INSERT INTO user_affiliate_ledger.*'refund_reversal'.*'subsite'.*RETURNING id`).
			WithArgs(int64(10), "-1.80000000", int64(101), 50.0, "0.00000000", "0.00000000", "1.20000000", int64(7), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7301)))
		mock.ExpectExec(`(?s)INSERT INTO subsite_commission_ledger`).
			WithArgs(int64(7), service.SubsiteLedgerSourceAffiliateRebateReversal, "aff:rev:7301", int64(101), nil, service.SubsiteCommissionFundingScopeAffiliate, "-1.80000000", "1.80000000", service.SubsiteLedgerStatusReversed, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectQuery(`(?s)INSERT INTO payment_audit_logs.*ON CONFLICT \(order_id, action\) DO NOTHING.*RETURNING id`).
			WithArgs("subsite_comm_drop_revoke:7:refund:ord-9001", service.SubsiteCommissionDropOwnerRebateAuditActionReversed, sqlmock.AnyArg()).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9921)))
		mock.ExpectCommit()

		detail, err := repo.ReverseSubsiteOwnerOfflineRebatesForCommissionDrop(ctx, 7, 10, "refund:ord-9001")
		require.NoError(t, err)
		require.Equal(t, int64(10), detail.OwnerUserID)
		require.InDelta(t, 60.0, detail.ExcessPrincipal, 1e-9)
		require.InDelta(t, 60.0, detail.ReversedPrincipal, 1e-9)
		require.InDelta(t, 1.80, detail.TotalReversed, 1e-9)
		require.InDelta(t, 1.80, detail.FrozenDeducted, 1e-9)
		require.Zero(t, detail.BalanceDeducted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("M1 Commission-drop idempotency replay and zero-active-rebates fast exit", func(t *testing.T) {
		// 1) Duplicate replay returns 0 immediately.
		repo, mock := newMockAffiliateRepo(t)
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("subsite_comm_drop_revoke:7:refund:ord-9001", service.SubsiteCommissionDropOwnerRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
		mock.ExpectCommit()

		detail, err := repo.ReverseSubsiteOwnerOfflineRebatesForCommissionDrop(ctx, 7, 10, "refund:ord-9001")
		require.NoError(t, err)
		require.Zero(t, detail.TotalReversed)
		require.NoError(t, mock.ExpectationsWereMet())

		// 2) Fast exit when owner has 0 active comm:% offline rebates.
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteOwnerOfflineRebateAdvisoryLockSQL)).
			WithArgs(int64(10)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT 1 FROM payment_audit_logs WHERE order_id = \$1 AND action = \$2 LIMIT 1`).
			WithArgs("subsite_comm_drop_revoke:7:refund:ord-9002", service.SubsiteCommissionDropOwnerRebateAuditActionReversed).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}))
		mock.ExpectQuery(`(?s)FROM subsite_owner_funding_rebates\s+WHERE owner_user_id = \$1\s+AND subsite_id = \$2\s+AND source_type = 'sub_user_transfer'\s+AND source_ref_id LIKE 'comm:%'`).
			WithArgs(int64(10), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"already"}).AddRow("0.00000000"))
		mock.ExpectCommit()

		detail, err = repo.ReverseSubsiteOwnerOfflineRebatesForCommissionDrop(ctx, 7, 10, "refund:ord-9002")
		require.NoError(t, err)
		require.Zero(t, detail.TotalReversed)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func adaptCommissionSQLForSQLite(pgSQL string) string {
	s := pgSQL
	s = strings.ReplaceAll(s, "GREATEST(", "MAX(")
	s = strings.ReplaceAll(s, "LEAST(", "MIN(")
	s = strings.ReplaceAll(s, "(pal.detail::jsonb->>'reversed_principal') ~ '^[0-9]+(\\.[0-9]+)?$'", "json_extract(pal.detail, '$.reversed_principal') IS NOT NULL")
	s = strings.ReplaceAll(s, "(pal.detail::jsonb->>'reversed_principal')::numeric", "CAST(json_extract(pal.detail, '$.reversed_principal') AS REAL)")
	s = strings.ReplaceAll(s, "(pal.detail::jsonb->>'subsite_id') = $1::text", "CAST(json_extract(pal.detail, '$.subsite_id') AS TEXT) = CAST($1 AS TEXT)")
	s = strings.ReplaceAll(s, "$1::text", "CAST($1 AS TEXT)")
	s = strings.ReplaceAll(s, "::text", "")
	s = strings.ReplaceAll(s, "::numeric", "")
	return s
}

func TestSubsiteOwnerCommissionSQL_ProvenanceAndClawbackPathIndependence(t *testing.T) {
	ctx := context.Background()

	openFixtureDB := func(t *testing.T) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		_, err = db.ExecContext(ctx, `
CREATE TABLE groups (id INTEGER PRIMARY KEY, subsite_id INTEGER);
CREATE TABLE subsite_commission_ledger (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    subsite_id INTEGER NOT NULL,
    group_id INTEGER,
    source_type TEXT NOT NULL,
    source_ref_id TEXT NOT NULL,
    funding_scope TEXT NOT NULL DEFAULT 'personal',
    platform_cost REAL NOT NULL DEFAULT 0,
    spread_amount REAL NOT NULL DEFAULT 0,
    reversed_amount REAL NOT NULL DEFAULT 0,
    status TEXT NOT NULL
);
CREATE TABLE subsite_withdrawal_requests (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    subsite_id INTEGER NOT NULL,
    amount REAL NOT NULL,
    status TEXT NOT NULL
);
CREATE TABLE redeem_codes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    subsite_id INTEGER NOT NULL,
    type TEXT NOT NULL,
    value REAL NOT NULL,
    source_ref TEXT NOT NULL
);
CREATE TABLE subsite_owner_funding_rebates (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    subsite_id INTEGER NOT NULL,
    owner_user_id INTEGER NOT NULL,
    target_user_id INTEGER NOT NULL,
    source_type TEXT NOT NULL,
    source_ref_id TEXT NOT NULL,
    principal_amount REAL NOT NULL,
    reversed_principal REAL NOT NULL DEFAULT 0
);
CREATE TABLE payment_audit_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id TEXT NOT NULL,
    action TEXT NOT NULL,
    detail TEXT NOT NULL
);
INSERT INTO groups (id, subsite_id) VALUES (1, NULL);
`)
		require.NoError(t, err)
		return db
	}

	evalHeadroom := func(t *testing.T, db *sql.DB, subsiteID, ownerID int64, currentRef string) decimal.Decimal {
		t.Helper()
		var a, c, d, e, f, g, h string
		err := db.QueryRowContext(ctx, adaptCommissionSQLForSQLite(subsiteOwnerCommissionHeadroomSQL), subsiteID, ownerID, currentRef).
			Scan(&a, &c, &d, &e, &f, &g, &h)
		require.NoError(t, err)
		base := parseAffiliateDecimal(a).Truncate(8)
		if base.IsNegative() {
			base = decimal.Zero
		}
		rem := base.Sub(parseAffiliateDecimal(c)).Sub(parseAffiliateDecimal(d)).Sub(parseAffiliateDecimal(e)).
			Sub(parseAffiliateDecimal(f)).Sub(parseAffiliateDecimal(g)).Sub(parseAffiliateDecimal(h)).Truncate(8)
		if rem.IsNegative() {
			return decimal.Zero
		}
		return rem
	}

	evalBacking := func(t *testing.T, db *sql.DB, subsiteID int64) decimal.Decimal {
		t.Helper()
		var a, c, d, e, f, g string
		err := db.QueryRowContext(ctx, adaptCommissionSQLForSQLite(subsiteOwnerCommissionBackingSQL),
			subsiteID, service.SubsiteCommissionDropOwnerRebateAuditActionReversed).
			Scan(&a, &c, &d, &e, &f, &g)
		require.NoError(t, err)
		base := parseAffiliateDecimal(a).Truncate(8)
		if base.IsNegative() {
			base = decimal.Zero
		}
		rem := base.Sub(parseAffiliateDecimal(c)).Sub(parseAffiliateDecimal(d)).Sub(parseAffiliateDecimal(e)).
			Sub(parseAffiliateDecimal(f)).Sub(parseAffiliateDecimal(g)).Truncate(8)
		if rem.IsNegative() {
			return decimal.Zero
		}
		return rem
	}

	t.Run("Issue #491: High-markup distributed and self-operated thawed commissions count in full while frozen and affiliate-rebate rows remain excluded", func(t *testing.T) {
		db := openFixtureDB(t)
		_, err := db.ExecContext(ctx, `
INSERT INTO groups (id, subsite_id) VALUES (2, 7);
-- High-markup distributed thawed commission: spread=500 > platform_cost=10 -> full $500 counts!
INSERT INTO subsite_commission_ledger (subsite_id, group_id, source_type, source_ref_id, funding_scope, platform_cost, spread_amount, reversed_amount, status)
VALUES (7, 1, 'usage', 'u:dist-high', 'personal', 10, 500, 0, 'thawed');
-- Self-operated thawed commission: group_id=2 (subsite_id=7), platform_cost=4, spread=96 -> full $96 counts!
INSERT INTO subsite_commission_ledger (subsite_id, group_id, source_type, source_ref_id, funding_scope, platform_cost, spread_amount, reversed_amount, status)
VALUES (7, 2, 'usage', 'u:selfop-thawed', 'personal', 4, 96, 0, 'thawed');
-- Frozen self-operated commission MUST NOT count yet.
INSERT INTO subsite_commission_ledger (subsite_id, group_id, source_type, source_ref_id, funding_scope, platform_cost, spread_amount, reversed_amount, status)
VALUES (7, 2, 'usage', 'u:selfop-frozen', 'personal', 4, 96, 0, 'frozen');
-- Thawed affiliate rebate credit MUST NOT count (zero rebate-on-rebate loop).
INSERT INTO subsite_commission_ledger (subsite_id, group_id, source_type, source_ref_id, funding_scope, platform_cost, spread_amount, reversed_amount, status)
VALUES (7, NULL, 'subsite_invite_rebate', 'aff:accrue:999', 'affiliate', 0, 50, 0, 'thawed');
`)
		require.NoError(t, err)
		require.Equal(t, "596.00000000", evalHeadroom(t, db, 7, 10, "subsite-xfer-comm:7:101:next").StringFixed(8))
		require.Equal(t, "596.00000000", evalBacking(t, db, 7).StringFixed(8))

		// Partial refund on self-operated row drops both headroom and backing symmetrically!
		_, err = db.ExecContext(ctx, `UPDATE subsite_commission_ledger SET reversed_amount = 36 WHERE source_ref_id = 'u:selfop-thawed'`)
		require.NoError(t, err)
		require.Equal(t, "560.00000000", evalHeadroom(t, db, 7, 10, "subsite-xfer-comm:7:101:next").StringFixed(8))
		require.Equal(t, "560.00000000", evalBacking(t, db, 7).StringFixed(8))
	})

	t.Run("Balance-funded transfers (new funding_scope=balance and legacy balance-rebated) are excluded while legacy unrebated transfers stay conservatively fenced", func(t *testing.T) {
		db := openFixtureDB(t)
		// $100 eligible thawed commission.
		_, err := db.ExecContext(ctx, `
INSERT INTO subsite_commission_ledger (subsite_id, group_id, source_type, source_ref_id, funding_scope, platform_cost, spread_amount, reversed_amount, status)
VALUES (7, 1, 'usage', 'u:1', 'personal', 200, 100, 0, 'thawed');
-- $100 new balance-funded transfer (funding_scope='balance', NO rebate row) -> MUST NOT eat commission headroom or backing.
INSERT INTO subsite_commission_ledger (subsite_id, source_type, source_ref_id, funding_scope, spread_amount, status)
VALUES (7, 'sub_user_transfer', 'subsite-xfer:7:101:bal-new', 'balance', -100, 'settled');
-- $40 legacy balance-funded transfer (funding_scope='personal' + matching non-comm sofr row) -> MUST NOT eat commission headroom or backing.
INSERT INTO subsite_commission_ledger (subsite_id, source_type, source_ref_id, funding_scope, spread_amount, status)
VALUES (7, 'sub_user_transfer', 'subsite-xfer:7:101:bal-legacy', 'personal', -40, 'settled');
INSERT INTO subsite_owner_funding_rebates (subsite_id, owner_user_id, target_user_id, source_type, source_ref_id, principal_amount, reversed_principal)
VALUES (7, 10, 101, 'sub_user_transfer', 'subsite-xfer:7:101:bal-legacy', 40, 0);
-- $35 commission-funded transfer with $35 active comm:% rebate.
INSERT INTO subsite_commission_ledger (subsite_id, source_type, source_ref_id, funding_scope, spread_amount, status)
VALUES (7, 'sub_user_transfer', 'subsite-xfer-comm:7:101:c35', 'commission', -35, 'settled');
INSERT INTO subsite_owner_funding_rebates (subsite_id, owner_user_id, target_user_id, source_type, source_ref_id, principal_amount, reversed_principal)
VALUES (7, 10, 101, 'sub_user_transfer', 'comm:subsite-xfer-comm:7:101:c35', 35, 0);
`)
		require.NoError(t, err)

		// Headroom for next transfer: 100 - 35 = 65 (both $100 new balance and $40 legacy balance excluded!).
		require.Equal(t, "65.00000000", evalHeadroom(t, db, 7, 10, "subsite-xfer-comm:7:101:next").StringFixed(8))

		// After a $1 commission refund leaves $99 eligible, backing MUST remain $99 (NOT $0!) -> $35 active rebate untouched.
		_, err = db.ExecContext(ctx, `UPDATE subsite_commission_ledger SET reversed_amount = 1 WHERE source_ref_id = 'u:1'`)
		require.NoError(t, err)
		require.Equal(t, "99.00000000", evalBacking(t, db, 7).StringFixed(8))

		// A legacy pre-provenance unrebated transfer (funding_scope='personal', no balance sofr) stays conservatively counted -> headroom drops by $20 (64 -> 44) and backing drops by $20 (99 -> 79).
		_, err = db.ExecContext(ctx, `
INSERT INTO subsite_commission_ledger (subsite_id, source_type, source_ref_id, funding_scope, spread_amount, status)
VALUES (7, 'sub_user_transfer', 'subsite-xfer:7:101:legacy-unknown', 'personal', -20, 'settled')`)
		require.NoError(t, err)
		require.Equal(t, "44.00000000", evalHeadroom(t, db, 7, 10, "subsite-xfer-comm:7:101:next").StringFixed(8))
		require.Equal(t, "79.00000000", evalBacking(t, db, 7).StringFixed(8))
	})

	t.Run("Clawed-back transfer T1 counts in full as unrebated outflow on refund (CodeRabbit 60/T1=100/T2=100(50) -> backing 0, reverse all 50)", func(t *testing.T) {
		db := openFixtureDB(t)
		_, err := db.ExecContext(ctx, `
-- Earned commission reduced from 200 to 60 by refund.
INSERT INTO subsite_commission_ledger (subsite_id, group_id, source_type, source_ref_id, funding_scope, platform_cost, spread_amount, reversed_amount, status)
VALUES (7, 1, 'usage', 'u:1', 'personal', 400, 200, 140, 'thawed');
-- T1 = 100 fully clawed back (principal=100, reversed_principal=100, NOT in payment_audit_logs as commission-drop).
INSERT INTO subsite_commission_ledger (subsite_id, source_type, source_ref_id, funding_scope, spread_amount, status)
VALUES (7, 'sub_user_transfer', 'subsite-xfer-comm:7:101:t1', 'commission', -100, 'settled');
INSERT INTO subsite_owner_funding_rebates (subsite_id, owner_user_id, target_user_id, source_type, source_ref_id, principal_amount, reversed_principal)
VALUES (7, 10, 101, 'sub_user_transfer', 'comm:subsite-xfer-comm:7:101:t1', 100, 100);
-- T2 = 100 with active rebate principal 50 (50 unrebated).
INSERT INTO subsite_commission_ledger (subsite_id, source_type, source_ref_id, funding_scope, spread_amount, status)
VALUES (7, 'sub_user_transfer', 'subsite-xfer-comm:7:102:t2', 'commission', -100, 'settled');
INSERT INTO subsite_owner_funding_rebates (subsite_id, owner_user_id, target_user_id, source_type, source_ref_id, principal_amount, reversed_principal)
VALUES (7, 10, 102, 'sub_user_transfer', 'comm:subsite-xfer-comm:7:102:t2', 50, 0);
`)
		require.NoError(t, err)
		// Unrebated = 100 (clawed-back T1) + 50 (unrebated T2) = 150; backing = max(60 - 150, 0) = 0 -> excess = 50 - 0 = 50!
		backing := evalBacking(t, db, 7)
		require.Equal(t, "0.00000000", backing.StringFixed(8))
		require.Equal(t, "50.00000000", decimal.NewFromInt(50).Sub(backing).StringFixed(8))
	})

	t.Run("Multi-step partial commission-drop reconciliations match single equivalent refund and stay idempotent on replay", func(t *testing.T) {
		simulateReconcile := func(t *testing.T, db *sql.DB, refTag string) decimal.Decimal {
			t.Helper()
			var activeRaw float64
			require.NoError(t, db.QueryRowContext(ctx, `SELECT COALESCE(SUM(MAX(principal_amount - reversed_principal, 0)), 0) FROM subsite_owner_funding_rebates WHERE subsite_id = 7 AND source_ref_id LIKE 'comm:%'`).Scan(&activeRaw))
			active := decimal.NewFromFloat(activeRaw).Truncate(8)
			backing := evalBacking(t, db, 7)
			excess := active.Sub(backing).Truncate(8)
			if !excess.IsPositive() {
				return decimal.Zero
			}
			// LIFO unwind matching ReverseSubsiteOwnerOfflineRebatesForCommissionDrop.
			rows, err := db.QueryContext(ctx, `SELECT id, principal_amount, reversed_principal FROM subsite_owner_funding_rebates WHERE subsite_id = 7 AND source_ref_id LIKE 'comm:%' AND reversed_principal < principal_amount ORDER BY id DESC`)
			require.NoError(t, err)
			type rRow struct {
				id       int64
				prin, rv float64
			}
			var list []rRow
			for rows.Next() {
				var it rRow
				require.NoError(t, rows.Scan(&it.id, &it.prin, &it.rv))
				list = append(list, it)
			}
			require.NoError(t, rows.Close())
			rem := excess
			for _, it := range list {
				if !rem.IsPositive() {
					break
				}
				avail := decimal.NewFromFloat(it.prin - it.rv).Truncate(8)
				take := decimal.Min(rem, avail)
				nextRev := decimal.NewFromFloat(it.rv).Add(take).Truncate(8)
				_, err = db.ExecContext(ctx, `UPDATE subsite_owner_funding_rebates SET reversed_principal = ? WHERE id = ?`, nextRev.InexactFloat64(), it.id)
				require.NoError(t, err)
				rem = rem.Sub(take)
			}
			_, err = db.ExecContext(ctx, `INSERT INTO payment_audit_logs (order_id, action, detail) VALUES (?, ?, ?)`,
				fmt.Sprintf("subsite_comm_drop_revoke:7:%s", refTag),
				service.SubsiteCommissionDropOwnerRebateAuditActionReversed,
				fmt.Sprintf(`{"subsite_id":7,"reversed_principal":"%s"}`, excess.StringFixed(8)),
			)
			require.NoError(t, err)
			return excess
		}

		seedScenario := func(t *testing.T) *sql.DB {
			db := openFixtureDB(t)
			_, err := db.ExecContext(ctx, `
INSERT INTO subsite_commission_ledger (subsite_id, group_id, source_type, source_ref_id, funding_scope, platform_cost, spread_amount, reversed_amount, status)
VALUES (7, 1, 'usage', 'u:1', 'personal', 400, 200, 0, 'thawed');
-- T1 = 100 (p=100), T2 = 100 (p=50, u=50)
INSERT INTO subsite_commission_ledger (subsite_id, source_type, source_ref_id, funding_scope, spread_amount, status)
VALUES (7, 'sub_user_transfer', 'subsite-xfer-comm:7:101:t1', 'commission', -100, 'settled'),
       (7, 'sub_user_transfer', 'subsite-xfer-comm:7:102:t2', 'commission', -100, 'settled');
INSERT INTO subsite_owner_funding_rebates (subsite_id, owner_user_id, target_user_id, source_type, source_ref_id, principal_amount, reversed_principal)
VALUES (7, 10, 101, 'sub_user_transfer', 'comm:subsite-xfer-comm:7:101:t1', 100, 0),
       (7, 10, 102, 'sub_user_transfer', 'comm:subsite-xfer-comm:7:102:t2', 50, 0);
`)
			require.NoError(t, err)
			return db
		}

		// Path A: Two partial refunds (200 -> 140 -> 110) + redundant replay at 110.
		dbMulti := seedScenario(t)
		_, err := dbMulti.ExecContext(ctx, `UPDATE subsite_commission_ledger SET reversed_amount = 60 WHERE source_ref_id = 'u:1'`)
		require.NoError(t, err)
		rev1 := simulateReconcile(t, dbMulti, "rf1")
		require.Equal(t, "60.00000000", rev1.StringFixed(8))

		_, err = dbMulti.ExecContext(ctx, `UPDATE subsite_commission_ledger SET reversed_amount = 90 WHERE source_ref_id = 'u:1'`)
		require.NoError(t, err)
		rev2 := simulateReconcile(t, dbMulti, "rf2")
		require.Equal(t, "30.00000000", rev2.StringFixed(8))

		// Re-running reconciliation at unchanged E=110 with a new ref MUST reverse 0 (idempotent!).
		revReplay := simulateReconcile(t, dbMulti, "rf-noop")
		require.Equal(t, "0.00000000", revReplay.StringFixed(8))

		// Path B: Single equivalent refund (200 -> 110).
		dbSingle := seedScenario(t)
		_, err = dbSingle.ExecContext(ctx, `UPDATE subsite_commission_ledger SET reversed_amount = 90 WHERE source_ref_id = 'u:1'`)
		require.NoError(t, err)
		revSingle := simulateReconcile(t, dbSingle, "rf-single")
		require.Equal(t, "90.00000000", revSingle.StringFixed(8))
		require.Equal(t, revSingle.StringFixed(8), rev1.Add(rev2).StringFixed(8))

		// Both paths end with exact active principal: T1=60, T2=0!
		for name, db := range map[string]*sql.DB{"multi": dbMulti, "single": dbSingle} {
			var t1Active, t2Active float64
			require.NoError(t, db.QueryRowContext(ctx, `SELECT principal_amount - reversed_principal FROM subsite_owner_funding_rebates WHERE source_ref_id = 'comm:subsite-xfer-comm:7:101:t1'`).Scan(&t1Active), name)
			require.NoError(t, db.QueryRowContext(ctx, `SELECT principal_amount - reversed_principal FROM subsite_owner_funding_rebates WHERE source_ref_id = 'comm:subsite-xfer-comm:7:102:t2'`).Scan(&t2Active), name)
			require.InDelta(t, 60.0, t1Active, 1e-9, name)
			require.InDelta(t, 0.0, t2Active, 1e-9, name)
		}
	})
}
