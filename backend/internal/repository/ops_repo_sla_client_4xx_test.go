//go:build unit

package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestOpsTraffic1mUpsertSQL_ExcludesClient4xxFromSLA(t *testing.T) {
	t.Parallel()

	require.Contains(
		t,
		opsTraffic1mUpsertSQL,
		"COUNT(*) FILTER (WHERE client_status_code >= 400 AND NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND client_status_code < 500))::bigint AS error_count_sla",
		"1m rollup error_count_sla must exclude client 4xx (DDoS malformed 400s) while keeping 5xx and NULL error_owner rows",
	)
	require.Contains(
		t,
		opsTraffic1mUpsertSQL,
		"COUNT(*) FILTER (WHERE client_status_code >= 400)::bigint AS error_count_total",
		"error_count_total must continue counting all >=400 errors",
	)
}

func TestOpsRepoDashboard_QueryErrorCounts_ExcludesClient4xxFromSLA(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery(`(?s)`+
		regexp.QuoteMeta("COALESCE(COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 400 AND NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND COALESCE(status_code, 0) < 500)), 0) AS error_sla"),
	).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"error_total", "business_limited", "error_sla",
			"upstream_excl", "upstream_429", "upstream_529",
		}).AddRow(int64(758), int64(0), int64(575), int64(540), int64(0), int64(0)))

	repo := &opsRepository{db: db}
	start := time.Date(2026, 12, 7, 9, 38, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	total, bizLim, sla, upExcl, up429, up529, qErr := repo.queryErrorCounts(
		context.Background(),
		&service.OpsDashboardFilter{},
		start,
		end,
	)
	require.NoError(t, qErr)
	require.Equal(t, int64(758), total)
	require.Equal(t, int64(0), bizLim)
	require.Equal(t, int64(575), sla)
	require.Equal(t, int64(540), upExcl)
	require.Equal(t, int64(0), up429)
	require.Equal(t, int64(0), up529)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepoPreagg_UpsertHourlyMetrics_ExcludesClient4xxFromSLA(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectExec(`(?s)`+
		regexp.QuoteMeta("COUNT(*) FILTER (WHERE COALESCE(client_status_code, 0) >= 400 AND NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND COALESCE(client_status_code, 0) < 500)) AS error_count_sla"),
	).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	repo := &opsRepository{db: db}
	start := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	require.NoError(t, repo.UpsertHourlyMetrics(context.Background(), start, start.Add(time.Hour)))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepoTrends_QueryErrorTrendPointsRaw_ExcludesClient4xxFromSLA(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 12, 7, 9, 38, 0, 0, time.UTC)
	end := start.Add(time.Minute)

	mock.ExpectQuery(`(?s)`+
		regexp.QuoteMeta("COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 400 AND NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND COALESCE(status_code, 0) < 500)) AS error_sla"),
	).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"bucket", "error_total", "business_limited", "error_sla",
			"upstream_excl", "upstream_429", "upstream_529",
		}).AddRow(start, int64(758), int64(0), int64(575), int64(540), int64(0), int64(0)))

	repo := &opsRepository{db: db}
	pts, qErr := repo.queryErrorTrendPointsRaw(context.Background(), &service.OpsDashboardFilter{}, start, end, 60)
	require.NoError(t, qErr)
	require.Len(t, pts, 1)
	require.Equal(t, int64(758), pts[0].ErrorCountTotal)
	require.Equal(t, int64(575), pts[0].ErrorCountSLA)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepoTrends_GetErrorDistribution_ExcludesClient4xxFromSLA(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 12, 7, 9, 38, 0, 0, time.UTC)
	end := start.Add(time.Minute)

	mock.ExpectQuery(`(?s)`+
		regexp.QuoteMeta("COUNT(*) FILTER (WHERE NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND COALESCE(status_code, 0) < 500)) AS sla"),
	).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{
			"status_code", "total", "sla", "business_limited",
		}).AddRow(400, int64(183), int64(0), int64(0)).AddRow(503, int64(573), int64(573), int64(0)))

	repo := &opsRepository{db: db}
	resp, qErr := repo.GetErrorDistribution(context.Background(), &service.OpsDashboardFilter{
		StartTime: start,
		EndTime:   end,
	})
	require.NoError(t, qErr)
	require.Equal(t, int64(756), resp.Total)
	require.Len(t, resp.Items, 2)
	require.Equal(t, int64(0), resp.Items[0].SLA)
	require.Equal(t, int64(573), resp.Items[1].SLA)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestOpsRepoTraffic1m_GetGateway5xxRateSnapshot_SingleRepeatableReadTransaction(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 12, 7, 9, 38, 0, 0, time.UTC)
	end := start.Add(time.Minute)

	t.Run("rollup_single_query_in_snapshot", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)FROM ops_traffic_metrics_1m`).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket"}).AddRow(int64(1), start))
		mock.ExpectQuery(`(?s)SUM\(success_count\).*SUM\(error_count_sla\).*SUM\(gateway_5xx_count\).*SUM\(upstream_5xx_count\)`).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"success", "err_sla", "gw5xx", "up5xx"}).AddRow(int64(2227), int64(575), int64(33), int64(540)))
		mock.ExpectRollback()

		repo := &opsRepository{db: db}
		snap, qErr := repo.GetGateway5xxRateSnapshot(context.Background(), start, end, "", nil)
		require.NoError(t, qErr)
		require.NotNil(t, snap)
		require.Equal(t, int64(2802), snap.RequestCountSLA)
		require.Equal(t, int64(33), snap.Gateway5xx)
		require.Equal(t, int64(540), snap.Upstream5xx)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("raw_fallback_in_same_snapshot", func(t *testing.T) {
		t.Parallel()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)FROM ops_traffic_metrics_1m`).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"covered_minutes", "max_bucket"}).AddRow(int64(0), nil))
		mock.ExpectQuery(`(?s)FROM usage_logs`).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"success_count", "token_consumed"}).AddRow(int64(12000), int64(0)))
		mock.ExpectQuery(`(?s)`+
			regexp.QuoteMeta("COALESCE(COUNT(*) FILTER (WHERE COALESCE(status_code, 0) >= 400 AND NOT is_business_limited AND NOT (COALESCE(error_owner, '') = 'client' AND COALESCE(status_code, 0) < 500)), 0) AS error_sla"),
		).
			WithArgs(start, end).
			WillReturnRows(sqlmock.NewRows([]string{"error_sla", "gateway_5xx", "upstream_5xx"}).AddRow(int64(3626), int64(2797), int64(829)))
		mock.ExpectRollback()

		repo := &opsRepository{db: db}
		snap, qErr := repo.GetGateway5xxRateSnapshot(context.Background(), start, end, "", nil)
		require.NoError(t, qErr)
		require.NotNil(t, snap)
		require.Equal(t, int64(15626), snap.RequestCountSLA)
		require.Equal(t, int64(2797), snap.Gateway5xx)
		require.Equal(t, int64(829), snap.Upstream5xx)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
