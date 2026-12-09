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
	expectedFrom := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	expectedTo := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	mock.ExpectExec(regexp.QuoteMeta("SELECT public.ensure_usage_logs_partition($1, $2, $3)")).
		WithArgs("usage_logs_202612", expectedFrom, expectedTo).
		WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, repo.createUsageLogsPartition(context.Background(), target))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDropUsageLogsPartitionWithRollupInvalidationCallsHelper(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	monthStart := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE group_usage_rollup_state`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("SELECT public.drop_usage_logs_partition($1)")).
		WithArgs("usage_logs_202608").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	require.NoError(t, dropUsageLogsPartitionWithRollupInvalidation(context.Background(), db, "usage_logs_202608", monthStart))
	require.NoError(t, mock.ExpectationsWereMet())
}
