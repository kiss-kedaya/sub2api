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
		"balance", "total_recharged", "restrict_public_groups", "subsite_id", "last_login_at", "last_active_at", "created_at", "note",
	}
	mock.ExpectQuery(`(?s)SELECT u\.id, u\.email, COALESCE\(u\.username, ''\), u\.status, u\.balance_disabled,\s+u\.balance::double precision, u\.total_recharged::double precision,\s+u\.restrict_public_groups, u\.subsite_id, u\.last_login_at, u\.last_active_at, u\.created_at,\s+COALESCE\(n\.note, ''\)\s+FROM users u\s+LEFT JOIN subsite_user_notes n ON n\.subsite_id = \$1 AND n\.user_id = u\.id`).
		WithArgs(subsiteID, 20, 0).
		WillReturnRows(sqlmock.NewRows(userCols).
			AddRow(int64(101), "transfer@sub.test", "TransferOnly", "active", false, 35.0, 0.0, false, subsiteID, now, now, now, "VIP").
			AddRow(int64(102), "self@sub.test", "SelfOnly", "active", false, 60.0, 100.0, false, subsiteID, now, now, now, "").
			AddRow(int64(103), "redeem@sub.test", "RedeemOnly", "active", false, 20.0, 30.0, false, subsiteID, now, now, now, "").
			AddRow(int64(104), "mixed@sub.test", "MixedUser", "active", false, 45.0, 100.0, false, subsiteID, now, now, now, "").
			AddRow(int64(105), "zero@sub.test", "ZeroUser", "active", false, 0.0, 0.0, false, subsiteID, nil, nil, now, "").
			AddRow(int64(106), "debt-redeem@sub.test", "DebtRedeemUser", "active", false, 25.0, 125.0, false, subsiteID, now, now, now, ""))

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

	mock.ExpectQuery(`SELECT user_id, COUNT\(\*\), MAX\(last_used_at\) FROM api_keys WHERE user_id = ANY\(\$1\) AND deleted_at IS NULL GROUP BY user_id`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "cnt", "max_last_used_at"}))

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

	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c\s+WHERE c\.subsite_id = \$1\s+AND c\.user_id = ANY\(\$2\)\s+AND c\.channel = 'balance'`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "clawback"}).
			AddRow(int64(104), "15.00000000"))

	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = ANY\(\$1\)`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "unsettled"}).
			AddRow(int64(104), "10.00000000"))

	mock.ExpectQuery(`(?s)FROM payment_orders\s+WHERE user_id IN`).
		WithArgs(int64(101), int64(102), int64(103), int64(104), int64(105), int64(106)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "status", "amount", "refund_amount"}))

	// User 105 is the only zero-footprint candidate on this page -> single batched eligibility query.
	mock.ExpectQuery(`(?s)SELECT u\.id, 'non_user_role' AS reason`).
		WithArgs(subsiteID, pq.Array([]int64{105})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "reason"}))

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
	require.Equal(t, "VIP", u101.Note)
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
		"balance", "total_recharged", "restrict_public_groups", "subsite_id", "last_login_at", "last_active_at", "created_at", "note",
	}
	mock.ExpectQuery(`(?s)SELECT u\.id, u\.email, COALESCE\(u\.username, ''\), u\.status, u\.balance_disabled,\s+u\.balance::double precision, u\.total_recharged::double precision,\s+u\.restrict_public_groups, u\.subsite_id, u\.last_login_at, u\.last_active_at, u\.created_at,\s+COALESCE\(n\.note, ''\)\s+FROM users u\s+LEFT JOIN subsite_user_notes n ON n\.subsite_id = \$2 AND n\.user_id = u\.id\s+WHERE u\.id = \$1 AND u\.subsite_id = \$2 AND u\.deleted_at IS NULL`).
		WithArgs(userID, subsiteID).
		WillReturnRows(sqlmock.NewRows(userCols).
			AddRow(userID, "mixed@sub.test", "MixedUser", "active", false, 45.0, 100.0, false, subsiteID, now, now, now, "Owner note"))

	mock.ExpectQuery(`SELECT user_id, group_id FROM user_allowed_groups WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}))

	mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_users\s+WHERE user_id = ANY\(\$1\)\s+GROUP BY user_id`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "spent", "reqs", "max_bucket"}).
			AddRow(userID, 25.0, int64(12), now))

	mock.ExpectQuery(`SELECT user_id, COUNT\(\*\), MAX\(last_used_at\) FROM api_keys WHERE user_id = ANY\(\$1\) AND deleted_at IS NULL GROUP BY user_id`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "cnt", "max_last_used_at"}))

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

	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks c\s+WHERE c\.subsite_id = \$1\s+AND c\.user_id = ANY\(\$2\)\s+AND c\.channel = 'balance'`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "clawback"}).
			AddRow(userID, "5.00000000"))

	mock.ExpectQuery(`(?s)FROM billing_balance_settlements AS s\s+WHERE s\.user_id = ANY\(\$1\)`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "unsettled"}))

	mock.ExpectQuery(`(?s)FROM payment_orders\s+WHERE user_id IN`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "status", "amount", "refund_amount"}))

	got, err := repo.GetSubsiteUserByID(ctx, subsiteID, userID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.NoError(t, mock.ExpectationsWereMet())

	require.Equal(t, "Owner note", got.Note)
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
		"balance", "total_recharged", "restrict_public_groups", "subsite_id", "last_login_at", "last_active_at", "created_at",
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

func TestComputeSubsiteUserFundingBreakdown_WithRefunds(t *testing.T) {
	tests := []struct {
		name             string
		totalRecharged   float64
		transferIn       string
		redeemIn         string
		redeemDebtRepaid string
		clawbackOut      string
		refunded         string
		want             service.SubsiteUserFundingBreakdown
	}{
		{
			name:           "full refund clears user_recharged and total_funded while exposing refunded_amount",
			totalRecharged: 100,
			refunded:       "100.00000000",
			want: service.SubsiteUserFundingBreakdown{
				UserRecharged:  0,
				RefundedAmount: 100,
				TotalFunded:    0,
			},
		},
		{
			name:           "partial refund deducts exact refunded amount",
			totalRecharged: 100,
			refunded:       "35.50000000",
			want: service.SubsiteUserFundingBreakdown{
				UserRecharged:  64.5,
				RefundedAmount: 35.5,
				TotalFunded:    64.5,
			},
		},
		{
			name:             "mixed user with owner transfer + redeem + debt + partial refund keeps owner funding intact",
			totalRecharged:   125, // 100 self + (30 owner redeem - 5 debt repaid)
			transferIn:       "50.00000000",
			redeemIn:         "30.00000000",
			redeemDebtRepaid: "5.00000000",
			clawbackOut:      "10.00000000",
			refunded:         "40.00000000",
			want: service.SubsiteUserFundingBreakdown{
				OwnerTransferIn:  50,
				OwnerRedeemIn:    30,
				OwnerClawbackOut: 10,
				OwnerNetFunded:   70,
				UserRecharged:    60,
				RefundedAmount:   40,
				TotalFunded:      140,
			},
		},
		{
			name:           "refund exceeding gross total_recharged clamps user_recharged to zero",
			totalRecharged: 20,
			refunded:       "50.00000000",
			want: service.SubsiteUserFundingBreakdown{
				UserRecharged:  0,
				RefundedAmount: 50,
				TotalFunded:    0,
			},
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
				subsiteParseDecimal(tt.refunded),
			)
			require.InDelta(t, tt.want.OwnerTransferIn, got.OwnerTransferIn, 1e-9)
			require.InDelta(t, tt.want.OwnerRedeemIn, got.OwnerRedeemIn, 1e-9)
			require.InDelta(t, tt.want.OwnerClawbackOut, got.OwnerClawbackOut, 1e-9)
			require.InDelta(t, tt.want.OwnerNetFunded, got.OwnerNetFunded, 1e-9)
			require.InDelta(t, tt.want.UserRecharged, got.UserRecharged, 1e-9)
			require.InDelta(t, tt.want.RefundedAmount, got.RefundedAmount, 1e-9)
			require.InDelta(t, tt.want.TotalFunded, got.TotalFunded, 1e-9)
			netF, _ := netDec.Float64()
			require.InDelta(t, tt.want.OwnerNetFunded, netF, 1e-9)
		})
	}
}

func TestListSubsiteUsers_RefundDeductionAndTransientAudit(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	const subsiteID = int64(9)
	ids := []int64{201, 202, 203, 204}

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM users u WHERE u\.subsite_id = \$1 AND u\.deleted_at IS NULL`).
		WithArgs(subsiteID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(4)))

	userCols := []string{
		"id", "email", "username", "status", "balance_disabled",
		"balance", "total_recharged", "restrict_public_groups", "subsite_id", "last_login_at", "last_active_at", "created_at", "note",
	}
	mock.ExpectQuery(`(?s)FROM users u`).
		WithArgs(subsiteID, 20, 0).
		WillReturnRows(sqlmock.NewRows(userCols).
			AddRow(int64(201), "full@sub.test", "Full", "active", false, 0.0, 100.0, false, subsiteID, now, now, now, "").
			AddRow(int64(202), "partial@sub.test", "Partial", "active", false, 60.0, 100.0, false, subsiteID, now, now, now, "").
			AddRow(int64(203), "transient@sub.test", "Transient", "active", false, 70.0, 100.0, false, subsiteID, now, now, now, "").
			AddRow(int64(204), "clean@sub.test", "Clean", "active", false, 80.0, 80.0, false, subsiteID, now, now, now, ""))

	mock.ExpectQuery(`SELECT user_id, group_id FROM user_allowed_groups`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}))
	mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_users`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "spent", "reqs", "max_bucket"}))
	mock.ExpectQuery(`SELECT user_id, COUNT\(\*\), MAX\(last_used_at\) FROM api_keys`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "cnt", "max_last_used_at"}))
	mock.ExpectQuery(`(?s)FROM subsite_user_group_rates`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id", "rate_multiplier"}))
	mock.ExpectQuery(`(?s)FROM subsite_bonus_wallets`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "balance"}))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "transfer"}))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"used_by", "redeem"}))
	mock.ExpectQuery(`(?s)FROM user_debt_clawbacks`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "debt_repaid"}))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "clawback"}))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "unsettled"}))

	// 201: full refund 100
	// 202: partial refund 40
	// 203: REFUND_REQUESTED for 2nd installment (20), prior REFUND_SUCCESS audit had 30
	// 204: first-time REFUND_REQUESTED (80), no REFUND_SUCCESS audit -> 0 deducted
	mock.ExpectQuery(`(?s)FROM payment_orders\s+WHERE user_id IN`).
		WithArgs(int64(201), int64(202), int64(203), int64(204)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "status", "amount", "refund_amount"}).
			AddRow(int64(9001), int64(201), service.OrderStatusRefunded, 100.0, 100.0).
			AddRow(int64(9002), int64(202), service.OrderStatusPartiallyRefunded, 100.0, 40.0).
			AddRow(int64(9003), int64(203), service.OrderStatusRefundRequested, 100.0, 20.0).
			AddRow(int64(9004), int64(204), service.OrderStatusRefundRequested, 80.0, 80.0))

	mock.ExpectQuery(`(?s)FROM payment_audit_logs\s+WHERE order_id IN`).
		WithArgs(
			"9003", "9004",
			"REFUND_SUCCESS", `REFUND\_SUCCESS\_%`,
			"REFUND_REQUESTED", `REFUND\_REQUESTED\_%`,
			"REFUND_PENDING", `REFUND\_PENDING\_%`,
			"REFUND_FAILED", `REFUND\_FAILED\_%`,
			"REFUND_ROLLBACK_FAILED", `REFUND\_ROLLBACK\_FAILED\_%`,
		).
		WillReturnRows(sqlmock.NewRows([]string{"order_id", "action", "detail"}).
			AddRow("9003", "REFUND_SUCCESS", `{"refundAmount":30}`).
			AddRow("9004", "REFUND_REQUESTED", `{"refundAmount":80,"priorRefundedAmount":0}`))

	items, _, err := repo.ListSubsiteUsers(ctx, subsiteID, service.SubsiteUserFilter{
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	byID := make(map[int64]service.SubsiteUserSummary, len(items))
	for _, u := range items {
		byID[u.ID] = u
	}

	require.InDelta(t, 0.0, byID[201].TotalRecharged, 1e-9)
	require.InDelta(t, 100.0, byID[201].RefundedAmount, 1e-9)
	require.InDelta(t, 0.0, byID[201].FundingBreakdown.UserRecharged, 1e-9)
	require.InDelta(t, 100.0, byID[201].FundingBreakdown.RefundedAmount, 1e-9)
	require.InDelta(t, 0.0, byID[201].FundingBreakdown.TotalFunded, 1e-9)

	require.InDelta(t, 60.0, byID[202].TotalRecharged, 1e-9)
	require.InDelta(t, 40.0, byID[202].RefundedAmount, 1e-9)
	require.InDelta(t, 60.0, byID[202].FundingBreakdown.UserRecharged, 1e-9)
	require.InDelta(t, 40.0, byID[202].FundingBreakdown.RefundedAmount, 1e-9)
	require.InDelta(t, 60.0, byID[202].FundingBreakdown.TotalFunded, 1e-9)

	require.InDelta(t, 70.0, byID[203].TotalRecharged, 1e-9)
	require.InDelta(t, 30.0, byID[203].RefundedAmount, 1e-9)
	require.InDelta(t, 70.0, byID[203].FundingBreakdown.UserRecharged, 1e-9)

	require.InDelta(t, 80.0, byID[204].TotalRecharged, 1e-9)
	require.InDelta(t, 0.0, byID[204].RefundedAmount, 1e-9)
	require.InDelta(t, 80.0, byID[204].FundingBreakdown.UserRecharged, 1e-9)
}

func TestListSubsiteUsers_SortWhitelistAndSQL(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name        string
		sortBy      string
		sortOrder   string
		search      string
		wantJoin    string
		wantOrderBy string
		wantAbsent  string
	}{
		{
			name:        "default empty falls back to u.id DESC without sort joins",
			wantOrderBy: "ORDER BY u.id DESC",
			wantAbsent:  "payment_orders",
		},
		{
			name:        "balance ASC with deterministic tie-breaker",
			sortBy:      "balance",
			sortOrder:   "asc",
			wantOrderBy: "ORDER BY u.balance ASC, u.id ASC",
			wantAbsent:  "payment_orders",
		},
		{
			name:        "created_at DESC",
			sortBy:      "created_at",
			sortOrder:   "desc",
			wantOrderBy: "ORDER BY u.created_at DESC, u.id DESC",
		},
		{
			name:        "last_login_at DESC NULLS LAST",
			sortBy:      "last_login_at",
			sortOrder:   "desc",
			wantOrderBy: "ORDER BY u.last_login_at DESC NULLS LAST, u.id DESC",
		},
		{
			name:        "last_login_at ASC NULLS LAST",
			sortBy:      "last_login_at",
			sortOrder:   "asc",
			wantOrderBy: "ORDER BY u.last_login_at ASC NULLS LAST, u.id ASC",
		},
		{
			name:        "last_active_at DESC NULLS LAST joins api_keys",
			sortBy:      "last_active_at",
			sortOrder:   "desc",
			wantJoin:    "active_key_agg",
			wantOrderBy: "ORDER BY GREATEST(u.last_active_at, u.last_login_at, active_key_agg.last_key_used_at) DESC NULLS LAST, u.id DESC",
		},
		{
			name:        "last_active_at ASC NULLS LAST joins api_keys",
			sortBy:      "last_active_at",
			sortOrder:   "asc",
			wantJoin:    "active_key_agg",
			wantOrderBy: "ORDER BY GREATEST(u.last_active_at, u.last_login_at, active_key_agg.last_key_used_at) ASC NULLS LAST, u.id ASC",
		},
		{
			name:        "status ASC",
			sortBy:      "status",
			sortOrder:   "asc",
			wantOrderBy: "ORDER BY u.status ASC, u.id ASC",
		},
		{
			name:        "total_recharged DESC uses net-after-refund join",
			sortBy:      "total_recharged",
			sortOrder:   "desc",
			wantJoin:    "refund_agg",
			wantOrderBy: "ORDER BY GREATEST(COALESCE(u.total_recharged, 0) - COALESCE(refund_agg.refunded_amount, 0), 0) DESC, u.id DESC",
		},
		{
			name:        "total_funded ASC uses refund + transfer + redeem joins",
			sortBy:      "total_funded",
			sortOrder:   "asc",
			wantJoin:    "transfer_agg",
			wantOrderBy: "ORDER BY (GREATEST(GREATEST(COALESCE(u.total_recharged, 0) - COALESCE(refund_agg.refunded_amount, 0), 0) - COALESCE(redeem_agg.owner_redeem_in, 0), 0) + COALESCE(transfer_agg.owner_transfer_in, 0) + COALESCE(redeem_agg.owner_redeem_in, 0)) ASC, u.id ASC",
		},
		{
			name:        "total_spent DESC uses usage_dashboard_hourly_users rollup",
			sortBy:      "total_spent",
			sortOrder:   "desc",
			wantJoin:    "usage_dashboard_hourly_users",
			wantOrderBy: "ORDER BY COALESCE(spend_agg.total_spent, 0) DESC, u.id DESC",
			wantAbsent:  "usage_logs",
		},
		{
			name:        "SQL injection attempt in sort_by/sort_order is strictly ignored",
			sortBy:      "balance; DROP TABLE users;--",
			sortOrder:   "ASC; DELETE FROM users;--",
			wantOrderBy: "ORDER BY u.id DESC",
			wantAbsent:  "DROP TABLE",
		},
		{
			name:        "exact ID search stays pinned before custom balance sort",
			sortBy:      "balance",
			sortOrder:   "desc",
			search:      "#77",
			wantOrderBy: "ORDER BY (u.id = $3) DESC, u.balance DESC, u.id DESC",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, captured := newCapturingSQLMock(t)
			repo := &subsiteRepository{db: db}

			if tc.search != "" {
				mock.ExpectQuery("x").
					WithArgs(int64(9), "%"+tc.search+"%", int64(77)).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
				mock.ExpectQuery("x").
					WithArgs(int64(9), "%"+tc.search+"%", int64(77), 20, 0).
					WillReturnRows(sqlmock.NewRows([]string{"id"}))
			} else {
				mock.ExpectQuery("x").
					WithArgs(int64(9)).
					WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
				mock.ExpectQuery("x").
					WithArgs(int64(9), 20, 0).
					WillReturnRows(sqlmock.NewRows([]string{"id"}))
			}

			_, _, err := repo.ListSubsiteUsers(ctx, 9, service.SubsiteUserFilter{
				Search: tc.search,
				PaginationParams: pagination.PaginationParams{
					Page:      1,
					PageSize:  20,
					SortBy:    tc.sortBy,
					SortOrder: tc.sortOrder,
				},
			})
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
			require.Len(t, captured.queries, 2)
			listSQL := captured.queries[1]
			require.Contains(t, listSQL, tc.wantOrderBy)
			if tc.wantJoin != "" {
				require.Contains(t, listSQL, tc.wantJoin)
			}
			if tc.wantAbsent != "" {
				require.NotContains(t, listSQL, tc.wantAbsent)
			}
		})
	}
}

// Keep decimal import explicitly exercised if helper calls shift.
var _ = decimal.Zero

func TestGetSubsiteUserByID_LastActiveAtCombinesWebAndAPIKeyUsage(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)

	ctx := context.Background()
	const subsiteID, userID = int64(7), int64(13570)
	ids := []int64{userID}
	loginAt := time.Date(2026, 12, 8, 8, 17, 0, 0, time.UTC)
	webActiveAt := time.Date(2026, 12, 31, 11, 52, 0, 0, time.UTC)
	hourlyBucketAt := time.Date(2026, 12, 31, 13, 0, 0, 0, time.UTC)
	apiKeyUsedAt := time.Date(2026, 12, 31, 13, 44, 0, 0, time.UTC)

	userCols := []string{
		"id", "email", "username", "status", "balance_disabled",
		"balance", "total_recharged", "restrict_public_groups", "subsite_id", "last_login_at", "last_active_at", "created_at", "note",
	}
	mock.ExpectQuery(`(?s)SELECT u\.id, u\.email, .* FROM users u\s+LEFT JOIN subsite_user_notes n ON n\.subsite_id = \$2 AND n\.user_id = u\.id\s+WHERE u\.id = \$1 AND u\.subsite_id = \$2 AND u\.deleted_at IS NULL`).
		WithArgs(userID, subsiteID).
		WillReturnRows(sqlmock.NewRows(userCols).
			AddRow(userID, "daily-api@sub.test", "DailyAPI", "active", false, 50.0, 100.0, false, subsiteID, loginAt, webActiveAt, loginAt, ""))

	mock.ExpectQuery(`SELECT user_id, group_id FROM user_allowed_groups`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}))
	mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_users`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "spent", "reqs", "max_bucket"}).
			AddRow(userID, 25.0, int64(300), hourlyBucketAt))
	mock.ExpectQuery(`SELECT user_id, COUNT\(\*\), MAX\(last_used_at\) FROM api_keys`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "cnt", "max_last_used_at"}).
			AddRow(userID, int64(2), apiKeyUsedAt))
	mock.ExpectQuery(`(?s)FROM subsite_user_group_rates`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id", "rate_multiplier"}))
	mock.ExpectQuery(`(?s)FROM subsite_bonus_wallets`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "balance"}))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "transfer"}))
	mock.ExpectQuery(`(?s)FROM redeem_codes`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"used_by", "redeem"}))
	mock.ExpectQuery(`(?s)FROM user_debt_clawbacks`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "debt_repaid"}))
	mock.ExpectQuery(`(?s)FROM subsite_offline_clawbacks`).
		WithArgs(subsiteID, pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "clawback"}))
	mock.ExpectQuery(`(?s)FROM billing_balance_settlements`).
		WithArgs(pq.Array(ids)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "unsettled"}))
	mock.ExpectQuery(`(?s)FROM payment_orders`).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "status", "amount", "refund_amount"}))

	got, err := repo.GetSubsiteUserByID(ctx, subsiteID, userID)
	require.NoError(t, err)
	require.NotNil(t, got.LastLoginAt)
	require.True(t, got.LastLoginAt.Equal(loginAt), "last_login_at stays true web login timestamp")
	require.NotNil(t, got.LastActiveAt)
	require.True(t, got.LastActiveAt.Equal(apiKeyUsedAt), "last_active_at must reflect latest exact API key call")
	require.Equal(t, int64(2), got.APIKeysCount)
	require.NoError(t, mock.ExpectationsWereMet())
}
