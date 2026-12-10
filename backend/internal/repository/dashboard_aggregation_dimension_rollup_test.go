package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/stretchr/testify/require"
)

func TestUpsertDimensionAggregatesPreGroupsBaseMaterializedCTE(t *testing.T) {
	// Guard against regressing to an ungrouped base CTE that spills multi-GB
	// temp files across the 15 UNION ALL rollup branches.
	require.Contains(t, dashboardDimensionUpsertSQL, "WITH base AS MATERIALIZED (")
	require.Contains(t, dashboardDimensionUpsertSQL, "GROUP BY 1, 2, 3, 4, 5, 6, 7")
	require.Contains(t, dashboardDimensionUpsertSQL, "COUNT(*) AS total_requests")
	require.Contains(t, dashboardDimensionUpsertSQL, "COUNT(duration_ms) AS duration_count")
	require.Contains(t, dashboardDimensionUpsertSQL, "COALESCE(SUM(duration_ms), 0) AS total_duration_ms")
	require.Contains(t, dashboardDimensionUpsertSQL, "SUM(total_requests)::bigint AS total_requests")
	require.Contains(t, dashboardDimensionUpsertSQL, "SUM(duration_count)::bigint AS duration_count")
	require.Contains(t, dashboardDimensionUpsertSQL, "SUM(total_duration_ms)::bigint AS total_duration_ms")

	// All 15 dimension rollup branches must be preserved.
	require.Equal(t, 14, strings.Count(dashboardDimensionUpsertSQL, "UNION ALL"))
	for _, want := range []string{
		"'user'::text AS dimension_type",
		"'model', requested_model",
		"'model_upstream', upstream_model",
		"'model_mapping', requested_model || ' -> ' || upstream_model",
		"'user_model', requested_model, user_id",
		"'user_model_upstream', upstream_model, user_id",
		"'user_model_mapping', requested_model || ' -> ' || upstream_model, user_id",
		"'group', group_id::text",
		"'user_group', group_id::text, user_id, group_id",
		"'endpoint', inbound_endpoint, 0, 0, 'inbound'",
		"'endpoint', upstream_endpoint, 0, 0, 'upstream'",
		"'endpoint', inbound_endpoint || ' -> ' || upstream_endpoint, 0, 0, 'path'",
		"'user_endpoint', inbound_endpoint, user_id, 0, 'inbound'",
		"'user_endpoint', upstream_endpoint, user_id, 0, 'upstream'",
		"'user_endpoint', inbound_endpoint || ' -> ' || upstream_endpoint, user_id, 0, 'path'",
	} {
		require.Contains(t, dashboardDimensionUpsertSQL, want)
	}

	db, mock := newSQLMock(t)
	repo := newDashboardAggregationRepositoryWithSQL(db)
	start := time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)

	mock.ExpectExec(`SET LOCAL work_mem = '128MB'`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT EXISTS \(`).
		WithArgs(start, end).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectExec(`(?s)WITH base AS MATERIALIZED .*GROUP BY 1, 2, 3, 4, 5, 6, 7.*INSERT INTO usage_dashboard_hourly_dimensions`).
		WithArgs(sqlmock.AnyArg(), start, end).
		WillReturnResult(sqlmock.NewResult(0, 15))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage`).
		WithArgs(start, end).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, repo.upsertDimensionAggregates(context.Background(), start, end))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUpsertDimensionAggregatesHierarchicalRollupAndNoOpUpdateSkip(t *testing.T) {
	// Hierarchical CTEs shrink scans of `base` from 15 down to 3 (by_user_group, by_user_model, by_user_endpoint),
	// while keeping small-cardinality CTEs (by_model, by_endpoint) non-materialized to avoid temp-file spills.
	for _, cte := range []string{
		"by_user_group AS MATERIALIZED (",
		"by_user_model AS MATERIALIZED (",
		"by_model AS (",
		"by_user_endpoint AS MATERIALIZED (",
		"by_endpoint AS (",
	} {
		require.Contains(t, dashboardDimensionUpsertSQL, cte)
		require.Contains(t, dashboardDimensionFreshUpsertSQL, cte)
	}
	require.NotContains(t, dashboardDimensionUpsertSQL, "by_model AS MATERIALIZED (")
	require.NotContains(t, dashboardDimensionUpsertSQL, "by_endpoint AS MATERIALIZED (")
	require.NotContains(t, dashboardDimensionFreshUpsertSQL, "LEFT JOIN usage_dashboard_hourly_dimensions cur")
	require.Equal(t, 3, strings.Count(dashboardDimensionUpsertSQL, "FROM base GROUP BY"),
		"base materialized CTE should only be scanned 3 times (user_group, user_model, user_endpoint)")

	// Pre-insert LEFT JOIN skips unchanged rows before INSERT so PostgreSQL avoids row locks,
	// WAL churn, and dead tuples on minute ticks and hourly self-heal passes.
	require.Contains(t, dashboardDimensionUpsertSQL, "LEFT JOIN usage_dashboard_hourly_dimensions cur")
	require.Contains(t, dashboardDimensionUpsertSQL, "WHERE cur.bucket_start IS NULL")
	require.Contains(t, dashboardDimensionUpsertSQL, "d.total_cost::numeric(20, 10), d.actual_cost::numeric(20, 10), d.account_cost::numeric(20, 10)")

	// ON CONFLICT DO UPDATE also carries an IS DISTINCT FROM guard on all 10 metric columns
	// (and deliberately excludes computed_at so unchanged rows never trigger a rewrite).
	onConflictIdx := strings.Index(dashboardDimensionUpsertSQL, "ON CONFLICT (bucket_start, dimension_type, dimension_key, user_id, group_id, endpoint_type)")
	require.Greater(t, onConflictIdx, 0)
	conflictClause := dashboardDimensionUpsertSQL[onConflictIdx:]
	whereIdx := strings.Index(conflictClause, "WHERE (")
	require.Greater(t, whereIdx, 0, "ON CONFLICT DO UPDATE must include a WHERE ... IS DISTINCT FROM guard")
	guardClause := conflictClause[whereIdx:]
	require.Contains(t, guardClause, "IS DISTINCT FROM")
	require.NotContains(t, guardClause, "computed_at", "computed_at changes every run and must not force no-op updates")
	for _, col := range []string{
		"total_requests",
		"input_tokens",
		"output_tokens",
		"cache_creation_tokens",
		"cache_read_tokens",
		"total_cost",
		"actual_cost",
		"account_cost",
		"duration_count",
		"total_duration_ms",
	} {
		require.Contains(t, guardClause, "target."+col)
		require.Contains(t, guardClause, "EXCLUDED."+col)
	}
}

