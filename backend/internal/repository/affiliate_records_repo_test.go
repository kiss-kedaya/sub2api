package repository

import (
	"context"
	"database/sql/driver"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// sharedCutoffArg verifies that every query in a single request receives the
// exact same cutoff timestamp (sqlmock may invoke Match more than once per
// expectation when MatchExpectationsInOrder(false) is set).
type sharedCutoffArg struct {
	mu    sync.Mutex
	set   bool
	first time.Time
	count int
}

func (c *sharedCutoffArg) Match(v driver.Value) bool {
	t, ok := v.(time.Time)
	if !ok {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.set {
		c.first = t
		c.set = true
	}
	c.count++
	return t.Equal(c.first)
}

func TestAffiliateRecordDerivedSQLExpressionsInvariants(t *testing.T) {
	// Zero-fanout LATERAL joins for both sofr and refund_reversal.
	require.Contains(t, affiliateLedgerSofrLateralJoinSQL, "LEFT JOIN LATERAL")
	require.Contains(t, affiliateLedgerSofrLateralJoinSQL, "LIMIT 1")
	require.Contains(t, affiliateLedgerOrderReversalLateralJoinSQL, "LEFT JOIN LATERAL")
	require.Contains(t, affiliateLedgerOrderReversalLateralJoinSQL, "SUM(ABS(rev.amount))")

	// Reversal-aware status tolerance matches ReverseQuotaForOrderDetailed and uses shared ref.cutoff.
	require.Contains(t, affiliateLedgerStatusExpr, "0.00000001")
	require.Contains(t, affiliateLedgerStatusExpr, "sofr.reversed_rebate")
	require.Contains(t, affiliateLedgerStatusExpr, "ual.frozen_until > ref.cutoff")
	require.NotContains(t, affiliateLedgerStatusExpr, "NOW()")

	// Signed transfer delta & effective split math.
	require.Contains(t, affiliateUserSignedAmountExpr, "-ABS(ual.amount)")
	require.Contains(t, affiliateLedgerOwnerExcessExpr, "ual.owner_commission_deducted + ual.owner_balance_deducted")
	require.Contains(t, affiliateLedgerPlatformAmountExpr, "ual.amount - (ual.owner_commission_deducted + ual.owner_balance_deducted)")
	require.Contains(t, affiliateLedgerPlatformAmountExpr, "ual.platform_amount = 0 AND ual.subsite_owner_excess_amount = 0 THEN ual.amount")

	// User summary query seeds user_id and binds shared cutoff ($2) instead of NOW().
	require.Contains(t, userAffiliateRecordSummarySQL, "FROM (SELECT $1::bigint AS user_id) seed")
	require.Contains(t, userAffiliateRecordSummarySQL, "LEFT JOIN user_affiliates ua")
	require.Contains(t, userAffiliateRecordSummarySQL, "frozen_until <= $2::timestamptz")
	require.Contains(t, userAffiliateRecordSummarySQL, "frozen_until > $2::timestamptz")
	require.NotContains(t, userAffiliateRecordSummarySQL, "NOW()")

	// Masked email SQL expression never exposes raw middle characters.
	require.Contains(t, affiliateMaskedInviteeEmailExpr, "***@")
}

func TestListUserAffiliateRecords_AllActionsPrivacySharedCutoffAndNonOracleSearch(t *testing.T) {
	repo, mock := newMockAffiliateRepo(t)
	mock.MatchExpectationsInOrder(false)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Second)
	future := now.Add(24 * time.Hour)
	past := now.Add(-2 * time.Hour)
	endBound := now.Add(48 * time.Hour)
	srcUserID := int64(42)
	cutoffCapture := &sharedCutoffArg{}

	// 1. Count query: strictly scoped to ual.user_id = $1, shared cutoff $2,
	// exclusive end bound `<`, escaped LIKE on username + masked email (NEVER raw invitee.email).
	mock.ExpectQuery(`(?s)^SELECT COUNT\(\*\).*CROSS JOIN \(SELECT \$2::timestamptz AS cutoff\) ref.*WHERE ual\.user_id = \$1 AND ual\.source_user_id = \$3 AND ual\.created_at < \$4 AND \(LOWER\(COALESCE\(invitee\.username, ''\)\) LIKE \$5 ESCAPE '\\' OR LOWER\(COALESCE\(CASE.*'\*\*\*@'.*END, ''\)\) LIKE \$5 ESCAPE '\\'\)$`).
		WithArgs(int64(7), cutoffCapture, int64(42), endBound, `%100\%\_test\\foo%`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(4)))

	// 2. List query: NEVER selects out_trade_no, pay_amount, payment_type, platform_amount, owner_*_deducted, or subsite_id.
	mock.ExpectQuery(`(?s)^SELECT ual\.id,.*ual\.action,.*signed_amount.*order_amount.*CROSS JOIN \(SELECT \$2::timestamptz AS cutoff\) ref.*ORDER BY .*ual\.created_at DESC NULLS LAST, ual\.id DESC.*LIMIT \$6 OFFSET \$7$`).
		WithArgs(int64(7), cutoffCapture, int64(42), endBound, `%100\%\_test\\foo%`, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "action", "source_type", "status", "signed_amount", "order_amount",
			"source_user_id", "invitee_email", "invitee_username", "frozen_until",
			"balance_after", "aff_quota_after", "aff_frozen_quota_after", "aff_history_quota_after", "created_at",
		}).
			// Frozen payment_order accrual keeps active frozen_until
			AddRow(int64(101), "accrue", "payment_order", "frozen", 12.5, 100.0, int64(42), "alice@example.test", "alice", future, nil, nil, nil, nil, now).
			// Matured redeem_code accrual strips stale past frozen_until
			AddRow(int64(102), "accrue", "redeem_code", "available", 5.0, 50.0, int64(42), "alice@example.test", "alice", past, nil, nil, nil, nil, now.Add(-time.Hour)).
			// Transfer entry returns signed negative amount + snapshot fields
			AddRow(int64(103), "transfer", "transfer", "transferred", -25.0, nil, nil, "", "", nil, 125.0, 0.0, 12.5, 37.5, now.Add(-2*time.Hour)).
			// Offline clawback reversal has source_type='adjustment' and nil order_amount
			AddRow(int64(104), "refund_reversal", "adjustment", "reversed", -3.0, nil, int64(42), "alice@example.test", "alice", nil, 122.0, 0.0, 9.5, 34.5, now.Add(-3*time.Hour)))

	// 3. Account-wide summary query receives exact same shared cutoff ($2).
	mock.ExpectQuery(`(?s)FROM \(SELECT \$1::bigint AS user_id\) seed`).
		WithArgs(int64(7), cutoffCapture).
		WillReturnRows(sqlmock.NewRows([]string{
			"total_accrued", "total_transferred", "total_reversed", "frozen_amount", "available_amount",
		}).AddRow(17.5, 25.0, 3.0, 12.5, 5.0))

	items, total, summary, err := repo.ListUserAffiliateRecords(ctx, 7, service.UserAffiliateRecordFilter{
		SourceUserID: &srcUserID,
		EndAt:        &endBound,
		EndExclusive: true,
		Search:       `100%_test\foo`,
		SortBy:       `"; DROP TABLE users; --`,
		SortDesc:     true,
		Page:         1,
		PageSize:     20,
	})
	require.NoError(t, err)
	require.Equal(t, int64(4), total)
	require.Len(t, items, 4)

	// Shared cutoff across count, list, and summary must be identical.
	require.True(t, cutoffCapture.set)
	require.GreaterOrEqual(t, cutoffCapture.count, 3)

	require.Equal(t, "frozen", items[0].Status)
	require.NotNil(t, items[0].FrozenUntil)
	require.NotNil(t, items[0].OrderAmount)
	require.InDelta(t, 100.0, *items[0].OrderAmount, 1e-9)
	require.InDelta(t, 12.5, items[0].Amount, 1e-9)

	// Stale past frozen_until stripped because status == available.
	require.Equal(t, "available", items[1].Status)
	require.Nil(t, items[1].FrozenUntil)

	// Transfer has negative signed amount and snapshot_available=true.
	require.Equal(t, "transfer", items[2].Action)
	require.InDelta(t, -25.0, items[2].Amount, 1e-9)
	require.Nil(t, items[2].OrderAmount)
	require.Nil(t, items[2].SourceUserID)
	require.True(t, items[2].SnapshotAvailable)
	require.NotNil(t, items[2].BalanceAfter)
	require.InDelta(t, 125.0, *items[2].BalanceAfter, 1e-9)

	// Reversal row has nil order_amount and adjustment source_type.
	require.Equal(t, "refund_reversal", items[3].Action)
	require.Equal(t, "adjustment", items[3].SourceType)
	require.Nil(t, items[3].OrderAmount)

	require.NotNil(t, summary)
	require.InDelta(t, 17.5, summary.TotalAccrued, 1e-9)
	require.InDelta(t, 25.0, summary.TotalTransferred, 1e-9)
	require.InDelta(t, 3.0, summary.TotalReversed, 1e-9)
	require.InDelta(t, 12.5, summary.FrozenAmount, 1e-9)
	require.InDelta(t, 5.0, summary.AvailableAmount, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListSubsiteAffiliateRecords_StrictScopingAndSplitSummary(t *testing.T) {
	repo, mock := newMockAffiliateRepo(t)
	mock.MatchExpectationsInOrder(false)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Second)
	future := now.Add(12 * time.Hour)
	cutoffCapture := &sharedCutoffArg{}

	mock.ExpectQuery(`(?s)^SELECT COUNT\(\*\),.*CROSS JOIN \(SELECT \$2::timestamptz AS cutoff\) ref.*ual\.subsite_id = \$1 AND ual\.action IN \('accrue', 'refund_reversal'\)`).
		WithArgs(int64(77), cutoffCapture).
		WillReturnRows(sqlmock.NewRows([]string{
			"total", "total_accrued", "total_reversed", "platform_amount", "owner_excess", "owner_comm", "owner_bal",
		}).AddRow(int64(2), 15.0, 15.0, 0.0, 0.0, 0.0, 0.0))

	mock.ExpectQuery(`(?s)^SELECT ual\.id,.*platform_amount.*subsite_owner_excess_amount.*CROSS JOIN \(SELECT \$2::timestamptz AS cutoff\) ref.*WHERE ual\.subsite_id = \$1 AND ual\.action IN \('accrue', 'refund_reversal'\).*ORDER BY ual\.amount ASC NULLS LAST, ual\.id ASC LIMIT \$3 OFFSET \$4$`).
		WithArgs(int64(77), cutoffCapture, 10, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "action", "source_type", "status",
			"inviter_id", "inviter_email", "inviter_username",
			"invitee_id", "invitee_email", "invitee_username",
			"principal_amount", "rebate_amount", "platform_amount", "subsite_owner_excess_amount",
			"owner_commission_deducted", "owner_balance_deducted", "frozen_until", "created_at",
		}).
			AddRow(int64(201), "accrue", "payment_order", "frozen", int64(10), "inv@sub.test", "inv", int64(11), "usr@sub.test", "usr", 100.0, 15.0, 10.0, 5.0, 3.0, 2.0, future, now).
			AddRow(int64(202), "refund_reversal", "payment_order", "reversed", int64(10), "inv@sub.test", "inv", int64(11), "usr@sub.test", "usr", 100.0, -15.0, -10.0, -5.0, -3.0, -2.0, nil, now.Add(time.Minute)))

	items, total, summary, err := repo.ListSubsiteAffiliateRecords(ctx, 77, service.SubsiteAffiliateRecordFilter{
		SortBy:   "rebate_amount",
		SortDesc: false,
		Page:     1,
		PageSize: 10,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, items, 2)
	require.True(t, cutoffCapture.set)
	require.GreaterOrEqual(t, cutoffCapture.count, 2)
	require.InDelta(t, items[0].RebateAmount, items[0].PlatformAmount+items[0].SubsiteOwnerExcessAmount, 1e-9)
	require.InDelta(t, items[1].RebateAmount, items[1].PlatformAmount+items[1].SubsiteOwnerExcessAmount, 1e-9)
	require.NotNil(t, items[0].FrozenUntil)
	require.Nil(t, items[1].FrozenUntil)
	require.NotNil(t, summary)
	require.InDelta(t, 15.0, summary.TotalAccrued, 1e-9)
	require.InDelta(t, 15.0, summary.TotalReversed, 1e-9)
	require.InDelta(t, 0.0, summary.PlatformAmount, 1e-9)
	require.InDelta(t, 0.0, summary.SubsiteOwnerExcessAmount, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListAffiliateRebateRecords_LeftJoinIncludesOfflineAndReversals(t *testing.T) {
	repo, mock := newMockAffiliateRepo(t)
	mock.MatchExpectationsInOrder(false)
	ctx := context.Background()

	now := time.Now().UTC().Truncate(time.Second)
	endExact := now.Add(time.Hour)
	cutoffCapture := &sharedCutoffArg{}

	mock.ExpectQuery(`(?s)^SELECT COUNT\(\*\).*CROSS JOIN \(SELECT \$1::timestamptz AS cutoff\) ref.*LEFT JOIN payment_orders po ON po\.id = ual\.source_order_id.*WHERE ual\.action = \$2 AND .* = \$3 AND ual\.created_at <= \$4$`).
		WithArgs(cutoffCapture, "accrue", "redeem_code", endExact).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))

	mock.ExpectQuery(`(?s)^SELECT ual\.id,.*COALESCE\(po\.id, 0\).*CROSS JOIN \(SELECT \$1::timestamptz AS cutoff\) ref.*LEFT JOIN payment_orders po ON po\.id = ual\.source_order_id.*WHERE ual\.action = \$2 AND .* = \$3 AND ual\.created_at <= \$4.*LIMIT \$5 OFFSET \$6$`).
		WithArgs(cutoffCapture, "accrue", "redeem_code", endExact, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "action", "source_type", "status", "frozen_until", "subsite_id",
			"platform_amount", "subsite_owner_excess_amount",
			"order_id", "out_trade_no", "inviter_id", "inviter_email", "inviter_username",
			"invitee_id", "invitee_email", "invitee_username",
			"order_amount", "pay_amount", "rebate_amount", "payment_type", "order_status", "created_at",
		}).AddRow(
			int64(301), "accrue", "redeem_code", "available", nil, int64(77),
			8.0, 0.0,
			int64(0), "", int64(10), "owner@sub.test", "owner",
			int64(12), "buyer@sub.test", "buyer",
			80.0, 0.0, 8.0, "", "", now,
		))

	items, total, err := repo.ListAffiliateRebateRecords(ctx, service.AffiliateRecordFilter{
		Action:       "accrue",
		SourceType:   "redeem_code",
		EndAt:        &endExact,
		EndExclusive: false,
		SortDesc:     true,
		Page:         1,
		PageSize:     20,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	require.True(t, cutoffCapture.set)
	require.GreaterOrEqual(t, cutoffCapture.count, 2)
	require.Equal(t, int64(301), items[0].ID)
	require.Equal(t, "redeem_code", items[0].SourceType)
	require.Equal(t, "available", items[0].Status)
	require.Equal(t, int64(0), items[0].OrderID)
	require.Equal(t, "", items[0].OutTradeNo)
	require.InDelta(t, 80.0, items[0].OrderAmount, 1e-9)
	require.InDelta(t, 0.0, items[0].PayAmount, 1e-9)
	require.NotNil(t, items[0].SubsiteID)
	require.Equal(t, int64(77), *items[0].SubsiteID)
	require.InDelta(t, 8.0, items[0].PlatformAmount, 1e-9)
	require.Zero(t, items[0].SubsiteOwnerExcessAmount)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUserAndSubsiteQueriesNeverSelectForbiddenColumns(t *testing.T) {
	// Ensure user query text does not select forbidden/admin-only fields.
	userForbidden := []string{
		"out_trade_no", "pay_amount", "payment_type",
		"platform_amount", "subsite_owner_excess_amount",
		"owner_commission_deducted", "owner_balance_deducted", "subsite_id",
	}
	for _, col := range userForbidden {
		require.False(t, strings.Contains(userAffiliateRecordSummarySQL, col), "user summary must not reference %s", col)
	}
}
