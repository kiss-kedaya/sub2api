package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_OverviewTimezoneBoundaries_ShanghaiVsUTC(t *testing.T) {
	ctx := context.Background()
	// 2026-12-22 16:30 UTC == 2026-12-23 00:30 Asia/Shanghai
	nowUTC := time.Date(2026, 12, 22, 16, 30, 0, 0, time.UTC)

	t.Run("Asia/Shanghai slices today at 16:00 UTC and buckets 16:30 UTC onto 2026-12-23", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		tzName, loc := service.ResolveSubsiteOverviewTimezone("Asia/Shanghai")
		require.Equal(t, "Asia/Shanghai", tzName)

		expectedTodayStart := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)
		expectedTomorrowStart := time.Date(2026, 12, 23, 16, 0, 0, 0, time.UTC)
		expectedD7Start := time.Date(2026, 12, 16, 16, 0, 0, 0, time.UTC)
		expectedD30Start := time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)

		mock.ExpectQuery(`(?s)FROM users WHERE subsite_id = \$1 AND deleted_at IS NULL`).
			WithArgs(int64(42), expectedTodayStart, expectedTomorrowStart).
			WillReturnRows(sqlmock.NewRows([]string{"total", "active", "today_new"}).AddRow(int64(10), int64(8), int64(2)))

		mock.ExpectQuery(`(?s)WITH hourly_bounds AS.*LEAST\(\(min_bucket_time AT TIME ZONE 'UTC'\)::date, \(min_bucket_time AT TIME ZONE \$9\)::date\).*FROM subsite_usage_hourly.*FROM subsite_usage_daily`).
			WithArgs(
				int64(42),
				expectedTodayStart, expectedTomorrowStart, expectedD7Start, expectedD30Start,
				"2026-12-23", "2026-12-17", "2026-11-24",
				"Asia/Shanghai",
			).
			WillReturnRows(sqlmock.NewRows([]string{
				"today_req", "today_tok", "today_bill", "today_spread", "today_rech",
				"d7_req", "d7_bill", "d7_spread", "d7_rech",
				"d30_req", "d30_bill", "d30_spread", "d30_rech",
			}).AddRow(int64(3), int64(900), 4.5, 1.25, 10.0, int64(3), 4.5, 1.25, 10.0, int64(3), 4.5, 1.25, 10.0))

		mock.ExpectQuery(`(?s)FROM subsite_wallets`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"subsite_id", "frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "paid_withdrawn", "clawback_deducted", "debt_balance", "updated_at",
			}).AddRow(int64(42), 1.25, 0.0, 0.0, 1.25, 0.0, 0.0, 0.0, 0.0, nowUTC))

		repo, ok := NewSubsiteRepository(db).(service.SubsiteTimezoneOverviewRepository)
		require.True(t, ok)

		summary, err := repo.GetDashboardSummaryByTimezone(ctx, 42, nowUTC, tzName, loc)
		require.NoError(t, err)
		require.Equal(t, int64(3), summary.TodayRequests)
		require.InDelta(t, 1.25, summary.TodaySpread, 1e-9)

		nowLocal := nowUTC.In(loc)
		endLocalDay := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)
		startLocalDay := endLocalDay.AddDate(0, 0, -29)

		mock.ExpectQuery(`(?s)WITH hourly_bounds AS.*\(bucket_time AT TIME ZONE \$6\)::date AS bucket_date.*FROM subsite_usage_hourly.*FULL OUTER JOIN daily_window`).
			WithArgs(int64(42), expectedD30Start, expectedTomorrowStart, "2026-11-24", "2026-12-23", "Asia/Shanghai").
			WillReturnRows(sqlmock.NewRows([]string{
				"subsite_id", "bucket_date", "requests", "tokens", "billed_amount", "platform_cost",
				"spread_amount", "recharge_amount", "new_users", "updated_at",
			}).AddRow(int64(42), time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC), int64(3), int64(900), 4.5, 3.25, 1.25, 10.0, int64(2), nowUTC))

		trend, err := repo.QueryUsageDailyByTimezone(ctx, 42, startLocalDay, endLocalDay, tzName, loc)
		require.NoError(t, err)
		require.Len(t, trend, 1)
		require.Equal(t, "2026-12-23", trend[0].BucketDate.UTC().Format("2006-01-02"))
		require.Equal(t, int64(3), trend[0].Requests)
		require.InDelta(t, 1.25, trend[0].SpreadAmount, 1e-9)
		require.Equal(t, int64(2), trend[0].NewUsers)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UTC slices today at 00:00 UTC and buckets 16:30 UTC onto 2026-12-22", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		tzName, loc := service.ResolveSubsiteOverviewTimezone("UTC")
		require.Equal(t, "UTC", tzName)

		expectedTodayStart := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
		expectedTomorrowStart := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
		expectedD7Start := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
		expectedD30Start := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)

		mock.ExpectQuery(`(?s)FROM users WHERE subsite_id = \$1 AND deleted_at IS NULL`).
			WithArgs(int64(42), expectedTodayStart, expectedTomorrowStart).
			WillReturnRows(sqlmock.NewRows([]string{"total", "active", "today_new"}).AddRow(int64(10), int64(8), int64(1)))

		mock.ExpectQuery(`(?s)FROM subsite_usage_hourly.*FROM subsite_usage_daily`).
			WithArgs(
				int64(42),
				expectedTodayStart, expectedTomorrowStart, expectedD7Start, expectedD30Start,
				"2026-12-22", "2026-12-16", "2026-11-23",
				"UTC",
			).
			WillReturnRows(sqlmock.NewRows([]string{
				"today_req", "today_tok", "today_bill", "today_spread", "today_rech",
				"d7_req", "d7_bill", "d7_spread", "d7_rech",
				"d30_req", "d30_bill", "d30_spread", "d30_rech",
			}).AddRow(int64(3), int64(900), 4.5, 1.25, 10.0, int64(3), 4.5, 1.25, 10.0, int64(3), 4.5, 1.25, 10.0))

		mock.ExpectQuery(`(?s)FROM subsite_wallets`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{
				"subsite_id", "frozen_commission", "available_commission", "pending_withdrawal",
				"total_earned", "total_withdrawn", "paid_withdrawn", "clawback_deducted", "debt_balance", "updated_at",
			}).AddRow(int64(42), 1.25, 0.0, 0.0, 1.25, 0.0, 0.0, 0.0, 0.0, nowUTC))

		repo, ok := NewSubsiteRepository(db).(service.SubsiteTimezoneOverviewRepository)
		require.True(t, ok)

		summary, err := repo.GetDashboardSummaryByTimezone(ctx, 42, nowUTC, tzName, loc)
		require.NoError(t, err)
		require.Equal(t, int64(3), summary.TodayRequests)

		endLocalDay := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
		startLocalDay := endLocalDay.AddDate(0, 0, -29)

		mock.ExpectQuery(`(?s)FROM subsite_usage_hourly.*FULL OUTER JOIN daily_window`).
			WithArgs(int64(42), expectedD30Start, expectedTomorrowStart, "2026-11-23", "2026-12-22", "UTC").
			WillReturnRows(sqlmock.NewRows([]string{
				"subsite_id", "bucket_date", "requests", "tokens", "billed_amount", "platform_cost",
				"spread_amount", "recharge_amount", "new_users", "updated_at",
			}).AddRow(int64(42), time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), int64(3), int64(900), 4.5, 3.25, 1.25, 10.0, int64(1), nowUTC))

		trend, err := repo.QueryUsageDailyByTimezone(ctx, 42, startLocalDay, endLocalDay, tzName, loc)
		require.NoError(t, err)
		require.Len(t, trend, 1)
		require.Equal(t, "2026-12-22", trend[0].BucketDate.UTC().Format("2006-01-02"))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("invalid or SQL-injection timezone safely falls back to Asia/Shanghai parameter", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo, ok := NewSubsiteRepository(db).(service.SubsiteTimezoneOverviewRepository)
		require.True(t, ok)

		expectedD30Start := time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)
		expectedTomorrowStart := time.Date(2026, 12, 23, 16, 0, 0, 0, time.UTC)
		_, shanghaiLoc := service.ResolveSubsiteOverviewTimezone("Asia/Shanghai")
		endDay := time.Date(2026, 12, 23, 0, 0, 0, 0, shanghaiLoc)
		startDay := endDay.AddDate(0, 0, -29)

		mock.ExpectQuery(`(?s)AT TIME ZONE \$6`).
			WithArgs(int64(42), expectedD30Start, expectedTomorrowStart, "2026-11-24", "2026-12-23", "Asia/Shanghai").
			WillReturnRows(sqlmock.NewRows([]string{
				"subsite_id", "bucket_date", "requests", "tokens", "billed_amount", "platform_cost",
				"spread_amount", "recharge_amount", "new_users", "updated_at",
			}))

		trend, err := repo.QueryUsageDailyByTimezone(ctx, 42, startDay, endDay, "Asia/Shanghai'; DROP TABLE users;--", nil)
		require.NoError(t, err)
		require.Empty(t, trend)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepo_GroupCCSPreferredModel_SetAndPreserve(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	cfg := &service.SubsiteGroupConfig{
		SubsiteID:            10,
		GroupID:              20,
		Enabled:              true,
		DisplayName:          "Alpha",
		RateMultiplier:       1.5,
		CCSPreferredModel:    "claude-sonnet-5-5",
		CCSPreferredModelSet: true,
		SortOrder:            1,
	}

	mock.ExpectQuery(regexp.QuoteMeta(`ccs_preferred_model = CASE WHEN $16::boolean THEN EXCLUDED.ccs_preferred_model ELSE subsite_group_configs.ccs_preferred_model END`)).
		WithArgs(
			int64(10), int64(20), true, "Alpha", "", false, 1.5, nil, nil,
			[]byte(`[]`), "claude-sonnet-5-5", 1,
			false, false, false, true,
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "created_at", "updated_at", "allow_image_generation", "image_rate_multiplier", "disabled_models", "ccs_preferred_model",
		}).AddRow(int64(99), now, now, nil, nil, []byte(`[]`), "claude-sonnet-5-5"))

	require.NoError(t, repo.UpsertGroupConfig(ctx, cfg))
	require.Equal(t, "claude-sonnet-5-5", cfg.CCSPreferredModel)
	require.NoError(t, mock.ExpectationsWereMet())
}