func TestUpsertDimensionAggregatesChunksMultiHourRanges(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("UTC"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	db, mock := newSQLMock(t)
	repo := newDashboardAggregationRepositoryWithSQL(db)
	start := time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)
	end := start.Add(3 * time.Hour)

	mock.ExpectExec(`SET LOCAL work_mem = '128MB'`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	for i := 0; i < 3; i++ {
		chunkStart := start.Add(time.Duration(i) * time.Hour)
		chunkEnd := chunkStart.Add(time.Hour)
		mock.ExpectQuery(`SELECT EXISTS \(`).
			WithArgs(chunkStart, chunkEnd).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(i == 1))
		mock.ExpectExec(`(?s)WITH base AS MATERIALIZED .*INSERT INTO usage_dashboard_hourly_dimensions AS target`).
			WithArgs("UTC", chunkStart, chunkEnd).
			WillReturnResult(sqlmock.NewResult(0, 10))
	}
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage .*ON CONFLICT \(bucket_start\) DO NOTHING`).
		WithArgs(start, end).
		WillReturnResult(sqlmock.NewResult(0, 3))

	require.NoError(t, repo.upsertDimensionAggregates(context.Background(), start, end))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSplitDimensionRollupChunks_DSTFallBackKeepsRepeatedHourTogether(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("America/New_York"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	// 2026-11-01 in America/New_York falls back at 02:00 EDT -> 01:00 EST:
	// 04:00 UTC = 00:00 EDT
	// 05:00 UTC = 01:00 EDT (first occurrence)
	// 06:00 UTC = 01:00 EST (repeated local hour — must stay in the same chunk as 05:00 UTC)
	// 07:00 UTC = 02:00 EST
	// 08:00 UTC = 03:00 EST
	start := time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)

	chunks := splitDimensionRollupChunks(start, end)
	require.Equal(t, []timeRange{
		{start: time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC), end: time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC)},
		{start: time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC), end: time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC)},
		{start: time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC), end: time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)},
	}, chunks)
}

func TestSplitDimensionRollupChunks_FractionalOffsetAlignsToLocalHours(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("Asia/Kolkata"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	// Asia/Kolkata is UTC+05:30, so local-hour buckets start at :30 UTC.
	// An unaligned UTC window 00:00..02:00 UTC must cut at 00:30 and 01:30 UTC so
	// 00:45, 01:10 and 01:15 UTC stay in the single 00:30..01:30 UTC (06:00 IST) chunk.
	start := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)

	chunks := splitDimensionRollupChunks(start, end)
	require.Equal(t, []timeRange{
		{start: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), end: time.Date(2026, 12, 5, 0, 30, 0, 0, time.UTC)},
		{start: time.Date(2026, 12, 5, 0, 30, 0, 0, time.UTC), end: time.Date(2026, 12, 5, 1, 30, 0, 0, time.UTC)},
		{start: time.Date(2026, 12, 5, 1, 30, 0, 0, time.UTC), end: time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)},
	}, chunks)
}

func TestSplitDimensionRollupChunks_MultiHourDSTFallBackKeepsRepeatedBucketsTogether(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("Antarctica/Troll"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	// Antarctica/Troll falls back 2 hours at 2026-10-25 01:00 UTC (03:00 +02 -> 01:00 +00):
	// 22:00 UTC = 00:00 +02
	// 23:00 UTC = 01:00 +02, 00:00 UTC = 02:00 +02
	// 01:00 UTC = 01:00 +00 (repeat), 02:00 UTC = 02:00 +00 (repeat), 03:00 UTC = 03:00 +00.
	start := time.Date(2026, 10, 24, 22, 0, 0, 0, time.UTC)
	end := time.Date(2026, 10, 25, 4, 0, 0, 0, time.UTC)

	require.False(t, isRepeatedLocalHour(time.Date(2026, 10, 24, 22, 0, 0, 0, time.UTC)))
	require.False(t, isRepeatedLocalHour(time.Date(2026, 10, 24, 23, 0, 0, 0, time.UTC)))
	require.False(t, isRepeatedLocalHour(time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC)))
	require.True(t, isRepeatedLocalHour(time.Date(2026, 10, 25, 1, 0, 0, 0, time.UTC)))
	require.True(t, isRepeatedLocalHour(time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC)))
	require.False(t, isRepeatedLocalHour(time.Date(2026, 10, 25, 3, 0, 0, 0, time.UTC)))

	chunks := splitDimensionRollupChunks(start, end)
	require.Equal(t, []timeRange{
		{start: time.Date(2026, 10, 24, 22, 0, 0, 0, time.UTC), end: time.Date(2026, 10, 24, 23, 0, 0, 0, time.UTC)},
		{start: time.Date(2026, 10, 24, 23, 0, 0, 0, time.UTC), end: time.Date(2026, 10, 25, 3, 0, 0, 0, time.UTC)},
		{start: time.Date(2026, 10, 25, 3, 0, 0, 0, time.UTC), end: time.Date(2026, 10, 25, 4, 0, 0, 0, time.UTC)},
	}, chunks)
}

func TestSplitDimensionRollupChunks_FractionalOffsetDSTRollbackIncludesInteriorBuckets(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("Pacific/Chatham"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	// Pacific/Chatham falls back 1 hour at 2026-04-04 13:45 UTC (03:45 +13:45 -> 02:45 +12:45):
	// 12:15..13:15 UTC = 02:00..03:00 +13:45 (local hour 02)
	// 13:15..15:15 UTC starts at 03:00 +13:45, rolls back at 13:45 UTC into 02:45 +12:45 (local hour 02!),
	// then continues through 03:00..04:00 +12:45. Both intervals touch local hour 02 and must stay merged.
	start := time.Date(2026, 4, 4, 12, 15, 0, 0, time.UTC)
	end := time.Date(2026, 4, 4, 16, 15, 0, 0, time.UTC)

	chunks := splitDimensionRollupChunks(start, end)
	require.Equal(t, []timeRange{
		{start: time.Date(2026, 4, 4, 12, 15, 0, 0, time.UTC), end: time.Date(2026, 4, 4, 15, 15, 0, 0, time.UTC)},
		{start: time.Date(2026, 4, 4, 15, 15, 0, 0, time.UTC), end: time.Date(2026, 4, 4, 16, 15, 0, 0, time.UTC)},
	}, chunks)
}

func TestAggregateRange_FractionalOffsetAlignsWindowAndChunksToLocalHours(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("Asia/Kolkata"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	loc := timezone.Location()
	db, mock := newSQLMock(t)
	repo := newDashboardAggregationRepositoryWithSQL(db)
	repo.clock = func() time.Time { return time.Date(2026, 12, 5, 5, 0, 0, 0, time.UTC) }
	repo.SetDashboardDimensionRollupsEnabled(true)

	// 00:00..02:00 UTC in Asia/Kolkata spans local hours 05:00..08:00 IST,
	// which corresponds to 23:30 UTC (prev day) .. 02:30 UTC.
	start := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	wantHourStart := time.Date(2026, 12, 4, 23, 30, 0, 0, time.UTC).In(loc)
	wantHourEnd := time.Date(2026, 12, 5, 2, 30, 0, 0, time.UTC).In(loc)

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_users`).
		WithArgs(wantHourStart, wantHourEnd, "Asia/Kolkata").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_daily_users`).
		WithArgs(wantHourStart, wantHourEnd, "Asia/Kolkata").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly\b`).
		WithArgs(wantHourStart, wantHourEnd).
		WillReturnResult(sqlmock.NewResult(0, 3))

	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtext\('usage_subsite_hourly_membership'\)\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SET LOCAL work_mem = '128MB'`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	for i := 0; i < 3; i++ {
		chunkStart := wantHourStart.Add(time.Duration(i) * time.Hour)
		chunkEnd := chunkStart.Add(time.Hour)
		mock.ExpectQuery(`SELECT EXISTS \(`).
			WithArgs(chunkStart, chunkEnd).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectExec(`(?s)WITH base AS MATERIALIZED .*INSERT INTO usage_dashboard_hourly_dimensions AS target`).
			WithArgs("Asia/Kolkata", chunkStart, chunkEnd).
			WillReturnResult(sqlmock.NewResult(0, 10))
	}
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage`).
		WithArgs(wantHourStart, wantHourEnd).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`(?s)pg_advisory_xact_lock\(hashtext\('usage_api_key_daily:' \|\| d\)\)`).
		WithArgs(`{"2026-12-05"}`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	for i := 0; i < 3; i++ {
		chunkStart := wantHourStart.Add(time.Duration(i) * time.Hour)
		chunkEnd := chunkStart.Add(time.Hour)
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_model_hourly AS target`).
			WithArgs("Asia/Kolkata", chunkStart, chunkEnd).
			WillReturnResult(sqlmock.NewResult(0, 2))
	}
	mock.ExpectExec(`(?s)INSERT INTO usage_api_key_model_daily AS target`).
		WithArgs("Asia/Kolkata", sqlmock.AnyArg(), sqlmock.AnyArg(), `{"2026-12-05"}`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, api_key_model_computed_at\)`).
		WithArgs(wantHourStart, wantHourEnd).
		WillReturnResult(sqlmock.NewResult(0, 3))
	for i := 0; i < 3; i++ {
		chunkStart := wantHourStart.Add(time.Duration(i) * time.Hour)
		chunkEnd := chunkStart.Add(time.Hour)
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_hourly AS target`).
			WithArgs(chunkStart, chunkEnd).
			WillReturnResult(sqlmock.NewResult(0, 2))
	}
	mock.ExpectExec(`(?s)INSERT INTO usage_api_key_daily AS target`).
		WithArgs("Asia/Kolkata", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, api_key_computed_at\)`).
		WithArgs(wantHourStart, wantHourEnd).
		WillReturnResult(sqlmock.NewResult(0, 3))
	for i := 0; i < 3; i++ {
		chunkStart := wantHourStart.Add(time.Duration(i) * time.Hour)
		chunkEnd := chunkStart.Add(time.Hour)
		mock.ExpectExec(`(?s)INSERT INTO usage_account_hourly AS target`).
			WithArgs("Asia/Kolkata", chunkStart, chunkEnd).
			WillReturnResult(sqlmock.NewResult(0, 2))
	}
	mock.ExpectExec(`(?s)INSERT INTO usage_account_daily AS target`).
		WithArgs("Asia/Kolkata", sqlmock.AnyArg(), sqlmock.AnyArg(), `{"2026-12-05"}`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_computed_at\)`).
		WithArgs(wantHourStart, wantHourEnd).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_daily_computed_at\)`).
		WithArgs(wantHourStart, wantHourEnd).
		WillReturnResult(sqlmock.NewResult(0, 3))
	for i := 0; i < 3; i++ {
		chunkStart := wantHourStart.Add(time.Duration(i) * time.Hour)
		chunkEnd := chunkStart.Add(time.Hour)
		mock.ExpectExec(`(?s)INSERT INTO usage_account_hourly_dimensions AS target`).
			WithArgs("Asia/Kolkata", chunkStart, chunkEnd).
			WillReturnResult(sqlmock.NewResult(0, 6))
	}
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_dim_computed_at\)`).
		WithArgs(wantHourStart, wantHourEnd).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_dim_ext_computed_at\)`).
		WithArgs(wantHourStart, wantHourEnd).
		WillReturnResult(sqlmock.NewResult(0, 3))
	for i := 0; i < 3; i++ {
		chunkStart := wantHourStart.Add(time.Duration(i) * time.Hour)
		chunkEnd := chunkStart.Add(time.Hour)
		mock.ExpectExec(`(?s)INSERT INTO usage_group_hourly_dimensions AS target`).
			WithArgs("Asia/Kolkata", chunkStart, chunkEnd).
			WillReturnResult(sqlmock.NewResult(0, 7))
	}
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, group_dim_computed_at\)`).
		WithArgs(wantHourStart, wantHourEnd).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectQuery(`SELECT \(SELECT system_identifier::text FROM pg_control_system\(\)\) \|\| '\|' \|\| pg_current_snapshot\(\)::text`).
		WillReturnRows(sqlmock.NewRows([]string{"snap"}).AddRow("731234567890|100:100:"))
	for i := 0; i < 3; i++ {
		chunkStart := wantHourStart.Add(time.Duration(i) * time.Hour)
		chunkEnd := chunkStart.Add(time.Hour)
		mock.ExpectExec(`(?s)INSERT INTO usage_subsite_hourly AS target`).
			WithArgs("Asia/Kolkata", chunkStart, chunkEnd).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, subsite_computed_at, subsite_snapshot\)`).
		WithArgs(wantHourStart, wantHourEnd, "731234567890|100:100:").
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_daily\b`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.AggregateRange(context.Background(), start, end))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDSTFallBackPartialRepeatedLocalHourSkippedAndFullSpanCovered(t *testing.T) {
	origTZ := timezone.Name()
	require.NoError(t, timezone.Init("America/New_York"))
	t.Cleanup(func() { _ = timezone.Init(origTZ) })

	loc := timezone.Location()
	// 2026-11-01 America/New_York fall-back:
	//   04:00Z..05:00Z = 00:00 EDT (unique)
	//   05:00Z..06:00Z = 01:00 EDT (1st occurrence)
	//   06:00Z..07:00Z = 01:00 EST (2nd occurrence)
	//   07:00Z..08:00Z = 02:00 EST (unique)
	h04 := time.Date(2026, 11, 1, 4, 0, 0, 0, time.UTC)
	h05 := time.Date(2026, 11, 1, 5, 0, 0, 0, time.UTC)
	h06 := time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC)
	h07 := time.Date(2026, 11, 1, 7, 0, 0, 0, time.UTC)

	require.False(t, isPartialRepeatedLocalHourRange(h04, h05, loc))
	require.True(t, isPartialRepeatedLocalHourRange(h05, h06, loc))
	require.True(t, isPartialRepeatedLocalHourRange(h06, h07, loc))
	require.False(t, isPartialRepeatedLocalHourRange(h05, h07, loc))

	t.Run("partial repeated hour [05:00Z, 06:00Z) writes nothing and does not stamp coverage", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		ctx := context.Background()

		require.NoError(t, repo.upsertDimensionAggregates(ctx, h05, h06))
		require.NoError(t, repo.upsertHighROIClosedHourRollups(ctx, h05, h06))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("mixed window [04:00Z, 06:00Z) writes and stamps only [04:00Z, 05:00Z)", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		ctx := context.Background()

		mock.ExpectExec(`SET LOCAL work_mem = '128MB'`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT EXISTS \(`).
			WithArgs(h04, h05).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimensions AS target`).
			WithArgs("America/New_York", h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 5))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, computed_at\)`).
			WithArgs(h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, repo.upsertDimensionAggregates(ctx, h04, h06))

		mock.ExpectExec(`(?s)pg_advisory_xact_lock\(hashtext\('usage_api_key_daily:' \|\| d\)\)`).
			WithArgs(`{"2026-11-01"}`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_model_hourly AS target`).
			WithArgs("America/New_York", h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_model_daily AS target`).
			WithArgs("America/New_York", sqlmock.AnyArg(), sqlmock.AnyArg(), `{"2026-11-01"}`).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, api_key_model_computed_at\)`).
			WithArgs(h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_hourly AS target`).
			WithArgs(h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_daily AS target`).
			WithArgs("America/New_York", sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, api_key_computed_at\)`).
			WithArgs(h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_account_hourly AS target`).
			WithArgs("America/New_York", h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_account_daily AS target`).
			WithArgs("America/New_York", sqlmock.AnyArg(), sqlmock.AnyArg(), `{"2026-11-01"}`).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_computed_at\)`).
			WithArgs(h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_daily_computed_at\)`).
			WithArgs(h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_account_hourly_dimensions AS target`).
			WithArgs("America/New_York", h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 4))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_dim_computed_at\)`).
			WithArgs(h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_dim_ext_computed_at\)`).
			WithArgs(h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_group_hourly_dimensions AS target`).
			WithArgs("America/New_York", h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 7))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, group_dim_computed_at\)`).
			WithArgs(h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT \(SELECT system_identifier::text FROM pg_control_system\(\)\) \|\| '\|' \|\| pg_current_snapshot\(\)::text`).
			WillReturnRows(sqlmock.NewRows([]string{"snap"}).AddRow("731234567890|101:101:"))
		mock.ExpectExec(`(?s)INSERT INTO usage_subsite_hourly AS target`).
			WithArgs("America/New_York", h04, h05).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, subsite_computed_at, subsite_snapshot\)`).
			WithArgs(h04, h05, "731234567890|101:101:").
			WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, repo.upsertHighROIClosedHourRollups(ctx, h04, h06))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("full repeated hour [05:00Z, 07:00Z) merges into one 2h chunk and stamps covered", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		ctx := context.Background()

		mock.ExpectExec(`SET LOCAL work_mem = '128MB'`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT EXISTS \(`).
			WithArgs(h05, h07).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimensions AS target`).
			WithArgs("America/New_York", h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 8))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, computed_at\)`).
			WithArgs(h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 2))
		require.NoError(t, repo.upsertDimensionAggregates(ctx, h05, h07))

		mock.ExpectExec(`(?s)pg_advisory_xact_lock\(hashtext\('usage_api_key_daily:' \|\| d\)\)`).
			WithArgs(`{"2026-11-01"}`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_model_hourly AS target`).
			WithArgs("America/New_York", h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_model_daily AS target`).
			WithArgs("America/New_York", sqlmock.AnyArg(), sqlmock.AnyArg(), `{"2026-11-01"}`).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, api_key_model_computed_at\)`).
			WithArgs(h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_hourly AS target`).
			WithArgs(h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectExec(`(?s)INSERT INTO usage_api_key_daily AS target`).
			WithArgs("America/New_York", sqlmock.AnyArg(), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, api_key_computed_at\)`).
			WithArgs(h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_account_hourly AS target`).
			WithArgs("America/New_York", h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectExec(`(?s)INSERT INTO usage_account_daily AS target`).
			WithArgs("America/New_York", sqlmock.AnyArg(), sqlmock.AnyArg(), `{"2026-11-01"}`).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_computed_at\)`).
			WithArgs(h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_daily_computed_at\)`).
			WithArgs(h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_account_hourly_dimensions AS target`).
			WithArgs("America/New_York", h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 6))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_dim_computed_at\)`).
			WithArgs(h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, account_dim_ext_computed_at\)`).
			WithArgs(h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_group_hourly_dimensions AS target`).
			WithArgs("America/New_York", h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 7))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, group_dim_computed_at\)`).
			WithArgs(h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectQuery(`SELECT \(SELECT system_identifier::text FROM pg_control_system\(\)\) \|\| '\|' \|\| pg_current_snapshot\(\)::text`).
			WillReturnRows(sqlmock.NewRows([]string{"snap"}).AddRow("731234567890|102:102:"))
		mock.ExpectExec(`(?s)INSERT INTO usage_subsite_hourly AS target`).
			WithArgs("America/New_York", h05, h07).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage \(bucket_start, subsite_computed_at, subsite_snapshot\)`).
			WithArgs(h05, h07, "731234567890|102:102:").
			WillReturnResult(sqlmock.NewResult(0, 2))
		require.NoError(t, repo.upsertHighROIClosedHourRollups(ctx, h05, h07))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
