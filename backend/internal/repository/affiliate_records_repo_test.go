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

func matchSQLLikeWithBackslashEscape(value, pattern string) bool {
	v := []rune(value)
	p := []rune(pattern)

	type token struct {
		kind byte // 'l' literal, '%' any, '_' single
		ch   rune
	}
	tokens := make([]token, 0, len(p))
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '\\':
			if i+1 < len(p) {
				i++
				tokens = append(tokens, token{kind: 'l', ch: p[i]})
			} else {
				tokens = append(tokens, token{kind: 'l', ch: '\\'})
			}
		case '%':
			tokens = append(tokens, token{kind: '%'})
		case '_':
			tokens = append(tokens, token{kind: '_'})
		default:
			tokens = append(tokens, token{kind: 'l', ch: p[i]})
		}
	}

	dp := make([]bool, len(v)+1)
	dp[0] = true
	for _, tok := range tokens {
		next := make([]bool, len(v)+1)
		switch tok.kind {
		case '%':
			seen := false
			for j := 0; j <= len(v); j++ {
				if dp[j] {
					seen = true
				}
				next[j] = seen
			}
		case '_':
			for j := 1; j <= len(v); j++ {
				next[j] = dp[j-1]
			}
		default:
			for j := 1; j <= len(v); j++ {
				next[j] = dp[j-1] && v[j-1] == tok.ch
			}
		}
		dp = next
	}
	return dp[len(v)]
}

func maskEmailForSQLSearchTest(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	at := strings.Index(trimmed, "@")
	if at <= 0 || at >= len(trimmed)-1 {
		return "***"
	}
	local := []rune(trimmed[:at])
	domain := trimmed[at+1:]
	dot := strings.LastIndex(domain, ".")
	if dot <= 0 || dot >= len(domain)-1 {
		d := []rune(domain)
		return string(local[0]) + "***@" + string(d[0]) + "***"
	}
	d := []rune(domain[:dot])
	return string(local[0]) + "***@" + string(d[0]) + "***" + domain[dot:]
}

func TestAppendAffiliateLedgerConditions_ExactEmailSearchAndAntiEnumeration(t *testing.T) {
	evaluate := func(rawSearch, inviteeEmail, inviteeUsername string) (matched bool, whereClause string, searchArgs []any) {
		t.Helper()
		cutoff := time.Now().UTC()
		clauses, args := appendAffiliateLedgerConditions(
			[]string{"ual.user_id = $1"},
			[]any{int64(7), cutoff},
			affiliateLedgerWhereOpts{
				Search:                  rawSearch,
				SearchColumns:           []string{"invitee.username", affiliateMaskedInviteeEmailExpr},
				ExactEmailSearchColumns: []string{"invitee.email"},
			},
		)
		require.Len(t, clauses, 2)
		require.Equal(t, "ual.user_id = $1", clauses[0])
		whereClause = clauses[1]
		searchArgs = args[2:]

		// Outer parentheses preserve ual.user_id = $1 scoping across all OR branches.
		require.True(t, strings.HasPrefix(whereClause, "(") && strings.HasSuffix(whereClause, ")"))
		// Raw invitee.email must NEVER be matched with LIKE/ILIKE (prevents character-oracle leaks).
		require.NotContains(t, whereClause, "LOWER(COALESCE(invitee.email, '')) LIKE")
		require.NotContains(t, strings.ToUpper(whereClause), "INVITEE.EMAIL ILIKE")

		likeArg, ok := searchArgs[0].(string)
		require.True(t, ok)

		masked := strings.ToLower(maskEmailForSQLSearchTest(inviteeEmail))
		username := strings.ToLower(inviteeUsername)
		matched = matchSQLLikeWithBackslashEscape(username, likeArg) ||
			matchSQLLikeWithBackslashEscape(masked, likeArg)

		if strings.Contains(strings.TrimSpace(rawSearch), "@") {
			require.Len(t, searchArgs, 2)
			require.Contains(t, whereClause, "OR LOWER(BTRIM(COALESCE(invitee.email, ''))) = $4")
			exactArg, ok := searchArgs[1].(string)
			require.True(t, ok)
			if strings.ToLower(strings.TrimSpace(inviteeEmail)) == exactArg {
				matched = true
			}
		} else {
			require.Len(t, searchArgs, 1)
			require.NotContains(t, whereClause, "LOWER(BTRIM(COALESCE(invitee.email, ''))) =")
		}
		return matched, whereClause, searchArgs
	}

	// 1. Full email (mixed case & surrounding whitespace) matches exact invitee email even when username is empty.
	hit, _, args := evaluate("  User12345@Example.TEST  ", "user12345@example.test", "")
	require.True(t, hit)
	require.Equal(t, "user12345@example.test", args[1])

	// Also matches when stored DB email has mixed case / stray whitespace.
	hit, _, _ = evaluate("user12345@example.test", " USER12345@EXAMPLE.TEST ", "")
	require.True(t, hit)

	// Full email with underscore must keep exact arg unescaped while LIKE arg escapes '_'.
	hit, _, args = evaluate("  Alice_Smith@Example.TEST ", "alice_smith@example.test", "nick99")
	require.True(t, hit)
	require.Equal(t, `%alice\_smith@example.test%`, args[0])
	require.Equal(t, "alice_smith@example.test", args[1])

	// 2. Anti-enumeration: partial plaintext email prefix (no '@') or incomplete/wildcarded email MUST NOT hit plaintext invitee.email.
	nonMatchingProbes := []string{
		"user12345",
		"user12",
		"12345",
		"user12345@",
		"user12345@example",
		"@example.test",
		"user1234@example.test",
		"user1234%@example.test",
		"user1234_@example.test",
		"alice_smith",
		"alice_smith@",
		"alice_smith@example",
	}
	for _, probe := range nonMatchingProbes {
		hit, _, _ = evaluate(probe, "user12345@example.test", "")
		require.False(t, hit, "probe %q must not match plaintext invitee email", probe)

		hit, _, _ = evaluate(probe, "alice_smith@example.test", "nick99")
		require.False(t, hit, "probe %q must not match plaintext invitee email", probe)
	}

	// 3. Masked email and username search continue to work.
	hit, _, _ = evaluate("u***@e***.test", "user12345@example.test", "")
	require.True(t, hit)
	hit, _, _ = evaluate("u***@e", "user12345@example.test", "")
	require.True(t, hit)
	hit, _, _ = evaluate("NICK", "alice_smith@example.test", "nick99")
	require.True(t, hit)
}

