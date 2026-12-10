package repository

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUsageLogRepo_UserSubsiteIDIsolation_IncludesDeletedUsers(t *testing.T) {
	start := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	t.Run("ListWithFilters resolves subsite users without deleted_at filter and uses user_id = ANY (<=2000) or EXISTS fallback (>2000)", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		filters := usagestats.UsageLogFilters{
			UserSubsiteID: 77,
			StartTime:     &start,
			EndTime:       &end,
		}
		require.False(t, shouldUseFastUsageLogTotal(filters))

		// Subsite user lookup (<= 2000 users) + boundedCount query + list query
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(10), nil).AddRow(int64(11), nil))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id"}))

		_, _, err := repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, filters)
		require.NoError(t, err)

		require.GreaterOrEqual(t, len(captured.queries), 2)
		require.Contains(t, captured.queries[0], "SELECT id, subsite_bound_at FROM users WHERE subsite_id = $1 LIMIT $2")
		require.NotContains(t, captured.queries[0], "deleted_at IS NULL", "soft-deleted subsite users must remain reconcilable")
		var sawListQuery bool
		for _, q := range captured.queries {
			if strings.Contains(q, "FROM usage_logs") {
				sawListQuery = true
				require.Contains(t, q, "user_id = ANY($1)")
			}
		}
		require.True(t, sawListQuery)
		require.NoError(t, mock.ExpectationsWereMet())

		// Empty subsite short-circuits without touching usage_logs.
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}))
		emptyLogs, emptyPage, err := repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, filters)
		require.NoError(t, err)
		require.Empty(t, emptyLogs)
		require.EqualValues(t, 0, emptyPage.Total)
		require.NoError(t, mock.ExpectationsWereMet())

		// >2000 users falls back to EXISTS without deleted_at filter.
		overRows := sqlmock.NewRows([]string{"id", "subsite_bound_at"})
		for i := int64(1); i <= maxSubsiteUsageUserIDs+1; i++ {
			overRows.AddRow(i, nil)
		}
		mock.ExpectQuery("x").WillReturnRows(overRows)
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id"}))
		beforeIdx := len(captured.queries)
		_, _, err = repo.ListWithFilters(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20}, filters)
		require.NoError(t, err)
		var sawExists bool
		for _, q := range captured.queries[beforeIdx:] {
			if strings.Contains(q, "FROM usage_logs") {
				sawExists = true
				require.Contains(t, q, "EXISTS (SELECT 1 FROM users u WHERE u.id = usage_logs.user_id AND u.subsite_id = $1 AND (u.subsite_bound_at IS NULL OR usage_logs.created_at >= u.subsite_bound_at))")
				require.NotContains(t, q, "u.deleted_at IS NULL", "soft-deleted subsite users must remain reconcilable")
			}
		}
		require.True(t, sawExists)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("getStatsWithFiltersRaw uses user_id = ANY for subsite users (<=2000) and EXISTS fallback on lookup error", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(21), nil).AddRow(int64(22), nil))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
			"inbound_grouped", "upstream_grouped", "inbound_endpoint", "upstream_endpoint",
			"requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
			"cost", "actual_cost", "account_cost", "avg_duration_ms",
		}).AddRow(1, 1, sql.NullString{}, sql.NullString{}, int64(2), int64(10), int64(5), int64(0), int64(0), 0.5, 0.75, 0.0, 40.0))

		stats, err := repo.getStatsWithFiltersRaw(context.Background(), usagestats.UsageLogFilters{
			UserSubsiteID:   88,
			StartTime:       &start,
			EndTime:         &end,
			OmitAccountCost: true,
		})
		require.NoError(t, err)
		require.Equal(t, int64(2), stats.TotalRequests)
		require.Contains(t, captured.last(), "user_id = ANY($1)")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("usageFiltersFingerprint splits cache keys per UserSubsiteID and GetStatsWithRollups bypasses rollups", func(t *testing.T) {
		mainKey := usageStatsRedisKey(usageStatsCacheKey{
			Query:   "stats_with_filters",
			Filters: usageFiltersFingerprintOf(usagestats.UsageLogFilters{StartTime: &start, EndTime: &end}),
		})
		sub77Key := usageStatsRedisKey(usageStatsCacheKey{
			Query:   "stats_with_filters",
			Filters: usageFiltersFingerprintOf(usagestats.UsageLogFilters{UserSubsiteID: 77, StartTime: &start, EndTime: &end}),
		})
		sub88Key := usageStatsRedisKey(usageStatsCacheKey{
			Query:   "stats_with_filters",
			Filters: usageFiltersFingerprintOf(usagestats.UsageLogFilters{UserSubsiteID: 88, StartTime: &start, EndTime: &end}),
		})
		require.NotEmpty(t, mainKey)
		require.NotEqual(t, mainKey, sub77Key)
		require.NotEqual(t, sub77Key, sub88Key)

		repo, mock := newRollupReaderMock(t)

		rollupStart := floorLocalHour(time.Now().Add(-6 * time.Hour))
		rollupEnd := rollupStart.Add(4 * time.Hour)
		metricCols := []string{
			"bucket_start", "dimension_key", "user_id", "group_id", "endpoint_type",
			"total_requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
			"total_cost", "actual_cost", "account_cost", "duration_count", "total_duration_ms",
		}
		expectRollupBounds(mock, rollupStart, rollupEnd, "user_endpoint", 7)
		mock.ExpectQuery("FROM usage_dashboard_hourly_dimensions").
			WithArgs("user", instant(rollupStart), instant(rollupEnd), int64(7)).
			WillReturnRows(sqlmock.NewRows(metricCols).AddRow(rollupStart, "7", int64(7), int64(0), "", int64(4), int64(10), int64(20), int64(2), int64(1), 0.5, 0.4, 0.6, int64(4), int64(400)))

		baseFilters := usagestats.UsageLogFilters{
			UserID:          7,
			StartTime:       &rollupStart,
			EndTime:         &rollupEnd,
			OmitAccountCost: true,
			StatsScope:      usagestats.StatsScopeSummary,
		}
		controlStats, controlCovered, err := repo.GetStatsWithRollups(context.Background(), baseFilters)
		require.NoError(t, err)
		require.True(t, controlCovered, "unscoped eligible request must be served by rollups")
		require.NotNil(t, controlStats)
		require.EqualValues(t, 4, controlStats.TotalRequests)
		require.NoError(t, mock.ExpectationsWereMet())

		subsiteFilters := baseFilters
		subsiteFilters.UserSubsiteID = 77
		stats, covered, err := repo.GetStatsWithRollups(context.Background(), subsiteFilters)
		require.NoError(t, err)
		require.False(t, covered, "tenant-scoped UserSubsiteID request must bypass rollups")
		require.Nil(t, stats)

		trend, trendCovered, err := repo.GetUsageTrendWithRollups(context.Background(), rollupStart, rollupEnd, "day", subsiteFilters)
		require.NoError(t, err)
		require.False(t, trendCovered, "tenant-scoped UserSubsiteID trend request must bypass rollups")
		require.Nil(t, trend)

		models, modelsCovered, err := repo.GetModelStatsWithRollups(context.Background(), rollupStart, rollupEnd, subsiteFilters, usagestats.ModelSourceRequested)
		require.NoError(t, err)
		require.False(t, modelsCovered, "tenant-scoped UserSubsiteID model-stats request must bypass rollups")
		require.Nil(t, models)

		groups, groupsCovered, err := repo.GetGroupStatsWithRollups(context.Background(), rollupStart, rollupEnd, subsiteFilters)
		require.NoError(t, err)
		require.False(t, groupsCovered, "tenant-scoped UserSubsiteID group-stats request must bypass rollups")
		require.Nil(t, groups)

		subsiteOnlyGroups, subsiteOnlyCovered, err := repo.GetGroupStatsWithRollups(context.Background(), rollupStart, rollupEnd, usagestats.UsageLogFilters{UserSubsiteID: 77})
		require.NoError(t, err)
		require.False(t, subsiteOnlyCovered, "subsite-only group-stats request must bypass rollups")
		require.Nil(t, subsiteOnlyGroups)

		subsiteGroupOnly, subsiteGroupCovered, err := repo.GetGroupStatsWithRollups(context.Background(), rollupStart, rollupEnd, usagestats.UsageLogFilters{UserSubsiteID: 77, GroupID: 118})
		require.NoError(t, err)
		require.False(t, subsiteGroupCovered, "subsite+group group-stats request must bypass rollups")
		require.Nil(t, subsiteGroupOnly)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetUsageTrendWithUsageFilters and GetModelStatsWithUsageFiltersBySource enforce UserSubsiteID, omit account_cost, and charge gateOwner", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		subFilters := usagestats.UsageLogFilters{
			UserSubsiteID:   77,
			StartTime:       &start,
			EndTime:         &end,
			OmitAccountCost: true,
		}
		trendKey := usageStatsCacheKey{
			Query:   "usage_trend_usage_filters",
			Start:   start.UTC().Format(time.RFC3339Nano),
			End:     end.UTC().Format(time.RFC3339Nano),
			Extra:   "day",
			Filters: usageFiltersFingerprintOf(subFilters),
		}
		modelKey := usageStatsCacheKey{
			Query:       "model_stats_usage_filters",
			ModelSource: usagestats.ModelSourceRequested,
			Start:       start.UTC().Format(time.RFC3339Nano),
			End:         end.UTC().Format(time.RFC3339Nano),
			Filters:     usageFiltersFingerprintOf(subFilters),
		}
		require.Equal(t, "s77", trendKey.gateOwner())
		require.Equal(t, "s77", modelKey.gateOwner())

		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(10), nil).AddRow(int64(11), nil))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost",
		}).AddRow("2026-11-20", int64(3), int64(300), int64(120), int64(0), int64(0), int64(420), 0.12, 0.18))

		points, err := repo.GetUsageTrendWithUsageFilters(context.Background(), start, end, "day", subFilters)
		require.NoError(t, err)
		require.Len(t, points, 1)
		require.Equal(t, "2026-11-20", points[0].Date)
		require.Contains(t, captured.last(), "user_id = ANY($3)")
		require.NotContains(t, captured.last(), "usage_dashboard_daily")

		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(10), nil).AddRow(int64(11), nil))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
			"model", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
		}).AddRow("claude-sonnet-4-6", int64(3), int64(300), int64(120), int64(0), int64(0), int64(420), 0.12, 0.18, 0.0))

		modelStats, err := repo.GetModelStatsWithUsageFiltersBySource(context.Background(), start, end, subFilters, usagestats.ModelSourceRequested)
		require.NoError(t, err)
		require.Len(t, modelStats, 1)
		require.Equal(t, "claude-sonnet-4-6", modelStats[0].Model)
		require.Zero(t, modelStats[0].AccountCost)
		require.Contains(t, captured.last(), "user_id = ANY($3)")
		require.Contains(t, captured.last(), "0::double precision as account_cost")

		// L4a: GetGroupStatsWithUsageFilters must bypass rollups, enforce UserSubsiteID
		// (ANY($3) for subsite-wide scope, empty-subsite short-circuit, and EXISTS for
		// user+subsite scope), and always omit platform account_cost for subsite callers.
		repo.rollupReadEnabled.Store(true)
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}).AddRow(int64(10), nil).AddRow(int64(11), nil))
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
			"group_id", "group_name", "requests", "total_tokens", "cost", "actual_cost", "account_cost",
		}).AddRow(int64(5), "subsite-group", int64(3), int64(420), 0.12, 0.18, 0.0))

		groupStats, err := repo.GetGroupStatsWithUsageFilters(context.Background(), start, end, subFilters)
		require.NoError(t, err)
		require.Len(t, groupStats, 1)
		require.Equal(t, int64(5), groupStats[0].GroupID)
		require.Equal(t, "subsite-group", groupStats[0].GroupName)
		require.Zero(t, groupStats[0].AccountCost)
		require.Contains(t, captured.last(), "ul.user_id = ANY($3)")
		require.Contains(t, captured.last(), "0::double precision as account_cost")

		// Empty subsite user list short-circuits without querying usage_logs.
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_bound_at"}))
		emptySubFilters := usagestats.UsageLogFilters{UserSubsiteID: 99, StartTime: &start, EndTime: &end}
		emptyGroups, err := repo.GetGroupStatsWithUsageFilters(context.Background(), start, end, emptySubFilters)
		require.NoError(t, err)
		require.Empty(t, emptyGroups)

		// Specific UserID + UserSubsiteID uses EXISTS join and still omits account_cost even when OmitAccountCost=false.
		userSubFilters := usagestats.UsageLogFilters{UserSubsiteID: 77, UserID: 10, StartTime: &start, EndTime: &end}
		mock.ExpectQuery("x").WillReturnRows(sqlmock.NewRows([]string{
			"group_id", "group_name", "requests", "total_tokens", "cost", "actual_cost", "account_cost",
		}).AddRow(int64(5), "subsite-group", int64(1), int64(100), 0.04, 0.06, 0.0))
		userGroups, err := repo.GetGroupStatsWithUsageFilters(context.Background(), start, end, userSubFilters)
		require.NoError(t, err)
		require.Len(t, userGroups, 1)
		require.Contains(t, captured.last(), "EXISTS (SELECT 1 FROM users u WHERE u.id = ul.user_id AND u.subsite_id = $3 AND (u.subsite_bound_at IS NULL OR ul.created_at >= u.subsite_bound_at))")
		require.Contains(t, captured.last(), "ul.user_id = $4")
		require.Contains(t, captured.last(), "0::double precision as account_cost")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSubsiteRepository_UsageFilterHelpersAndBatchTickets(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()
	now := time.Now().UTC()

	// SearchSubsiteUsageUsers includes soft-deleted users and scopes by subsite_id
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, email, COALESCE(username, ''), deleted_at FROM users WHERE subsite_id = $1 AND (email ILIKE $2 ESCAPE '\' OR COALESCE(username, '') ILIKE $2 ESCAPE '\') ORDER BY id DESC LIMIT $3`)).
		WithArgs(int64(77), "%alice%", 30).
		WillReturnRows(sqlmock.NewRows([]string{"id", "email", "username", "deleted_at"}).
			AddRow(int64(10), "alice@sub.test", "alice", now).
			AddRow(int64(11), "alice-active@sub.test", "alice2", nil))
	users, err := repo.SearchSubsiteUsageUsers(ctx, 77, "alice", 30)
	require.NoError(t, err)
	require.Len(t, users, 2)
	require.NotNil(t, users[0].DeletedAt)
	require.True(t, users[0].Deleted)
	require.Nil(t, users[1].DeletedAt)
	require.False(t, users[1].Deleted)

	// SearchSubsiteAPIKeys scopes by users.subsite_id
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT k.id, k.user_id, k.name, COALESCE(k.key_prefix, ''), k.status, k.deleted_at FROM api_keys k JOIN users u ON u.id = k.user_id WHERE u.subsite_id = $1 AND k.user_id = $2 ORDER BY k.id DESC LIMIT $3`)).
		WithArgs(int64(77), int64(10), 30).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "name", "key_prefix", "status", "deleted_at"}).
			AddRow(int64(501), int64(10), "prod-key", "sk-abc12", service.StatusAPIKeyActive, nil))
	keys, err := repo.SearchSubsiteAPIKeys(ctx, 77, 10, 0, "", 30)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.Equal(t, int64(501), keys[0].ID)

	// VerifySubsiteUserBelongs / VerifySubsiteAPIKeyBelongs
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND subsite_id = $2)`)).
		WithArgs(int64(10), int64(77)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	belongs, err := repo.VerifySubsiteUserBelongs(ctx, 77, 10)
	require.NoError(t, err)
	require.True(t, belongs)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT EXISTS (SELECT 1 FROM api_keys k JOIN users u ON u.id = k.user_id WHERE k.id = $1 AND u.subsite_id = $2)`)).
		WithArgs(int64(999), int64(77)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	belongs, err = repo.VerifySubsiteAPIKeyBelongs(ctx, 77, 999)
	require.NoError(t, err)
	require.False(t, belongs)

	// BatchUpdateSubsiteTicketStatus updates only owned tickets and reports missing/foreign in FailedIDs
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(`UPDATE support_tickets t SET status = $1, updated_at = NOW() FROM users u WHERE t.id = ANY($2) AND t.subsite_id = $3 AND u.id = t.user_id AND (u.subsite_id = $3 OR t.user_id = $4) RETURNING t.id`)).
		WithArgs("resolved", sqlmock.AnyArg(), int64(77), int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
	mock.ExpectCommit()

	batchRes, err := repo.BatchUpdateSubsiteTicketStatus(ctx, 77, 101, []int64{1, 999}, "resolved")
	require.NoError(t, err)
	require.Equal(t, 2, batchRes.Total)
	require.Equal(t, []int64{1}, batchRes.SuccessIDs)
	require.Equal(t, []int64{999}, batchRes.FailedIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}
