//go:build unit

package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpstreamBalanceSortExpressionAndOrder(t *testing.T) {
	expr := upstreamBalanceSortExpression(`"accounts"."extra"`)
	require.Contains(t, expr, "upstream_kind")
	require.Contains(t, expr, "'newapi'")
	require.Contains(t, expr, "wallet_balance")
	require.Contains(t, expr, "remaining")
	require.Contains(t, expr, "unlimited")

	for _, tc := range []struct {
		name      string
		sortOrder string
		wantDir   string
	}{
		{name: "asc", sortOrder: "asc", wantDir: "ASC NULLS LAST"},
		{name: "desc", sortOrder: "desc", wantDir: "DESC NULLS LAST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := accountListOrderSQL(pagination.PaginationParams{
				SortBy:    "upstream_balance",
				SortOrder: tc.sortOrder,
			})
			require.Contains(t, query, tc.wantDir)
			require.True(t, strings.Contains(query, `"accounts"."type" = 'apikey'`), "expected apikey guard in query: %s", query)
			require.Contains(t, query, `"accounts"."id"`)
			require.Contains(t, query, "fresh_until")
			require.Contains(t, query, "unsupported")
			require.Contains(t, query, "> CURRENT_TIMESTAMP, FALSE)")
			require.NotContains(t, query, "> CURRENT_TIMESTAMP, TRUE)")
		})
	}
}

func TestUpstreamBillingRateSortExpressionSupportsAliasAndFreshnessTier(t *testing.T) {
	for _, sortBy := range []string{"upstream_billing_rate", "upstream_declared_rate"} {
		for _, tc := range []struct {
			sortOrder string
			wantDir   string
		}{
			{sortOrder: "asc", wantDir: "ASC NULLS LAST"},
			{sortOrder: "desc", wantDir: "DESC NULLS LAST"},
		} {
			t.Run(sortBy+"_"+tc.sortOrder, func(t *testing.T) {
				query := accountListOrderSQL(pagination.PaginationParams{
					SortBy:    sortBy,
					SortOrder: tc.sortOrder,
				})
				require.Contains(t, query, tc.wantDir)
				require.Contains(t, query, `"accounts"."type" = 'apikey'`)
				require.Contains(t, query, "fresh_until")
				require.Contains(t, query, `COALESCE("accounts"."extra" #>> '{upstream_billing_probe,status}', '') = 'ok'`)
				require.Contains(t, query, "> CURRENT_TIMESTAMP, FALSE)")
				require.NotContains(t, query, "> CURRENT_TIMESTAMP, TRUE)")
				require.Contains(t, query, `"accounts"."id"`)
			})
		}
	}
}

func TestSubsiteGetDashboardSummary_IncludesTodayNewUsers(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 12, 13, 15, 30, 0, 0, time.UTC)
	// 2026-12-13 15:30 UTC == 2026-12-13 23:30 Asia/Shanghai
	// Local today in Asia/Shanghai: [2026-12-12 16:00 UTC, 2026-12-13 16:00 UTC)
	_, shanghaiLoc := service.ResolveSubsiteOverviewTimezone(service.DefaultSubsiteOverviewTimezone)
	localToday := time.Date(2026, 12, 13, 0, 0, 0, 0, shanghaiLoc)
	expectedTodayStart := localToday.UTC()
	expectedTomorrowStart := localToday.AddDate(0, 0, 1).UTC()
	expectedD7Start := localToday.AddDate(0, 0, -6).UTC()
	expectedD30Start := localToday.AddDate(0, 0, -29).UTC()

	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\),.*COUNT\(\*\) FILTER \(WHERE status = 'active'\),.*COUNT\(\*\) FILTER \(WHERE created_at >= \$2 AND created_at < \$3\).*FROM users WHERE subsite_id = \$1 AND deleted_at IS NULL`).
		WithArgs(int64(7), expectedTodayStart, expectedTomorrowStart).
		WillReturnRows(sqlmock.NewRows([]string{"total", "active", "today_new"}).AddRow(int64(120), int64(98), int64(9)))

	mock.ExpectQuery(`(?s)FROM subsite_usage_hourly.*FROM subsite_usage_daily`).
		WithArgs(
			int64(7),
			expectedTodayStart, expectedTomorrowStart, expectedD7Start, expectedD30Start,
			"2026-12-13", "2026-12-07", "2026-11-14",
			service.DefaultSubsiteOverviewTimezone,
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"today_req", "today_tok", "today_bill", "today_spread", "today_rech",
			"d7_req", "d7_bill", "d7_spread", "d7_rech",
			"d30_req", "d30_bill", "d30_spread", "d30_rech",
		}).AddRow(int64(10), int64(100), 1.5, 0.3, 2.0, int64(50), 10.0, 2.0, 20.0, int64(200), 40.0, 8.0, 80.0))

	mock.ExpectQuery(`(?s)FROM subsite_wallets`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"subsite_id", "frozen_commission", "available_commission", "pending_withdrawal",
			"total_earned", "total_withdrawn", "paid_withdrawn", "clawback_deducted", "debt_balance", "updated_at",
		}).AddRow(int64(7), 1.0, 5.0, 0.0, 10.0, 4.0, 4.0, 0.0, 0.0, now))

	repo := NewSubsiteRepository(db)
	summary, err := repo.GetDashboardSummary(context.Background(), 7, now)
	require.NoError(t, err)
	require.Equal(t, int64(120), summary.TotalUsers)
	require.Equal(t, int64(98), summary.ActiveUsers)
	require.Equal(t, int64(9), summary.TodayNewUsers)
	require.NoError(t, mock.ExpectationsWereMet())
}
