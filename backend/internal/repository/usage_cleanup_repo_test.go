package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func expectOpsTraffic1mBucketInvalidation(mock sqlmock.Sqlmock, buckets []time.Time) {
	mock.ExpectExec(regexp.QuoteMeta(opsTraffic1mAdvisoryLockSQL)).
		WithArgs(opsTraffic1mAdvisoryLockKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SAVEPOINT ops_traffic_1m_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ops_traffic_metrics_1m\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
		WithArgs(pq.Array(buckets)).
		WillReturnResult(sqlmock.NewResult(0, int64(len(buckets))))
	mock.ExpectExec(`RELEASE SAVEPOINT ops_traffic_1m_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
}

func expectDashboardHourlyCoverageInvalidation(mock sqlmock.Sqlmock, hourBuckets []time.Time) {
	mock.ExpectExec(`SAVEPOINT dashboard_hourly_coverage_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM usage_dashboard_hourly_dimension_coverage\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
		WithArgs(pq.Array(hourBuckets)).
		WillReturnResult(sqlmock.NewResult(0, int64(len(hourBuckets))))
	mock.ExpectExec(`RELEASE SAVEPOINT dashboard_hourly_coverage_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
}

func newSQLMock(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db, mock
}

func setUsageCleanupRollupTestTimezone(t *testing.T) {
	t.Helper()
	useGroupUsageRepositoryTestTimezone(t, "Asia/Shanghai")
}

func TestNewUsageCleanupRepository(t *testing.T) {
	db, _ := newSQLMock(t)
	repo := NewUsageCleanupRepository(nil, db)
	require.NotNil(t, repo)
}

func TestUsageCleanupRepositoryCreateTask(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	task := &service.UsageCleanupTask{
		Status:    service.UsageCleanupStatusPending,
		Filters:   service.UsageCleanupFilters{StartTime: start, EndTime: end},
		CreatedBy: 12,
	}
	now := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery("INSERT INTO usage_cleanup_tasks").
		WithArgs(task.Status, sqlmock.AnyArg(), task.CreatedBy, task.DeletedRows).
		WillReturnRows(sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(int64(1), now, now))

	err := repo.CreateTask(context.Background(), task)
	require.NoError(t, err)
	require.Equal(t, int64(1), task.ID)
	require.Equal(t, now, task.CreatedAt)
	require.Equal(t, now, task.UpdatedAt)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryCreateTaskNil(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	err := repo.CreateTask(context.Background(), nil)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryCreateTaskQueryError(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	task := &service.UsageCleanupTask{
		Status:    service.UsageCleanupStatusPending,
		Filters:   service.UsageCleanupFilters{StartTime: time.Now(), EndTime: time.Now().Add(time.Hour)},
		CreatedBy: 1,
	}

	mock.ExpectQuery("INSERT INTO usage_cleanup_tasks").
		WithArgs(task.Status, sqlmock.AnyArg(), task.CreatedBy, task.DeletedRows).
		WillReturnError(sql.ErrConnDone)

	err := repo.CreateTask(context.Background(), task)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryListTasksEmpty(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM usage_cleanup_tasks").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))

	tasks, result, err := repo.ListTasks(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Empty(t, tasks)
	require.Equal(t, int64(0), result.Total)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryListTasks(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	filters := service.UsageCleanupFilters{StartTime: start, EndTime: end}
	filtersJSON, err := json.Marshal(filters)
	require.NoError(t, err)

	createdAt := time.Date(2024, 1, 2, 12, 0, 0, 0, time.UTC)
	updatedAt := createdAt.Add(time.Minute)
	rows := sqlmock.NewRows([]string{
		"id", "status", "filters", "created_by", "deleted_rows", "error_message",
		"canceled_by", "canceled_at",
		"started_at", "finished_at", "created_at", "updated_at",
	}).AddRow(
		int64(1),
		service.UsageCleanupStatusSucceeded,
		filtersJSON,
		int64(2),
		int64(9),
		"error",
		nil,
		nil,
		start,
		end,
		createdAt,
		updatedAt,
	)

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM usage_cleanup_tasks").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery("SELECT id, status, filters, created_by, deleted_rows, error_message").
		WithArgs(20, 0).
		WillReturnRows(rows)

	tasks, result, err := repo.ListTasks(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	require.Equal(t, int64(1), tasks[0].ID)
	require.Equal(t, service.UsageCleanupStatusSucceeded, tasks[0].Status)
	require.Equal(t, int64(2), tasks[0].CreatedBy)
	require.Equal(t, int64(9), tasks[0].DeletedRows)
	require.NotNil(t, tasks[0].ErrorMsg)
	require.Equal(t, "error", *tasks[0].ErrorMsg)
	require.NotNil(t, tasks[0].StartedAt)
	require.NotNil(t, tasks[0].FinishedAt)
	require.Equal(t, int64(1), result.Total)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryListTasksQueryError(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM usage_cleanup_tasks").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(2)))
	mock.ExpectQuery("SELECT id, status, filters, created_by, deleted_rows, error_message").
		WithArgs(20, 0).
		WillReturnError(sql.ErrConnDone)

	_, _, err := repo.ListTasks(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20})
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryListTasksInvalidFilters(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	rows := sqlmock.NewRows([]string{
		"id", "status", "filters", "created_by", "deleted_rows", "error_message",
		"canceled_by", "canceled_at",
		"started_at", "finished_at", "created_at", "updated_at",
	}).AddRow(
		int64(1),
		service.UsageCleanupStatusSucceeded,
		[]byte("not-json"),
		int64(2),
		int64(9),
		nil,
		nil,
		nil,
		nil,
		nil,
		time.Now().UTC(),
		time.Now().UTC(),
	)

	mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM usage_cleanup_tasks").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery("SELECT id, status, filters, created_by, deleted_rows, error_message").
		WithArgs(20, 0).
		WillReturnRows(rows)

	_, _, err := repo.ListTasks(context.Background(), pagination.PaginationParams{Page: 1, PageSize: 20})
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryClaimNextPendingTaskNone(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectQuery("UPDATE usage_cleanup_tasks").
		WithArgs(service.UsageCleanupStatusPending, service.UsageCleanupStatusRunning, int64(1800), service.UsageCleanupStatusRunning).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "status", "filters", "created_by", "deleted_rows", "error_message",
			"started_at", "finished_at", "created_at", "updated_at",
		}))

	task, err := repo.ClaimNextPendingTask(context.Background(), 1800)
	require.NoError(t, err)
	require.Nil(t, task)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryClaimNextPendingTask(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	filters := service.UsageCleanupFilters{StartTime: start, EndTime: end}
	filtersJSON, err := json.Marshal(filters)
	require.NoError(t, err)

	rows := sqlmock.NewRows([]string{
		"id", "status", "filters", "created_by", "deleted_rows", "error_message",
		"started_at", "finished_at", "created_at", "updated_at",
	}).AddRow(
		int64(4),
		service.UsageCleanupStatusRunning,
		filtersJSON,
		int64(7),
		int64(0),
		nil,
		start,
		nil,
		start,
		start,
	)

	mock.ExpectQuery("UPDATE usage_cleanup_tasks").
		WithArgs(service.UsageCleanupStatusPending, service.UsageCleanupStatusRunning, int64(1800), service.UsageCleanupStatusRunning).
		WillReturnRows(rows)

	task, err := repo.ClaimNextPendingTask(context.Background(), 1800)
	require.NoError(t, err)
	require.NotNil(t, task)
	require.Equal(t, int64(4), task.ID)
	require.Equal(t, service.UsageCleanupStatusRunning, task.Status)
	require.Equal(t, int64(7), task.CreatedBy)
	require.NotNil(t, task.StartedAt)
	require.Nil(t, task.ErrorMsg)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryClaimNextPendingTaskError(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectQuery("UPDATE usage_cleanup_tasks").
		WithArgs(service.UsageCleanupStatusPending, service.UsageCleanupStatusRunning, int64(1800), service.UsageCleanupStatusRunning).
		WillReturnError(sql.ErrConnDone)

	_, err := repo.ClaimNextPendingTask(context.Background(), 1800)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryClaimNextPendingTaskInvalidFilters(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	rows := sqlmock.NewRows([]string{
		"id", "status", "filters", "created_by", "deleted_rows", "error_message",
		"started_at", "finished_at", "created_at", "updated_at",
	}).AddRow(
		int64(4),
		service.UsageCleanupStatusRunning,
		[]byte("invalid"),
		int64(7),
		int64(0),
		nil,
		nil,
		nil,
		time.Now().UTC(),
		time.Now().UTC(),
	)

	mock.ExpectQuery("UPDATE usage_cleanup_tasks").
		WithArgs(service.UsageCleanupStatusPending, service.UsageCleanupStatusRunning, int64(1800), service.UsageCleanupStatusRunning).
		WillReturnRows(rows)

	_, err := repo.ClaimNextPendingTask(context.Background(), 1800)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryMarkTaskSucceeded(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectExec("UPDATE usage_cleanup_tasks").
		WithArgs(service.UsageCleanupStatusSucceeded, int64(12), int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err := repo.MarkTaskSucceeded(context.Background(), 9, 12)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryMarkTaskFailed(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectExec("UPDATE usage_cleanup_tasks").
		WithArgs(service.UsageCleanupStatusFailed, int64(4), "boom", int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err := repo.MarkTaskFailed(context.Background(), 2, 4, "boom")
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryGetTaskStatus(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectQuery("SELECT status FROM usage_cleanup_tasks").
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"status"}).AddRow(service.UsageCleanupStatusPending))

	status, err := repo.GetTaskStatus(context.Background(), 9)
	require.NoError(t, err)
	require.Equal(t, service.UsageCleanupStatusPending, status)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryGetTaskStatusQueryError(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectQuery("SELECT status FROM usage_cleanup_tasks").
		WithArgs(int64(9)).
		WillReturnError(sql.ErrConnDone)

	_, err := repo.GetTaskStatus(context.Background(), 9)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryUpdateTaskProgress(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectExec("UPDATE usage_cleanup_tasks").
		WithArgs(int64(123), int64(8)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	err := repo.UpdateTaskProgress(context.Background(), 8, 123)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryCancelTask(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectQuery("UPDATE usage_cleanup_tasks").
		WithArgs(service.UsageCleanupStatusCanceled, int64(6), int64(9), service.UsageCleanupStatusPending, service.UsageCleanupStatusRunning).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(6)))

	ok, err := repo.CancelTask(context.Background(), 6, 9)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryCancelTaskNoRows(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	mock.ExpectQuery("UPDATE usage_cleanup_tasks").
		WithArgs(service.UsageCleanupStatusCanceled, int64(6), int64(9), service.UsageCleanupStatusPending, service.UsageCleanupStatusRunning).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	ok, err := repo.CancelTask(context.Background(), 6, 9)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatchMissingRange(t *testing.T) {
	db, _ := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	_, err := repo.DeleteUsageLogsBatch(context.Background(), service.UsageCleanupFilters{}, 10)
	require.Error(t, err)
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatch(t *testing.T) {
	setUsageCleanupRollupTestTimezone(t)
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	userID := int64(3)
	model := " gpt-4 "
	filters := service.UsageCleanupFilters{
		StartTime: start,
		EndTime:   end,
		UserID:    &userID,
		Model:     &model,
	}

	mock.ExpectBegin()
	mock.ExpectQuery("DELETE FROM usage_logs").
		WithArgs(start, end, userID, "gpt-4", 2).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(start.Add(time.Hour)).AddRow(start.Add(2 * time.Hour)))
	expectOpsTraffic1mBucketInvalidation(mock, []time.Time{start.Add(time.Hour), start.Add(2 * time.Hour)})
	expectDashboardHourlyCoverageInvalidation(mock, []time.Time{start.Add(time.Hour), start.Add(2 * time.Hour)})
	mock.ExpectCommit()

	deleted, err := repo.DeleteUsageLogsBatch(context.Background(), filters, 2)
	require.NoError(t, err)
	require.Equal(t, int64(2), deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}

// 分组日桶失效由 usage_logs 的 AFTER DELETE 触发器完成，删除批次不再显式锁定/更新
// usage_group_rollup_state，避免阻塞 usage_logs 写入。
func TestUsageCleanupRepositoryDeleteUsageLogsBatchDoesNotLockGroupRollupState(t *testing.T) {
	setUsageCleanupRollupTestTimezone(t)
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	firstDeletedAt := time.Date(2026, 8, 1, 3, 0, 0, 0, time.UTC)
	secondDeletedAt := firstDeletedAt.Add(time.Hour)
	filters := service.UsageCleanupFilters{StartTime: start, EndTime: end}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)WITH target AS.*DELETE FROM usage_logs.*RETURNING created_at`).
		WithArgs(start, end, 2).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).
			AddRow(firstDeletedAt).
			AddRow(secondDeletedAt))
	expectOpsTraffic1mBucketInvalidation(mock, []time.Time{firstDeletedAt, secondDeletedAt})
	expectDashboardHourlyCoverageInvalidation(mock, []time.Time{firstDeletedAt, secondDeletedAt})
	mock.ExpectCommit()

	deleted, err := repo.DeleteUsageLogsBatch(context.Background(), filters, 2)
	require.NoError(t, err)
	require.Equal(t, int64(2), deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatchInvalidatesDistinctSortedOps1mBuckets(t *testing.T) {
	setUsageCleanupRollupTestTimezone(t)
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	loc := time.FixedZone("UTC+8", 8*3600)
	start := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	// Includes exact minute boundary (10:05:00Z), duplicate minute (10:05:45Z),
	// non-UTC timezone, and out-of-order timestamps.
	tsLate := time.Date(2026, 8, 1, 10, 7, 12, 0, time.UTC)
	tsBoundary := time.Date(2026, 8, 1, 10, 5, 0, 0, time.UTC)
	tsSameMinNonUTC := time.Date(2026, 8, 1, 18, 5, 45, 0, loc) // == 10:05:45Z

	filters := service.UsageCleanupFilters{StartTime: start, EndTime: end}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)DELETE FROM usage_logs.*RETURNING created_at`).
		WithArgs(start, end, 10).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).
			AddRow(tsLate).
			AddRow(tsSameMinNonUTC).
			AddRow(tsBoundary))
	expectOpsTraffic1mBucketInvalidation(mock, []time.Time{
		time.Date(2026, 8, 1, 10, 5, 0, 0, time.UTC),
		time.Date(2026, 8, 1, 10, 7, 0, 0, time.UTC),
	})
	expectDashboardHourlyCoverageInvalidation(mock, []time.Time{
		time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC),
	})
	mock.ExpectCommit()

	deleted, err := repo.DeleteUsageLogsBatch(context.Background(), filters, 10)
	require.NoError(t, err)
	require.Equal(t, int64(3), deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatchIgnoresMissingOpsTraffic1mTable42P01(t *testing.T) {
	setUsageCleanupRollupTestTimezone(t)
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	deletedAt := time.Date(2026, 8, 1, 10, 5, 30, 0, time.UTC)
	wantBucket := time.Date(2026, 8, 1, 10, 5, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)DELETE FROM usage_logs.*RETURNING created_at`).
		WithArgs(start, end, 10).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(deletedAt))
	mock.ExpectExec(regexp.QuoteMeta(opsTraffic1mAdvisoryLockSQL)).
		WithArgs(opsTraffic1mAdvisoryLockKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SAVEPOINT ops_traffic_1m_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ops_traffic_metrics_1m\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
		WithArgs(pq.Array([]time.Time{wantBucket})).
		WillReturnError(&pq.Error{Code: "42P01", Message: `relation "ops_traffic_metrics_1m" does not exist`})
	mock.ExpectExec(`ROLLBACK TO SAVEPOINT ops_traffic_1m_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`RELEASE SAVEPOINT ops_traffic_1m_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	expectDashboardHourlyCoverageInvalidation(mock, []time.Time{
		time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC),
	})
	mock.ExpectCommit()

	deleted, err := repo.DeleteUsageLogsBatch(context.Background(), service.UsageCleanupFilters{
		StartTime: start,
		EndTime:   end,
	}, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatchRollsBackWhenOpsTraffic1mInvalidationFails(t *testing.T) {
	setUsageCleanupRollupTestTimezone(t)
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	deletedAt := time.Date(2026, 8, 1, 10, 5, 30, 0, time.UTC)
	wantBucket := time.Date(2026, 8, 1, 10, 5, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)DELETE FROM usage_logs.*RETURNING created_at`).
		WithArgs(start, end, 10).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(deletedAt))
	mock.ExpectExec(regexp.QuoteMeta(opsTraffic1mAdvisoryLockSQL)).
		WithArgs(opsTraffic1mAdvisoryLockKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SAVEPOINT ops_traffic_1m_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM ops_traffic_metrics_1m\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
		WithArgs(pq.Array([]time.Time{wantBucket})).
		WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()

	_, err := repo.DeleteUsageLogsBatch(context.Background(), service.UsageCleanupFilters{
		StartTime: start,
		EndTime:   end,
	}, 10)
	require.ErrorIs(t, err, sql.ErrConnDone)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatchZeroDeletedSkipsInvalidation(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)DELETE FROM usage_logs.*RETURNING created_at`).
		WithArgs(start, end, 10).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}))
	mock.ExpectCommit()

	deleted, err := repo.DeleteUsageLogsBatch(context.Background(), service.UsageCleanupFilters{
		StartTime: start,
		EndTime:   end,
	}, 10)
	require.NoError(t, err)
	require.Equal(t, int64(0), deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatchQueryError(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	filters := service.UsageCleanupFilters{StartTime: start, EndTime: end}

	mock.ExpectBegin()
	mock.ExpectQuery("DELETE FROM usage_logs").
		WithArgs(start, end, 5).
		WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()

	_, err := repo.DeleteUsageLogsBatch(context.Background(), filters, 5)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatchInCallerTxInvalidatesCoverage(t *testing.T) {
	setUsageCleanupRollupTestTimezone(t)
	db, mock := newSQLMock(t)

	start := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	ts1 := time.Date(2026, 8, 1, 10, 15, 0, 0, time.UTC)
	ts2 := time.Date(2026, 8, 1, 11, 45, 0, 0, time.UTC)

	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	repo := &usageCleanupRepository{sql: tx}

	mock.ExpectQuery(`(?s)DELETE FROM usage_logs.*RETURNING created_at`).
		WithArgs(start, end, 10).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(ts2).AddRow(ts1))
	expectOpsTraffic1mBucketInvalidation(mock, []time.Time{ts1, ts2})
	expectDashboardHourlyCoverageInvalidation(mock, []time.Time{
		time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC),
		time.Date(2026, 8, 1, 11, 0, 0, 0, time.UTC),
	})
	mock.ExpectCommit()

	deleted, err := repo.DeleteUsageLogsBatch(context.Background(), service.UsageCleanupFilters{
		StartTime: start,
		EndTime:   end,
	}, 10)
	require.NoError(t, err)
	require.Equal(t, int64(2), deleted)
	require.NoError(t, tx.Commit())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatchIgnoresMissingCoverageTable42P01(t *testing.T) {
	setUsageCleanupRollupTestTimezone(t)
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	deletedAt := time.Date(2026, 8, 1, 10, 5, 30, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)DELETE FROM usage_logs.*RETURNING created_at`).
		WithArgs(start, end, 10).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(deletedAt))
	expectOpsTraffic1mBucketInvalidation(mock, []time.Time{time.Date(2026, 8, 1, 10, 5, 0, 0, time.UTC)})
	mock.ExpectExec(`SAVEPOINT dashboard_hourly_coverage_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM usage_dashboard_hourly_dimension_coverage\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
		WithArgs(pq.Array([]time.Time{time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)})).
		WillReturnError(&pq.Error{Code: "42P01", Message: `relation "usage_dashboard_hourly_dimension_coverage" does not exist`})
	mock.ExpectExec(`ROLLBACK TO SAVEPOINT dashboard_hourly_coverage_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`RELEASE SAVEPOINT dashboard_hourly_coverage_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	deleted, err := repo.DeleteUsageLogsBatch(context.Background(), service.UsageCleanupFilters{
		StartTime: start,
		EndTime:   end,
	}, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), deleted)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageCleanupRepositoryDeleteUsageLogsBatchRollsBackWhenCoverageInvalidationFails(t *testing.T) {
	setUsageCleanupRollupTestTimezone(t)
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	deletedAt := time.Date(2026, 8, 1, 10, 5, 30, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)DELETE FROM usage_logs.*RETURNING created_at`).
		WithArgs(start, end, 10).
		WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(deletedAt))
	expectOpsTraffic1mBucketInvalidation(mock, []time.Time{time.Date(2026, 8, 1, 10, 5, 0, 0, time.UTC)})
	mock.ExpectExec(`SAVEPOINT dashboard_hourly_coverage_invalidate`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`DELETE FROM usage_dashboard_hourly_dimension_coverage\s+WHERE bucket_start = ANY\(\$1::timestamptz\[\]\)`).
		WithArgs(pq.Array([]time.Time{time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)})).
		WillReturnError(sql.ErrConnDone)
	mock.ExpectRollback()

	_, err := repo.DeleteUsageLogsBatch(context.Background(), service.UsageCleanupFilters{
		StartTime: start,
		EndTime:   end,
	}, 10)
	require.ErrorIs(t, err, sql.ErrConnDone)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBuildUsageCleanupWhere(t *testing.T) {
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	userID := int64(1)
	apiKeyID := int64(2)
	accountID := int64(3)
	groupID := int64(4)
	model := " gpt-4 "
	stream := true
	billingType := int8(2)

	where, args := buildUsageCleanupWhere(service.UsageCleanupFilters{
		StartTime:   start,
		EndTime:     end,
		UserID:      &userID,
		APIKeyID:    &apiKeyID,
		AccountID:   &accountID,
		GroupID:     &groupID,
		Model:       &model,
		Stream:      &stream,
		BillingType: &billingType,
	})

	require.Equal(t, "created_at >= $1 AND created_at <= $2 AND user_id = $3 AND api_key_id = $4 AND account_id = $5 AND group_id = $6 AND COALESCE(NULLIF(TRIM(requested_model), ''), model) = $7 AND stream = $8 AND billing_type = $9", where)
	require.Equal(t, []any{start, end, userID, apiKeyID, accountID, groupID, "gpt-4", stream, billingType}, args)
}

func TestBuildUsageCleanupWhereRequestTypePriority(t *testing.T) {
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	requestType := int16(service.RequestTypeWSV2)
	stream := false

	where, args := buildUsageCleanupWhere(service.UsageCleanupFilters{
		StartTime:   start,
		EndTime:     end,
		RequestType: &requestType,
		Stream:      &stream,
	})

	require.Equal(t, "created_at >= $1 AND created_at <= $2 AND (request_type = $3 OR (request_type = 0 AND openai_ws_mode = TRUE))", where)
	require.Equal(t, []any{start, end, requestType}, args)
}

func TestBuildUsageCleanupWhereRequestTypeLegacyFallback(t *testing.T) {
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	requestType := int16(service.RequestTypeStream)

	where, args := buildUsageCleanupWhere(service.UsageCleanupFilters{
		StartTime:   start,
		EndTime:     end,
		RequestType: &requestType,
	})

	require.Equal(t, "created_at >= $1 AND created_at <= $2 AND (request_type = $3 OR (request_type = 0 AND stream = TRUE AND openai_ws_mode = FALSE))", where)
	require.Equal(t, []any{start, end, requestType}, args)
}

func TestUsageCleanupRepository_RejectsUnrecognizedRequestTypeFailClosed(t *testing.T) {
	start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	unknownFutureType := int16(99)
	filters := service.UsageCleanupFilters{
		StartTime:   start,
		EndTime:     end,
		RequestType: &unknownFutureType,
	}

	repo := &usageCleanupRepository{}
	matched, truncated, err := repo.CountUsageLogs(context.Background(), filters, 100)
	require.ErrorContains(t, err, "unsupported cleanup filter request_type: 99")
	require.Zero(t, matched)
	require.False(t, truncated)

	deleted, err := repo.DeleteUsageLogsBatch(context.Background(), filters, 100)
	require.ErrorContains(t, err, "unsupported cleanup filter request_type: 99")
	require.Zero(t, deleted)
}

func TestBuildUsageCleanupWhereUpstreamZeroOutputExactMatch(t *testing.T) {
	start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	requestType := int16(service.RequestTypeUpstreamZeroOutput)

	where, args := buildUsageCleanupWhere(service.UsageCleanupFilters{
		StartTime:   start,
		EndTime:     end,
		RequestType: &requestType,
	})

	require.Equal(t, "created_at >= $1 AND created_at <= $2 AND request_type = $3", where)
	require.Equal(t, []any{start, end, requestType}, args)
}

func TestBuildUsageCleanupWhereModelEmpty(t *testing.T) {
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	model := "   "

	where, args := buildUsageCleanupWhere(service.UsageCleanupFilters{
		StartTime: start,
		EndTime:   end,
		Model:     &model,
	})

	require.Equal(t, "created_at >= $1 AND created_at <= $2", where)
	require.Equal(t, []any{start, end}, args)
}

func TestBuildUsageCleanupWhereExtendedFilters(t *testing.T) {
	start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	reqID := "=req_abc"
	compaction := true
	billingMode := "image"
	mismatch := true

	where, args := buildUsageCleanupWhere(service.UsageCleanupFilters{
		StartTime:             start,
		EndTime:               end,
		RequestID:             &reqID,
		NativeCompactionV2:    &compaction,
		BillingMode:           &billingMode,
		UpstreamModelMismatch: &mismatch,
	})

	require.Contains(t, where, "created_at >= $1 AND created_at <= $2")
	require.Contains(t, where, "(request_id IN ($3, $4, $5) OR response_request_id = $6 OR client_request_id = $3 OR response_msg_id = $6 OR upstream_request_id = $6)")
	require.Contains(t, where, "native_compaction_v2 = $7")
	require.Contains(t, where, "billing_mode = $8")
	require.Contains(t, where, "upstream_model_mismatch IS TRUE")
	require.Equal(t, []any{start, end, "req_abc", "client:req_abc", "local:req_abc", "req_abc", true, "image"}, args)
}

func TestUsageCleanupRepositoryCountUsageLogsExactAndTruncated(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageCleanupRepository{sql: db}

	start := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	filters := service.UsageCleanupFilters{StartTime: start, EndTime: end}

	// Exact count below limit
	mock.ExpectQuery(`SELECT COUNT\(\*\)\s+FROM \(\s+SELECT 1\s+FROM usage_logs\s+WHERE created_at >= \$1 AND created_at <= \$2\s+LIMIT \$3\s+\) AS matched_usage_logs`).
		WithArgs(start, end, 101).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(42)))

	count, truncated, err := repo.CountUsageLogs(context.Background(), filters, 100)
	require.NoError(t, err)
	require.Equal(t, int64(42), count)
	require.False(t, truncated)

	// Truncated when matched exceeds limit
	mock.ExpectQuery(`SELECT COUNT\(\*\)\s+FROM \(\s+SELECT 1\s+FROM usage_logs\s+WHERE created_at >= \$1 AND created_at <= \$2\s+LIMIT \$3\s+\) AS matched_usage_logs`).
		WithArgs(start, end, 101).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(101)))

	count, truncated, err = repo.CountUsageLogs(context.Background(), filters, 100)
	require.NoError(t, err)
	require.Equal(t, int64(100), count)
	require.True(t, truncated)

	// Missing time range error
	_, _, err = repo.CountUsageLogs(context.Background(), service.UsageCleanupFilters{}, 100)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
