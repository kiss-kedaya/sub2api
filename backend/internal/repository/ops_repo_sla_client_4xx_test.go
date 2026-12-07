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
