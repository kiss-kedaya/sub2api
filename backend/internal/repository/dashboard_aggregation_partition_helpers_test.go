//go:build unit

package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestDashboardAggregationCreateUsageLogsPartitionCallsHelper(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := &dashboardAggregationRepository{sql: db}
	target := time.Date(2026, 12, 19, 14, 30, 0, 0, time.FixedZone("CST", 8*3600))

	mock.ExpectExec(regexp.QuoteMeta("SELECT public.ensure_usage_logs_partition($1, $2::date, $3::date)")).
		WithArgs("usage_logs_202612", "2026-12-01", "2027-01-01").
		WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, repo.createUsageLogsPartition(context.Background(), target))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDropUsageLogsPartitionWithRollupInvalidationCallsHelper(t *testing.T) {
	setGroupUsageRollupTestTimezone(t)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	monthStart := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT id FROM usage_group_rollup_state.*FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectExec(`UPDATE usage_group_rollup_state`).
		WithArgs(monthStart, "Asia/Shanghai").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("SELECT public.drop_usage_logs_partition($1)")).
		WithArgs("usage_logs_202608").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	require.NoError(t, dropUsageLogsPartitionWithRollupInvalidation(context.Background(), db, "usage_logs_202608", monthStart))
	require.NoError(t, mock.ExpectationsWereMet())
}
