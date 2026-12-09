//go:build unit

package repository

import (
	"context"
	"math"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestComputeSubsiteUserFundingBreakdown(t *testing.T) {
	tests := []struct {
		name             string
		totalRecharged   float64
		transferIn       string
		redeemIn         string
		redeemDebtRepaid string
		clawbackOut      string
		want             service.SubsiteUserFundingBreakdown
	}{
		{
			name:           "pure owner transfer user",
			totalRecharged: 0,
			transferIn:     "50.00000000",
			redeemIn:       "0",
			clawbackOut:    "0",
			want: service.SubsiteUserFundingBreakdown{
				OwnerTransferIn:  50,
				OwnerRedeemIn:    0,
				OwnerClawbackOut: 0,
				OwnerNetFunded:   50,
				UserRecharged:    0,
				TotalFunded:      50,
			},
		},
		{
			name:           "pure self-recharge user",
			totalRecharged: 120.5,
			transferIn:     "0",
			redeemIn:       "0",
			clawbackOut:    "0",
			want: service.SubsiteUserFundingBreakdown{
				OwnerTransferIn:  0,
				OwnerRedeemIn:    0,
				OwnerClawbackOut: 0,
				OwnerNetFunded:   0,
				UserRecharged:    120.5,
				TotalFunded:      120.5,
			},
		},
		{
			name:           "owner redeem code user does not double-count total_recharged",
			totalRecharged: 30,
			transferIn:     "0",
			redeemIn:       "30.00000000",
			clawbackOut:    "0",
			want: service.SubsiteUserFundingBreakdown{
				OwnerTransferIn:  0,
				OwnerRedeemIn:    30,
				OwnerClawbackOut: 0,
				OwnerNetFunded:   30,
				UserRecharged:    0,
				TotalFunded:      30,
			},
		},
		{
			name:             "owner redeem code partially absorbed by prior debt clamps user_recharged at zero when no self-recharge",
			totalRecharged:   25,
			transferIn:       "0",
			redeemIn:         "30.00000000",
			redeemDebtRepaid: "5.00000000",
			clawbackOut:      "0",
			want: service.SubsiteUserFundingBreakdown{
				OwnerTransferIn:  0,
				OwnerRedeemIn:    30,
				OwnerClawbackOut: 0,
				OwnerNetFunded:   30,
				UserRecharged:    0,
				TotalFunded:      30,
			},
		},
		{
			name:             "mixed user with existing self-recharge 100 + debt 5 + owner code 30 reconciles to 100 and 130",
			totalRecharged:   125, // 100 prior self-recharge + (30 owner code - 5 debt repaid)
			transferIn:       "0",
			redeemIn:         "30.00000000",
			redeemDebtRepaid: "5.00000000",
			clawbackOut:      "0",
			want: service.SubsiteUserFundingBreakdown{
				OwnerTransferIn:  0,
				OwnerRedeemIn:    30,
				OwnerClawbackOut: 0,
				OwnerNetFunded:   30,
				UserRecharged:    100,
				TotalFunded:      130,
			},
		},
		{
			name:             "owner redeem code fully absorbed by debt leaves existing user_recharged intact",
			totalRecharged:   100, // 100 prior self-recharge + 0 credited from 30 owner code (all 30 went to debt)
			transferIn:       "0",
			redeemIn:         "30.00000000",
			redeemDebtRepaid: "30.00000000",
			clawbackOut:      "0",
			want: service.SubsiteUserFundingBreakdown{
				OwnerTransferIn:  0,
				OwnerRedeemIn:    30,
				OwnerClawbackOut: 0,
				OwnerNetFunded:   30,
				UserRecharged:    100,
				TotalFunded:      130,
			},
		},
		{
			name:             "mixed self-recharge + owner transfer + owner redeem with debt + clawback",
			totalRecharged:   94, // 80 self-recharged + (20 owner code - 6 debt repaid)
			transferIn:       "50.00000000",
			redeemIn:         "20.00000000",
			redeemDebtRepaid: "6.00000000",
			clawbackOut:      "15.00000000",
			want: service.SubsiteUserFundingBreakdown{
				OwnerTransferIn:  50,
				OwnerRedeemIn:    20,
				OwnerClawbackOut: 15,
				OwnerNetFunded:   55,
				UserRecharged:    80,
				TotalFunded:      150,
			},
		},
		{
			name:           "clawback exceeding owner funding clamps owner_net_funded to zero",
			totalRecharged: 10,
			transferIn:     "10.00000000",
			redeemIn:       "5.00000000",
			clawbackOut:    "20.00000000",
			want: service.SubsiteUserFundingBreakdown{
				OwnerTransferIn:  10,
				OwnerRedeemIn:    5,
				OwnerClawbackOut: 20,
				OwnerNetFunded:   0,
				UserRecharged:    5,
				TotalFunded:      20,
			},
		},
		{
			name:           "zero user",
			totalRecharged: 0,
			transferIn:     "0",
			redeemIn:       "0",
			clawbackOut:    "0",
			want:           service.SubsiteUserFundingBreakdown{},
		},
		{
			name:             "defensive clamping for NaN, negative, and debt exceeding redeem",
			totalRecharged:   math.NaN(),
			transferIn:       "-1.5",
			redeemIn:         "-2.0",
			redeemDebtRepaid: "10.0",
			clawbackOut:      "-3.0",
			want:             service.SubsiteUserFundingBreakdown{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, netDec := computeSubsiteUserFundingBreakdown(
				tt.totalRecharged,
				subsiteParseDecimal(tt.transferIn),
				subsiteParseDecimal(tt.redeemIn),
				subsiteParseDecimal(tt.redeemDebtRepaid),
				subsiteParseDecimal(tt.clawbackOut),
			)
			require.InDelta(t, tt.want.OwnerTransferIn, got.OwnerTransferIn, 1e-9)
			require.InDelta(t, tt.want.OwnerRedeemIn, got.OwnerRedeemIn, 1e-9)
			require.InDelta(t, tt.want.OwnerClawbackOut, got.OwnerClawbackOut, 1e-9)
			require.InDelta(t, tt.want.OwnerNetFunded, got.OwnerNetFunded, 1e-9)
			require.InDelta(t, tt.want.UserRecharged, got.UserRecharged, 1e-9)
			require.InDelta(t, tt.want.TotalFunded, got.TotalFunded, 1e-9)

			netF, _ := netDec.Float64()
			require.InDelta(t, tt.want.OwnerNetFunded, netF, 1e-9)
		})
	}
}

func TestListSubsiteUsers_FundingBreakdownBatchSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	const subsiteID = int64(7)
	// Six users on one page:
	// 101: pure owner transfer ($50 transfer, $15 spent, $35 bal)
	// 102: pure self-recharge ($100 recharged, $40 spent, $60 bal)
	// 103: pure owner redeem code ($30 code -> total_recharged=30, $10 spent, $20 bal)
	// 104: mixed ($80 self + $20 redeem => total_recharged=100; $50 transfer; $15 clawback; $10 unsettled; $45 bal; $90 spent)
	// 105: zero user (all zeros)
	// 106: existing self-recharge $100 + $5 historical debt + $30 owner redeem code => total_recharged=125
	ids := []int64{101, 102, 103, 104, 105, 106}

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM users u WHERE u\.subsite_id = \$1 AND u\.deleted_at IS NULL`).
		WithArgs(subsiteID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(6)))

	userCols := []string{
		"id", "email", "username", "status", "balance_disabled",
		"balance", "total_recharged", "restrict_public_groups", "subsite_id", "last_login_at", "created_at",
	}
	mock.ExpectQuery(`(?s)SELECT u\.id, u\.email, COALESCE\(u\.username, ''\), u\.status, u\.balance_disabled,\s+u\.balance::double precision, u\.total_recharged::double precision,\s+u\.restrict_public_groups, u\.subsite_id, u\.last_login_at, u\.created_at\s+FROM users u`).
		WithArgs(subsiteID, 20, 0).
		WillReturnRows(sqlmock.NewRows(userCols).
			AddRow(int64(101), "transfer@sub.test", "TransferOnly", "active", false, 35.0, 0.0, false, subsiteID, now, now).
			AddRow(int64(102), "self@sub.test", "SelfOnly", "active", false, 60.0, 100.0, false, subsiteID, now, now).
			AddRow(int64(103), "redeem@sub.test", "RedeemOnly", "active", false, 20.0, 30.0, false, subsiteID, now, now).
			AddRow(int64(104), "mixed@sub.test", "MixedUser", "active", false, 45.0, 100.0, false, subsiteID, now, now).
			AddRow(int64(105), "zero@sub.test", "ZeroUser", "active", false, 0.0, 0.0, false, subsiteID, nil, now).
			AddRow(int64(106), "debt-redeem@sub.test", "DebtRedeemUser", "active", false, 25.0, 125.0, false, subsiteID, now, now))

	mock.ExpectQuery(`SELECT user_id, group_id FROM user_allowed_groups WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}))

	mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_users\s+WHERE user_id = ANY\(\$1\)\s+GROUP BY user_id`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "spent", "reqs", "max_bucket"}).
			AddRow(int64(101), 15.0, int64(10), now).
			AddRow(int64(102), 40.0, int64(25), now).
			AddRow(int64(103), 10.0, int64(5), now).
			AddRow(int64(104), 90.0, int64(60), now).
			AddRow(int64(106), 100.0, int64(40), now))

	mock.ExpectQuery(`SELECT user_id, COUNT\(\*\) FROM api_keys WHERE user_id = ANY\(\$1\) AND deleted_at IS NULL GROUP BY user_id`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "cnt"}))

	mock.ExpectQuery(`(?s)FROM subsite_user_group_rates\s+WHERE subsite_id = \$1 AND user_id = ANY\(\$2\)`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id", "rate_multiplier"}))

	mock.ExpectQuery(`(?s)FROM subsite_bonus_wallets\s+WHERE subsite_id = \$1 AND user_id = ANY\(\$2\)`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "balance"}).
			AddRow(int64(104), "12.50000000"))

	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND user_id = ANY\(\$2\)\s+AND source_type = 'sub_user_transfer'`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "transfer"}).
			AddRow(int64(101), "50.00000000").
			AddRow(int64(104), "50.00000000"))

	mock.ExpectQuery(`(?s)FROM redeem_codes\s+WHERE subsite_id = \$1\s+AND used_by = ANY\(\$2\)\s+AND status = 'used'\s+AND type = 'balance'`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"used_by", "redeem"}).
			AddRow(int64(103), "30.00000000").
			AddRow(int64(104), "20.00000000").
			AddRow(int64(106), "30.00000000"))

	mock.ExpectQuery(`(?s)FROM user_debt_clawbacks AS c\s+JOIN LATERAL`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "debt_repaid"}).
			AddRow(int64(106), "5.00000000"))

	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(SUM\(debt_offset \+ owner_refunded\), 0\)::text\s+FROM subsite_offline_clawbacks\s+WHERE subsite_id = \$1\s+AND user_id = ANY\(\$2\)\s+AND channel = 'balance'`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "clawback"}).
			AddRow(int64(104), "15.00000000"))

	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = ANY\(\$1\)`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "unsettled"}).
			AddRow(int64(104), "10.00000000"))

	items, page, err := repo.ListSubsiteUsers(ctx, subsiteID, service.SubsiteUserFilter{
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.Equal(t, int64(6), page.Total)
	require.Len(t, items, 6)
	require.NoError(t, mock.ExpectationsWereMet())

	byID := make(map[int64]service.SubsiteUserSummary, len(items))
	for _, u := range items {
		byID[u.ID] = u
	}

	// 101: Pure owner transfer
	u101 := byID[101]
	require.InDelta(t, 15.0, u101.TotalSpent, 1e-9)
	require.InDelta(t, 0.0, u101.TotalRecharged, 1e-9)
	require.InDelta(t, 50.0, u101.OwnerNetFunded, 1e-9)
	require.InDelta(t, 35.0, u101.MaxRefundableClawback, 1e-9)
	require.Equal(t, service.SubsiteUserFundingBreakdown{
		OwnerTransferIn:  50,
		OwnerRedeemIn:    0,
		OwnerClawbackOut: 0,
		OwnerNetFunded:   50,
		UserRecharged:    0,
		TotalFunded:      50,
	}, u101.FundingBreakdown)

	// 102: Pure self-recharge
	u102 := byID[102]
	require.InDelta(t, 40.0, u102.TotalSpent, 1e-9)
	require.InDelta(t, 100.0, u102.TotalRecharged, 1e-9)
	require.InDelta(t, 0.0, u102.OwnerNetFunded, 1e-9)
	require.InDelta(t, 0.0, u102.MaxRefundableClawback, 1e-9)
	require.Equal(t, service.SubsiteUserFundingBreakdown{
		OwnerTransferIn:  0,
		OwnerRedeemIn:    0,
		OwnerClawbackOut: 0,
		OwnerNetFunded:   0,
		UserRecharged:    100,
		TotalFunded:      100,
	}, u102.FundingBreakdown)

	// 103: Pure owner redeem code (zero double-counting with total_recharged)
	u103 := byID[103]
	require.InDelta(t, 10.0, u103.TotalSpent, 1e-9)
	require.InDelta(t, 30.0, u103.TotalRecharged, 1e-9)
	require.InDelta(t, 30.0, u103.OwnerNetFunded, 1e-9)
	require.InDelta(t, 20.0, u103.MaxRefundableClawback, 1e-9)
	require.Equal(t, service.SubsiteUserFundingBreakdown{
		OwnerTransferIn:  0,
		OwnerRedeemIn:    30,
		OwnerClawbackOut: 0,
		OwnerNetFunded:   30,
		UserRecharged:    0,
		TotalFunded:      30,
	}, u103.FundingBreakdown)

	// 104: Mixed transfer + redeem + self-recharge + clawback + unsettled hold
	u104 := byID[104]
	require.InDelta(t, 90.0, u104.TotalSpent, 1e-9)
	require.InDelta(t, 100.0, u104.TotalRecharged, 1e-9)
	require.InDelta(t, 12.5, u104.BonusBalance, 1e-9)
	require.InDelta(t, 55.0, u104.OwnerNetFunded, 1e-9)
	require.InDelta(t, 35.0, u104.MaxBalanceClawback, 1e-9)
	require.InDelta(t, 35.0, u104.MaxRefundableClawback, 1e-9)
	require.Equal(t, service.SubsiteUserFundingBreakdown{
		OwnerTransferIn:  50,
		OwnerRedeemIn:    20,
		OwnerClawbackOut: 15,
		OwnerNetFunded:   55,
		UserRecharged:    80,
		TotalFunded:      150,
	}, u104.FundingBreakdown)

	// 105: Zero user
	u105 := byID[105]
	require.InDelta(t, 0.0, u105.TotalSpent, 1e-9)
	require.InDelta(t, 0.0, u105.TotalRecharged, 1e-9)
	require.Equal(t, service.SubsiteUserFundingBreakdown{}, u105.FundingBreakdown)

	// 106: Mixed user with prior self-recharge 100 + debt 5 repaid by owner code 30
	u106 := byID[106]
	require.InDelta(t, 100.0, u106.TotalSpent, 1e-9)
	require.InDelta(t, 125.0, u106.TotalRecharged, 1e-9)
	require.InDelta(t, 30.0, u106.OwnerNetFunded, 1e-9)
	require.InDelta(t, 25.0, u106.MaxRefundableClawback, 1e-9)
	require.Equal(t, service.SubsiteUserFundingBreakdown{
		OwnerTransferIn:  0,
		OwnerRedeemIn:    30,
		OwnerClawbackOut: 0,
		OwnerNetFunded:   30,
		UserRecharged:    100,
		TotalFunded:      130,
	}, u106.FundingBreakdown)
}

func TestGetSubsiteUserByID_FundingBreakdown(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	const subsiteID, userID = int64(7), int64(104)
	ids := []int64{userID}

	userCols := []string{
		"id", "email", "username", "status", "balance_disabled",
		"balance", "total_recharged", "restrict_public_groups", "subsite_id", "last_login_at", "created_at",
	}
	mock.ExpectQuery(`(?s)SELECT id, email, COALESCE\(username, ''\), status, balance_disabled,\s+balance::double precision, total_recharged::double precision,\s+restrict_public_groups, subsite_id, last_login_at, created_at\s+FROM users\s+WHERE id = \$1 AND subsite_id = \$2 AND deleted_at IS NULL`).
		WithArgs(userID, subsiteID).
		WillReturnRows(sqlmock.NewRows(userCols).
			AddRow(userID, "mixed@sub.test", "MixedUser", "active", false, 45.0, 100.0, false, subsiteID, now, now))

	mock.ExpectQuery(`SELECT user_id, group_id FROM user_allowed_groups WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}))

	mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_users\s+WHERE user_id = ANY\(\$1\)\s+GROUP BY user_id`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "spent", "reqs", "max_bucket"}).
			AddRow(userID, 25.0, int64(12), now))

	mock.ExpectQuery(`SELECT user_id, COUNT\(\*\) FROM api_keys WHERE user_id = ANY\(\$1\) AND deleted_at IS NULL GROUP BY user_id`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "cnt"}))

	mock.ExpectQuery(`(?s)FROM subsite_user_group_rates\s+WHERE subsite_id = \$1 AND user_id = ANY\(\$2\)`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id", "rate_multiplier"}))

	mock.ExpectQuery(`(?s)FROM subsite_bonus_wallets\s+WHERE subsite_id = \$1 AND user_id = ANY\(\$2\)`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "balance"}))

	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger\s+WHERE subsite_id = \$1\s+AND user_id = ANY\(\$2\)\s+AND source_type = 'sub_user_transfer'`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "transfer"}).
			AddRow(userID, "40.00000000"))

	mock.ExpectQuery(`(?s)FROM redeem_codes\s+WHERE subsite_id = \$1\s+AND used_by = ANY\(\$2\)\s+AND status = 'used'\s+AND type = 'balance'`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"used_by", "redeem"}).
			AddRow(userID, "25.00000000"))

	mock.ExpectQuery(`(?s)FROM user_debt_clawbacks AS c\s+JOIN LATERAL`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "debt_repaid"}))

	mock.ExpectQuery(`(?s)SELECT user_id, COALESCE\(SUM\(debt_offset \+ owner_refunded\), 0\)::text\s+FROM subsite_offline_clawbacks\s+WHERE subsite_id = \$1\s+AND user_id = ANY\(\$2\)\s+AND channel = 'balance'`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "clawback"}).
			AddRow(userID, "5.00000000"))

	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = ANY\(\$1\)`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "unsettled"}))

	got, err := repo.GetSubsiteUserByID(ctx, subsiteID, userID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.NoError(t, mock.ExpectationsWereMet())

	require.InDelta(t, 25.0, got.TotalSpent, 1e-9)
	require.InDelta(t, 100.0, got.TotalRecharged, 1e-9)
	require.InDelta(t, 60.0, got.OwnerNetFunded, 1e-9)
	require.InDelta(t, 45.0, got.MaxRefundableClawback, 1e-9)
	require.Equal(t, service.SubsiteUserFundingBreakdown{
		OwnerTransferIn:  40,
		OwnerRedeemIn:    25,
		OwnerClawbackOut: 5,
		OwnerNetFunded:   60,
		UserRecharged:    75,
		TotalFunded:      140,
	}, got.FundingBreakdown)
}

func TestListSubsiteUsers_EmptyPageSkipsEnrichment(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM users u WHERE u\.subsite_id = \$1 AND u\.deleted_at IS NULL`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))

	userCols := []string{
		"id", "email", "username", "status", "balance_disabled",
		"balance", "total_recharged", "restrict_public_groups", "subsite_id", "last_login_at", "created_at",
	}
	mock.ExpectQuery(`(?s)FROM users u`).
		WithArgs(int64(7), 20, 0).
		WillReturnRows(sqlmock.NewRows(userCols))

	items, page, err := repo.ListSubsiteUsers(context.Background(), 7, service.SubsiteUserFilter{
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.Empty(t, items)
	require.Equal(t, int64(0), page.Total)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Keep decimal import explicitly exercised if helper calls shift.
var _ = decimal.Zero
