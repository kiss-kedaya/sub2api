//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func expectGroupDimCoverage(mock sqlmock.Sqlmock, now, minStart, closedStart, closedEnd time.Time) {
	mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-15 * time.Second)))
	mock.ExpectQuery(`group_dim_computed_at IS NOT NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"min"}).AddRow(minStart))
	mock.ExpectQuery(`(?s)SELECT hours\.bucket_start.*group_dim_computed_at IS NOT NULL.*LIMIT \$3`).
		WithArgs(closedStart, closedEnd, defaultRollupMaxMissingHours+1).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start"}))
}

func TestGroupOnlyUsageRollupEligibilityGuards(t *testing.T) {
	base := UsageLogFilters{GroupID: 118}
	require.True(t, isGroupOnlyUsageRollupEligible(base))
	require.True(t, isGroupOnlyUsageRollupEligible(UsageLogFilters{GroupID: 118, OmitAccountCost: true, StatsScope: usagestats.StatsScopeEndpoints}))

	reqType := int16(1)
	stream := true
	billingType := int8(1)
	teamID := int64(9)
	mismatch := true
	compaction := true

	ineligible := []UsageLogFilters{
		{GroupID: 0},
		{GroupID: 118, UserID: 1},
		{GroupID: 118, APIKeyID: 2},
		{GroupID: 118, AccountID: 3},
		{GroupID: 118, UserSubsiteID: 4},
		{GroupID: 118, TeamID: &teamID},
		{GroupID: 118, PersonalOnly: true},
		{GroupID: 118, Model: "claude-opus-4-6"},
		{GroupID: 118, RequestType: &reqType},
		{GroupID: 118, Stream: &stream},
		{GroupID: 118, BillingType: &billingType},
		{GroupID: 118, BillingMode: "token"},
		{GroupID: 118, UpstreamModelMismatch: &mismatch},
		{GroupID: 118, NativeCompactionV2: &compaction},
	}
	for i, f := range ineligible {
		require.False(t, isGroupOnlyUsageRollupEligible(f), "case %d must not use group-only rollup", i)
	}
}

func TestGroupStatsSummaryAndEndpointsWithRollups_AllScopesAndOmitAccountCost(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 10, 20, 0, 0, time.UTC)
	start := time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 8, 10, 15, 0, 0, time.UTC)
	closedEnd := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	t.Run("full scope merges summary, inbound, upstream, path and exact weighted duration", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := &usageLogRepository{sql: db, clock: func() time.Time { return now }}
		repo.SetDashboardRollupReadEnabled(true)

		mock.ExpectBegin()
		expectGroupDimCoverage(mock, now, start, start, closedEnd)
		mock.ExpectQuery(`(?s)FROM usage_group_hourly_dimensions\s+WHERE group_id = \$1\s+AND bucket_start >= \$2 AND bucket_start < \$3\s+AND dimension_type = ANY\(\$4::text\[\]\)`).
			WithArgs(int64(118), start, closedEnd, pq.Array([]string{"summary", "inbound_endpoint", "upstream_endpoint", "endpoint_path"})).
			WillReturnRows(sqlmock.NewRows([]string{
				"dimension_type", "dimension_key",
				"total_requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
				"total_cost", "actual_cost", "account_cost", "total_duration_ms", "duration_count",
			}).
				AddRow("summary", "", int64(100), int64(10000), int64(2000), int64(500), int64(1500), 10.0, 8.0, 9.0, int64(30000), int64(100)).
				AddRow("inbound_endpoint", "/v1/messages", int64(100), int64(10000), int64(2000), int64(500), int64(1500), 10.0, 8.0, 9.0, int64(0), int64(0)).
				AddRow("upstream_endpoint", "/v1/messages", int64(100), int64(10000), int64(2000), int64(500), int64(1500), 10.0, 8.0, 9.0, int64(0), int64(0)).
				AddRow("endpoint_path", "/v1/messages -> /v1/messages", int64(100), int64(10000), int64(2000), int64(500), int64(1500), 10.0, 8.0, 9.0, int64(0), int64(0)))

		// Raw tail [10:00, 10:15): queryUsageStatsFull + queryRawDurationSummaryByGroup
		mock.ExpectQuery(`(?s)WITH scoped AS.*GROUP BY GROUPING SETS`).
			WithArgs(int64(118), closedEnd, end).
			WillReturnRows(sqlmock.NewRows([]string{
				"inbound_grouped", "upstream_grouped", "inbound_endpoint", "upstream_endpoint",
				"requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
				"cost", "actual_cost", "account_cost", "avg_duration_ms",
			}).
				AddRow(1, 1, nil, nil, int64(20), int64(2000), int64(400), int64(100), int64(500), 2.0, 1.5, 1.8, 500.0).
				AddRow(0, 1, "/v1/messages", nil, int64(20), int64(2000), int64(400), int64(100), int64(500), 2.0, 1.5, 1.8, 500.0).
				AddRow(1, 0, nil, "/v1/messages", int64(20), int64(2000), int64(400), int64(100), int64(500), 2.0, 1.5, 1.8, 500.0).
				AddRow(0, 0, "/v1/messages", "/v1/messages", int64(20), int64(2000), int64(400), int64(100), int64(500), 2.0, 1.5, 1.8, 500.0))
		mock.ExpectQuery(`SELECT COALESCE\(SUM\(duration_ms\), 0\), COUNT\(duration_ms\) FROM usage_logs WHERE group_id = \$1 AND created_at >= \$2 AND created_at < \$3`).
			WithArgs(int64(118), closedEnd, end).
			WillReturnRows(sqlmock.NewRows([]string{"sum", "cnt"}).AddRow(10000.0, int64(20)))
		mock.ExpectRollback()

		stats, covered, err := repo.GetStatsWithRollups(ctx, UsageLogFilters{
			GroupID:   118,
			StartTime: &start,
			EndTime:   &end,
		})
		require.NoError(t, err)
		require.True(t, covered)
		require.Equal(t, int64(120), stats.TotalRequests)
		require.Equal(t, int64(17000), stats.TotalTokens)
		require.InDelta(t, 12.0, stats.TotalCost, 1e-9)
		require.InDelta(t, 9.5, stats.TotalActualCost, 1e-9)
		require.NotNil(t, stats.TotalAccountCost)
		require.InDelta(t, 10.8, *stats.TotalAccountCost, 1e-9)
		// (30000 + 10000) / (100 + 20) = 333.3333...
		require.InDelta(t, 40000.0/120.0, stats.AverageDurationMs, 1e-6)
		require.Len(t, stats.Endpoints, 1)
		require.Equal(t, int64(120), stats.Endpoints[0].Requests)
		require.Len(t, stats.UpstreamEndpoints, 1)
		require.Len(t, stats.EndpointPaths, 1)
		require.Equal(t, "/v1/messages -> /v1/messages", stats.EndpointPaths[0].Endpoint)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("endpoints scope respects OmitAccountCost and skips duration query", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := &usageLogRepository{sql: db, clock: func() time.Time { return now }}
		repo.SetDashboardRollupReadEnabled(true)

		mock.ExpectBegin()
		expectGroupDimCoverage(mock, now, start, start, closedEnd)
		mock.ExpectQuery(`FROM usage_group_hourly_dimensions`).
			WithArgs(int64(118), start, closedEnd, pq.Array([]string{"inbound_endpoint"})).
			WillReturnRows(sqlmock.NewRows([]string{
				"dimension_type", "dimension_key",
				"total_requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
				"total_cost", "actual_cost", "account_cost", "total_duration_ms", "duration_count",
			}).AddRow("inbound_endpoint", "/v1/responses", int64(50), int64(1000), int64(500), int64(0), int64(0), 5.0, 4.0, 4.5, int64(0), int64(0)))
		mock.ExpectRollback()

		stats, covered, err := repo.GetStatsWithRollups(ctx, UsageLogFilters{
			GroupID:         118,
			StartTime:       &start,
			EndTime:         &closedEnd,
			StatsScope:      usagestats.StatsScopeEndpoints,
			OmitAccountCost: true,
		})
		require.NoError(t, err)
		require.True(t, covered)
		require.Len(t, stats.Endpoints, 1)
		require.Equal(t, "/v1/responses", stats.Endpoints[0].Endpoint)
		require.Zero(t, stats.Endpoints[0].AccountCost)
		require.NotNil(t, stats.TotalAccountCost)
		require.Zero(t, *stats.TotalAccountCost)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestGroupModelTrendGroupAndEndpointStatsWithRollups(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 10, 20, 0, 0, time.UTC)
	start := time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	closedEnd := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	t.Run("GetModelStatsWithRollups supports requested, upstream and mapping sources", func(t *testing.T) {
		for _, tc := range []struct {
			source  string
			dimType string
			key     string
		}{
			{usagestats.ModelSourceRequested, "model", "claude-opus-4-6"},
			{usagestats.ModelSourceUpstream, "model_upstream", "claude-opus-4-6-20260501"},
			{usagestats.ModelSourceMapping, "model_mapping", "claude-opus-4-6 -> claude-opus-4-6-20260501"},
		} {
			db, mock := newSQLMock(t)
			repo := &usageLogRepository{sql: db, clock: func() time.Time { return now }}
			repo.SetDashboardRollupReadEnabled(true)

			mock.ExpectBegin()
			expectGroupDimCoverage(mock, now, start, start, closedEnd)
			mock.ExpectQuery(`(?s)FROM usage_group_hourly_dimensions.*dimension_type = \$4`).
				WithArgs(int64(118), start, closedEnd, tc.dimType).
				WillReturnRows(sqlmock.NewRows([]string{
					"dimension_key", "total_requests", "input_tokens", "output_tokens",
					"cache_creation_tokens", "cache_read_tokens", "total_cost", "actual_cost", "account_cost",
				}).AddRow(tc.key, int64(42), int64(4000), int64(1000), int64(0), int64(0), 3.2, 2.8, 3.0))
			mock.ExpectRollback()

			got, covered, err := repo.GetModelStatsWithRollups(ctx, start, closedEnd, UsageLogFilters{GroupID: 118, OmitAccountCost: true}, tc.source)
			require.NoError(t, err)
			require.True(t, covered)
			require.Len(t, got, 1)
			require.Equal(t, tc.key, got[0].Model)
			require.Equal(t, int64(42), got[0].Requests)
			require.Zero(t, got[0].AccountCost)
			require.NoError(t, mock.ExpectationsWereMet())
		}
	})

	t.Run("GetUsageTrendWithRollups and GetGroupStatsWithRollups read summary dimension", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := &usageLogRepository{sql: db, clock: func() time.Time { return now }}
		repo.SetDashboardRollupReadEnabled(true)

		// Trend
		mock.ExpectBegin()
		expectGroupDimCoverage(mock, now, start, start, closedEnd)
		mock.ExpectQuery(`(?s)FROM usage_group_hourly_dimensions.*dimension_type = 'summary'`).
			WithArgs(int64(118), start, closedEnd).
			WillReturnRows(sqlmock.NewRows([]string{
				"bucket_start", "total_requests", "input_tokens", "output_tokens",
				"cache_creation_tokens", "cache_read_tokens", "total_cost", "actual_cost",
			}).AddRow(start, int64(10), int64(500), int64(100), int64(0), int64(0), 1.0, 0.9))
		mock.ExpectRollback()

		trend, covered, err := repo.GetUsageTrendWithRollups(ctx, start, closedEnd, "hour", UsageLogFilters{GroupID: 118})
		require.NoError(t, err)
		require.True(t, covered)
		require.Len(t, trend, 1)
		require.Equal(t, int64(10), trend[0].Requests)

		// Single group breakdown
		mock.ExpectBegin()
		expectGroupDimCoverage(mock, now, start, start, closedEnd)
		mock.ExpectQuery(`(?s)FROM usage_group_hourly_dimensions.*dimension_type = 'summary'`).
			WithArgs(int64(118), start, closedEnd).
			WillReturnRows(sqlmock.NewRows([]string{
				"reqs", "in", "out", "cc", "cr", "cost", "actual", "account",
			}).AddRow(int64(10), int64(500), int64(100), int64(0), int64(0), 1.0, 0.9, 0.95))
		mock.ExpectQuery(`SELECT id, COALESCE\(name,''\) FROM groups WHERE id IN \(\$1\)`).
			WithArgs(int64(118)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name"}).AddRow(int64(118), "Claude Max"))
		mock.ExpectRollback()

		groups, gCovered, err := repo.GetGroupStatsWithRollups(ctx, start, closedEnd, UsageLogFilters{GroupID: 118})
		require.NoError(t, err)
		require.True(t, gCovered)
		require.Len(t, groups, 1)
		require.Equal(t, "Claude Max", groups[0].GroupName)
		require.InDelta(t, 0.95, groups[0].AccountCost, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetEndpointStatsWithFilters hits rollup and falls back cleanly on missing column 42703", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := &usageLogRepository{sql: db, clock: func() time.Time { return now }}
		repo.SetDashboardRollupReadEnabled(true)

		mock.ExpectBegin()
		expectGroupDimCoverage(mock, now, start, start, closedEnd)
		mock.ExpectQuery(`(?s)FROM usage_group_hourly_dimensions.*dimension_type = \$4`).
			WithArgs(int64(118), start, closedEnd, "inbound_endpoint").
			WillReturnRows(sqlmock.NewRows([]string{"endpoint", "requests", "total_tokens", "cost", "actual_cost", "account_cost"}).
				AddRow("/v1/messages", int64(80), int64(8000), 4.0, 3.5, 3.8))
		mock.ExpectRollback()

		eps, err := repo.GetEndpointStatsWithFilters(ctx, start, closedEnd, 0, 0, 0, 118, "", nil, nil, nil)
		require.NoError(t, err)
		require.Len(t, eps, 1)
		require.Equal(t, "/v1/messages", eps[0].Endpoint)

		// Missing group_dim_computed_at column -> falls back to raw usage_logs seamlessly.
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT last_aggregated_at FROM usage_dashboard_aggregation_watermark WHERE id = 1`).
			WillReturnRows(sqlmock.NewRows([]string{"last_aggregated_at"}).AddRow(now.Add(-15 * time.Second)))
		mock.ExpectQuery(`group_dim_computed_at IS NOT NULL`).
			WillReturnError(&pq.Error{Code: "42703", Message: "column group_dim_computed_at does not exist"})
		mock.ExpectRollback()
		mock.ExpectQuery(`(?s)FROM usage_logs\s+WHERE created_at >= \$1 AND created_at < \$2 AND group_id = \$3`).
			WithArgs(start, closedEnd, int64(118)).
			WillReturnRows(sqlmock.NewRows([]string{"endpoint", "requests", "total_tokens", "cost", "actual_cost", "account_cost"}).
				AddRow("/v1/chat/completions", int64(12), int64(1200), 0.6, 0.5, 0.55))

		upEps, err := repo.GetUpstreamEndpointStatsWithFilters(ctx, start, closedEnd, 0, 0, 0, 118, "", nil, nil, nil)
		require.NoError(t, err)
		require.Len(t, upEps, 1)
		require.Equal(t, "/v1/chat/completions", upEps[0].Endpoint)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestGroupHourlyDimensionsUpsertPrunesDeletedDimensionRowsAtomically(t *testing.T) {
	require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "agg AS MATERIALIZED")
	require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "DELETE FROM usage_group_hourly_dimensions t")
	require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "WHERE t.bucket_start >= $2 AND t.bucket_start < $3")
	require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "a.dimension_type = t.dimension_type")
	require.Contains(t, usageGroupHourlyDimensionsUpsertSQL, "a.dimension_key = t.dimension_key")
}