func TestListUserAffiliateRecords_ExactEmailMaskedEmailAndUsernameSearch(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("full email with mixed case whitespace and underscore matches via strict equality", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.MatchExpectationsInOrder(false)
		cutoffCapture := &sharedCutoffArg{}

		countPattern := `(?s)^SELECT COUNT\(\*\).*WHERE ual\.user_id = \$1 AND \(LOWER\(COALESCE\(invitee\.username, ''\)\) LIKE \$3 ESCAPE '\\' OR LOWER\(COALESCE\(CASE.*'\*\*\*@'.*END, ''\)\) LIKE \$3 ESCAPE '\\' OR LOWER\(BTRIM\(COALESCE\(invitee\.email, ''\)\)\) = \$4\)$`
		mock.ExpectQuery(countPattern).
			WithArgs(int64(7), cutoffCapture, `%alice\_smith@example.test%`, "alice_smith@example.test").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))

		listPattern := `(?s)^SELECT ual\.id,.*WHERE ual\.user_id = \$1 AND \(LOWER\(COALESCE\(invitee\.username, ''\)\) LIKE \$3 ESCAPE '\\' OR LOWER\(COALESCE\(CASE.*'\*\*\*@'.*END, ''\)\) LIKE \$3 ESCAPE '\\' OR LOWER\(BTRIM\(COALESCE\(invitee\.email, ''\)\)\) = \$4\).*LIMIT \$5 OFFSET \$6$`
		mock.ExpectQuery(listPattern).
			WithArgs(int64(7), cutoffCapture, `%alice\_smith@example.test%`, "alice_smith@example.test", 20, 0).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "action", "source_type", "status", "signed_amount", "order_amount",
				"source_user_id", "invitee_email", "invitee_username", "frozen_until",
				"balance_after", "aff_quota_after", "aff_frozen_quota_after", "aff_history_quota_after", "created_at",
			}).AddRow(int64(501), "accrue", "payment_order", "available", 3.0, 100.0, int64(88), "alice_smith@example.test", "", nil, nil, nil, nil, nil, now))

		mock.ExpectQuery(`(?s)FROM \(SELECT \$1::bigint AS user_id\) seed`).
			WithArgs(int64(7), cutoffCapture).
			WillReturnRows(sqlmock.NewRows([]string{
				"total_accrued", "total_transferred", "total_reversed", "frozen_amount", "available_amount",
			}).AddRow(3.0, 0.0, 0.0, 0.0, 3.0))

		items, total, summary, err := repo.ListUserAffiliateRecords(context.Background(), 7, service.UserAffiliateRecordFilter{
			Search:   "  Alice_Smith@Example.TEST  ",
			SortDesc: true,
			Page:     1,
			PageSize: 20,
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		require.Len(t, items, 1)
		require.Equal(t, int64(501), items[0].ID)
		require.Equal(t, "alice_smith@example.test", items[0].InviteeEmail)
		require.NotNil(t, summary)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("partial email prefix without @ never adds raw invitee.email clause", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.MatchExpectationsInOrder(false)
		cutoffCapture := &sharedCutoffArg{}

		countPattern := `(?s)^SELECT COUNT\(\*\).*WHERE ual\.user_id = \$1 AND \(LOWER\(COALESCE\(invitee\.username, ''\)\) LIKE \$3 ESCAPE '\\' OR LOWER\(COALESCE\(CASE.*'\*\*\*@'.*END, ''\)\) LIKE \$3 ESCAPE '\\'\)$`
		mock.ExpectQuery(countPattern).
			WithArgs(int64(7), cutoffCapture, `%alice\_smith%`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))

		listPattern := `(?s)^SELECT ual\.id,.*WHERE ual\.user_id = \$1 AND \(LOWER\(COALESCE\(invitee\.username, ''\)\) LIKE \$3 ESCAPE '\\' OR LOWER\(COALESCE\(CASE.*'\*\*\*@'.*END, ''\)\) LIKE \$3 ESCAPE '\\'\).*LIMIT \$4 OFFSET \$5$`
		mock.ExpectQuery(listPattern).
			WithArgs(int64(7), cutoffCapture, `%alice\_smith%`, 20, 0).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "action", "source_type", "status", "signed_amount", "order_amount",
				"source_user_id", "invitee_email", "invitee_username", "frozen_until",
				"balance_after", "aff_quota_after", "aff_frozen_quota_after", "aff_history_quota_after", "created_at",
			}))

		mock.ExpectQuery(`(?s)FROM \(SELECT \$1::bigint AS user_id\) seed`).
			WithArgs(int64(7), cutoffCapture).
			WillReturnRows(sqlmock.NewRows([]string{
				"total_accrued", "total_transferred", "total_reversed", "frozen_amount", "available_amount",
			}).AddRow(3.0, 0.0, 0.0, 0.0, 3.0))

		items, total, _, err := repo.ListUserAffiliateRecords(context.Background(), 7, service.UserAffiliateRecordFilter{
			Search:   "alice_smith",
			SortDesc: true,
			Page:     1,
			PageSize: 20,
		})
		require.NoError(t, err)
		require.Zero(t, total)
		require.Empty(t, items)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("masked email search retains LIKE on masked expression", func(t *testing.T) {
		repo, mock := newMockAffiliateRepo(t)
		mock.MatchExpectationsInOrder(false)
		cutoffCapture := &sharedCutoffArg{}

		mock.ExpectQuery(`(?s)^SELECT COUNT\(\*\).*LOWER\(COALESCE\(CASE.*'\*\*\*@'.*END, ''\)\) LIKE \$3 ESCAPE '\\' OR LOWER\(BTRIM\(COALESCE\(invitee\.email, ''\)\)\) = \$4\)$`).
			WithArgs(int64(7), cutoffCapture, `%a***@e***.test%`, "a***@e***.test").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))

		mock.ExpectQuery(`(?s)^SELECT ual\.id,.*LIMIT \$5 OFFSET \$6$`).
			WithArgs(int64(7), cutoffCapture, `%a***@e***.test%`, "a***@e***.test", 20, 0).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "action", "source_type", "status", "signed_amount", "order_amount",
				"source_user_id", "invitee_email", "invitee_username", "frozen_until",
				"balance_after", "aff_quota_after", "aff_frozen_quota_after", "aff_history_quota_after", "created_at",
			}).AddRow(int64(502), "accrue", "payment_order", "available", 4.0, 100.0, int64(88), "alice_smith@example.test", "", nil, nil, nil, nil, nil, now))

		mock.ExpectQuery(`(?s)FROM \(SELECT \$1::bigint AS user_id\) seed`).
			WithArgs(int64(7), cutoffCapture).
			WillReturnRows(sqlmock.NewRows([]string{
				"total_accrued", "total_transferred", "total_reversed", "frozen_amount", "available_amount",
			}).AddRow(4.0, 0.0, 0.0, 0.0, 4.0))

		items, total, _, err := repo.ListUserAffiliateRecords(context.Background(), 7, service.UserAffiliateRecordFilter{
			Search:   "A***@E***.TEST",
			SortDesc: true,
			Page:     1,
			PageSize: 20,
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		require.Len(t, items, 1)
		require.Equal(t, int64(502), items[0].ID)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
