package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

const usageBillingDedupCleanupQueryPattern = `(?s)WITH batch AS MATERIALIZED .*WHERE id > \$1\s+ORDER BY id\s+LIMIT \$2.*WHERE created_at < \$3.*ON CONFLICT \(request_id, api_key_id\) DO NOTHING.*DELETE FROM usage_billing_dedup.*WHERE id IN \(SELECT id FROM victims\).*RETURNING id.*SELECT COUNT\(\*\), COALESCE\(MAX\(id\), \$1\) FROM deleted`

func TestDashboardAggregationRepositoryCleanupUsageBillingDedup(t *testing.T) {
	type batch struct {
		affected   int64
		nextCursor int64
	}
	for _, tc := range []struct {
		name    string
		batches []batch
	}{
		{"multiple_batches_advance_cursor", []batch{{10000, 10003}, {10000, 20007}, {3, 20012}}},
		{"partial_batch_stops", []batch{{3, 12}}},
		{"empty_head_stops", []batch{{0, 0}}},
		{"head_without_expired_rows_stops", []batch{{0, 0}}},
		{"full_batch_then_empty_head_stops", []batch{{10000, 10003}, {0, 10003}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newSQLMock(t)
			repo := newDashboardAggregationRepositoryWithSQL(db)
			cutoff := time.Date(2026, 8, 19, 8, 0, 0, 0, time.FixedZone("UTC+8", 8*60*60))
			var cursor int64
			for _, result := range tc.batches {
				mock.ExpectQuery(usageBillingDedupCleanupQueryPattern).
					WithArgs(cursor, usageBillingDedupCleanupBatchSize, cutoff.UTC()).
					WillReturnRows(sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(result.affected, result.nextCursor)).
					RowsWillBeClosed()
				cursor = result.nextCursor
			}

			require.NoError(t, repo.CleanupUsageBillingDedup(context.Background(), cutoff))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDashboardAggregationRepositoryCleanupUsageBillingDedupRestartsCursor(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := newDashboardAggregationRepositoryWithSQL(db)
	cutoff := time.Date(2026, 8, 19, 0, 0, 0, 0, time.UTC)
	for range 2 {
		mock.ExpectQuery(usageBillingDedupCleanupQueryPattern).
			WithArgs(int64(0), usageBillingDedupCleanupBatchSize, cutoff).
			WillReturnRows(sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(1, 42))
		require.NoError(t, repo.CleanupUsageBillingDedup(context.Background(), cutoff))
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDashboardAggregationRepositoryCleanupUsageBillingDedupReturnsError(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows *sqlmock.Rows
	}{
		{name: "query_error"},
		{name: "row_error", rows: sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(0, 0).RowError(0, sql.ErrConnDone)},
		{name: "close_error", rows: sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(0, 0).CloseError(sql.ErrConnDone)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := newSQLMock(t)
			repo := newDashboardAggregationRepositoryWithSQL(db)
			cutoff := time.Now().UTC()
			query := mock.ExpectQuery(usageBillingDedupCleanupQueryPattern).
				WithArgs(int64(0), usageBillingDedupCleanupBatchSize, cutoff)
			if tc.rows == nil {
				query.WillReturnError(sql.ErrConnDone)
			} else {
				query.WillReturnRows(tc.rows)
			}

			require.ErrorIs(t, repo.CleanupUsageBillingDedup(context.Background(), cutoff), sql.ErrConnDone)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDashboardAggregationRepositoryCleanupUsageBillingDedupBounded_QuotaAndSleep(t *testing.T) {
	cutoff := time.Date(2026, 8, 19, 0, 0, 0, 0, time.UTC)

	t.Run("hits_quota_reports_more_remaining_and_pauses_between_batches_only", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		var pauses []time.Duration
		repo.cleanupSleepFn = func(_ context.Context, d time.Duration) error {
			pauses = append(pauses, d)
			return nil
		}

		mock.ExpectQuery(usageBillingDedupCleanupQueryPattern).
			WithArgs(int64(0), usageBillingDedupCleanupBatchSize, cutoff).
			WillReturnRows(sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(usageBillingDedupCleanupBatchSize, 10000)).
			RowsWillBeClosed()
		mock.ExpectQuery(usageBillingDedupCleanupQueryPattern).
			WithArgs(int64(10000), usageBillingDedupCleanupBatchSize, cutoff).
			WillReturnRows(sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(usageBillingDedupCleanupBatchSize, 20000)).
			RowsWillBeClosed()

		more, err := repo.CleanupUsageBillingDedupBounded(context.Background(), cutoff, 0)
		require.NoError(t, err)
		require.True(t, more, "two full batches hit quota and must report moreRemaining=true")
		require.Equal(t, []time.Duration{defaultRetentionCleanupBatchPause}, pauses, "pause once between batch 1 and batch 2, never after final batch")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("partial_second_batch_reports_drained", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		repo.cleanupBatchPause = 0

		mock.ExpectQuery(usageBillingDedupCleanupQueryPattern).
			WithArgs(int64(0), usageBillingDedupCleanupBatchSize, cutoff).
			WillReturnRows(sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(usageBillingDedupCleanupBatchSize, 10000)).
			RowsWillBeClosed()
		mock.ExpectQuery(usageBillingDedupCleanupQueryPattern).
			WithArgs(int64(10000), usageBillingDedupCleanupBatchSize, cutoff).
			WillReturnRows(sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(42, 10042)).
			RowsWillBeClosed()

		more, err := repo.CleanupUsageBillingDedupBounded(context.Background(), cutoff, 2)
		require.NoError(t, err)
		require.False(t, more)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("partial_first_batch_skips_sleep", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		sleepCalls := 0
		repo.cleanupSleepFn = func(_ context.Context, _ time.Duration) error {
			sleepCalls++
			return nil
		}

		mock.ExpectQuery(usageBillingDedupCleanupQueryPattern).
			WithArgs(int64(0), usageBillingDedupCleanupBatchSize, cutoff).
			WillReturnRows(sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(5, 5)).
			RowsWillBeClosed()

		more, err := repo.CleanupUsageBillingDedupBounded(context.Background(), cutoff, 2)
		require.NoError(t, err)
		require.False(t, more)
		require.Zero(t, sleepCalls)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestDashboardAggregationRepositoryCleanupUsageBillingDedupBounded_SleepRespectsContextDone(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := newDashboardAggregationRepositoryWithSQL(db)
	repo.cleanupBatchPause = 5 * time.Second
	cutoff := time.Date(2026, 8, 19, 0, 0, 0, 0, time.UTC)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mock.ExpectQuery(usageBillingDedupCleanupQueryPattern).
		WithArgs(int64(0), usageBillingDedupCleanupBatchSize, cutoff).
		WillReturnRows(sqlmock.NewRows([]string{"count", "next_cursor"}).AddRow(usageBillingDedupCleanupBatchSize, 10000)).
		RowsWillBeClosed()

	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	started := time.Now()
	more, err := repo.CleanupUsageBillingDedupBounded(ctx, cutoff, 2)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, more)
	require.Less(t, time.Since(started), time.Second, "inter-batch sleep must abort promptly on ctx.Done()")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDashboardAggregationRepositoryCleanupUsageLogsBounded_QuotaAndSleepRespectsContextDone(t *testing.T) {
	cutoff := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)

	t.Run("bounded_quota_returns_more_remaining_without_sync", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		var pauses []time.Duration
		repo.cleanupSleepFn = func(_ context.Context, d time.Duration) error {
			pauses = append(pauses, d)
			return nil
		}

		mock.ExpectQuery(`SELECT EXISTS`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		for range 2 {
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT id FROM usage_group_rollup_state.*FOR UPDATE`).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
			mock.ExpectExec(`UPDATE usage_group_rollup_state SET retained_from = GREATEST\(retained_from, \$1\)`).
				WithArgs(cutoff).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`(?s)SELECT ctid.*ORDER BY created_at ASC, id ASC.*DELETE FROM usage_logs`).
				WithArgs(cutoff, usageLogsCleanupBatchSize).
				WillReturnResult(sqlmock.NewResult(0, usageLogsCleanupBatchSize))
			mock.ExpectCommit()
		}

		more, err := repo.CleanupUsageLogsBounded(context.Background(), cutoff, 0)
		require.NoError(t, err)
		require.True(t, more)
		require.Equal(t, []time.Duration{defaultRetentionCleanupBatchPause}, pauses)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sleep_aborts_on_context_cancel", func(t *testing.T) {
		db, mock := newSQLMock(t)
		repo := newDashboardAggregationRepositoryWithSQL(db)
		repo.cleanupBatchPause = 5 * time.Second

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		mock.ExpectQuery(`SELECT EXISTS`).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM usage_group_rollup_state.*FOR UPDATE`).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
		mock.ExpectExec(`UPDATE usage_group_rollup_state SET retained_from = GREATEST\(retained_from, \$1\)`).
			WithArgs(cutoff).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`(?s)SELECT ctid.*ORDER BY created_at ASC, id ASC.*DELETE FROM usage_logs`).
			WithArgs(cutoff, usageLogsCleanupBatchSize).
			WillReturnResult(sqlmock.NewResult(0, usageLogsCleanupBatchSize))
		mock.ExpectCommit()

		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()

		started := time.Now()
		more, err := repo.CleanupUsageLogsBounded(ctx, cutoff, 2)
		require.ErrorIs(t, err, context.Canceled)
		require.True(t, more)
		require.Less(t, time.Since(started), time.Second)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
