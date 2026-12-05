package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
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

	mock.ExpectExec(`(?s)WITH base AS MATERIALIZED .*GROUP BY 1, 2, 3, 4, 5, 6, 7.*INSERT INTO usage_dashboard_hourly_dimensions`).
		WithArgs(sqlmock.AnyArg(), start, end).
		WillReturnResult(sqlmock.NewResult(0, 15))
	mock.ExpectExec(`(?s)INSERT INTO usage_dashboard_hourly_dimension_coverage`).
		WithArgs(start, end).
		WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, repo.upsertDimensionAggregates(context.Background(), start, end))
	require.NoError(t, mock.ExpectationsWereMet())
}
