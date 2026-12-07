//go:build unit

package repository

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestWave8ParallelGuards(t *testing.T) {
	t.Parallel()

	db, _ := newSQLMock(t)
	require.False(t, canParallelizeWave8SQLDB(nil))
	require.False(t, canParallelizeWave8SQLDB(db))
	require.False(t, canParallelizeWave8SQLExecutor(nil))
	require.False(t, canParallelizeWave8SQLExecutor(db))
	require.True(t, canParallelizeWave8StatsGate(nil, 2))
	require.False(t, canParallelizeWave8StatsGate(&usageStatsCache{gate: newUsageStatsGate(1, time.Second)}, 2))
	require.False(t, canParallelizeWave8StatsGate(&usageStatsCache{gate: newUsageStatsGate(4, 0)}, 2))
	require.True(t, canParallelizeWave8StatsGate(&usageStatsCache{gate: newUsageStatsGate(8, time.Second)}, 4))
	require.False(t, canParallelizeWave8StatsGate(&usageStatsCache{gate: newUsageStatsGate(8, time.Second)}, 5))

	var ran int32
	barrier := make(chan struct{})
	err := runWave8Tasks(context.Background(), true,
		func(ctx context.Context) error {
			if atomic.AddInt32(&ran, 1) == 2 {
				close(barrier)
			}
			select {
			case <-barrier:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		func(ctx context.Context) error {
			if atomic.AddInt32(&ran, 1) == 2 {
				close(barrier)
			}
			select {
			case <-barrier:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	)
	require.NoError(t, err)
	require.Equal(t, int32(2), atomic.LoadInt32(&ran))

	wantErr := errors.New("boom")
	canceled := make(chan struct{})
	err = runWave8Tasks(context.Background(), true,
		func(ctx context.Context) error { return wantErr },
		func(ctx context.Context) error {
			<-ctx.Done()
			close(canceled)
			return ctx.Err()
		},
	)
	require.ErrorIs(t, err, wantErr)
	<-canceled
}

func TestWave8OpsGetWindowStats_ParallelUsageAndErrors(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &opsRepository{db: db}

	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`(?s)SELECT\s+COALESCE\(COUNT\(\*\), 0\) AS success_count`).
		WillReturnRows(sqlmock.NewRows([]string{"success_count", "token_consumed"}).AddRow(int64(42), int64(9900)))
	mock.ExpectQuery(`(?s)FROM ops_error_logs`).
		WillReturnRows(sqlmock.NewRows([]string{
			"error_count_total",
			"business_limited_count",
			"error_count_sla",
			"upstream_error_count_excl_429_529",
			"upstream_429_count",
			"upstream_529_count",
		}).AddRow(int64(5), int64(1), int64(4), int64(2), int64(1), int64(0)))

	got, err := repo.getWindowStatsWithMode(context.Background(), &service.OpsDashboardFilter{
		StartTime: start,
		EndTime:   end,
		QueryMode: service.OpsQueryModeRaw,
	}, true)
	require.NoError(t, err)
	require.Equal(t, int64(42), got.SuccessCount)
	require.Equal(t, int64(9900), got.TokenConsumed)
	require.Equal(t, int64(5), got.ErrorCountTotal)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave8ReadKeyWindow_ParallelPartsDeterministicMerge(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)
	repo := &usageLogRepository{
		statsCache: &usageStatsCache{},
		clock:      func() time.Time { return now },
	}
	// Head [Nov 25 12:00, Nov 26 00:00), closed [Nov 26 00:00, Nov 30 00:00), today [Nov 30 00:00, Nov 30 15:00) -> 3 parts.
	start := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	end := now

	parts := repo.keyWindowParts(99, start, end)
	require.Len(t, parts, 3)

	var entered int32
	barrier := make(chan struct{})
	got, err := readKeyWindowPartsWithMode(context.Background(), parts, true,
		func(ctx context.Context, p keyWindowPart) (string, error) {
			if atomic.AddInt32(&entered, 1) == 3 {
				close(barrier)
			}
			select {
			case <-barrier:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			return p.start.Format("2006-01-02T15"), nil
		},
		func(parts ...string) string {
			out := ""
			for i, p := range parts {
				if i > 0 {
					out += "|"
				}
				out += p
			}
			return out
		},
	)
	require.NoError(t, err)
	require.Equal(t, "2026-11-25T12|2026-11-26T00|2026-11-30T00", got)
}

func TestWave8GetBatchAPIKeyUsageStatsSplit_ParallelClosedAndLive(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := newUsageLogRepositoryWithSQL(nil, db)

	closedStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	today := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`(?s)SELECT\s+api_key_id,\s+COALESCE\(SUM\(actual_cost\), 0\) AS cost`).
		WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "cost"}).AddRow(int64(11), 12.5))
	mock.ExpectQuery(`(?s)SELECT\s+api_key_id,\s+COALESCE\(SUM\(actual_cost\), 0\) AS range_cost`).
		WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "range_cost", "today_cost"}).AddRow(int64(11), 2.25, 2.25))

	got, err := repo.getBatchAPIKeyUsageStatsSplitWithTTL(context.Background(), []int64{11, 12}, time.Time{}, closedStart, today, time.Time{}, usageStatsKeyClosedDaysTTL, true)
	require.NoError(t, err)
	require.InDelta(t, 14.75, got[11].TotalActualCost, 1e-9)
	require.InDelta(t, 2.25, got[11].TodayActualCost, 1e-9)
	require.Zero(t, got[12].TotalActualCost)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave8LoadAccountUsageStats_ParallelHistoryAndBreakdown(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 30)

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)SELECT.*duration_sum.*duration_count.*FROM usage_logs.*GROUP BY created_at::date`).
		WithArgs(int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count",
		}).AddRow("2026-11-01", int64(3), int64(450), 0.75, 0.6, 0.45, int64(3000), int64(3)))
	mock.ExpectRollback()

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)GROUP BY GROUPING SETS`).
		WithArgs(int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"dim", "dim_key", "requests", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
		}).
			AddRow(int64(1), "claude-sonnet", int64(3), int64(150), int64(300), int64(0), int64(0), int64(450), 0.75, 0.6, 0.55).
			AddRow(int64(2), "/v1/messages", int64(3), int64(150), int64(300), int64(0), int64(0), int64(450), 0.75, 0.6, 0.55))
	mock.ExpectRollback()

	resp, err := repo.loadAccountUsageStatsWithMode(context.Background(), 7, start, end, true)
	require.NoError(t, err)
	require.Len(t, resp.History, 1)
	require.Equal(t, int64(3), resp.Summary.TotalRequests)
	require.Equal(t, 1000.0, resp.Summary.AvgDurationMs)
	require.Len(t, resp.Models, 1)
	require.Equal(t, "/v1/messages", resp.Endpoints[0].Endpoint)
	require.NotNil(t, resp.UpstreamEndpoints)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave8LoadAccountUsageStats_ParallelNonTimeoutBreakdownErrorKeepsHistory(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 30)

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)SELECT.*duration_sum.*duration_count.*FROM usage_logs.*GROUP BY created_at::date`).
		WithArgs(int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{
			"date", "requests", "tokens", "cost", "actual_cost", "user_cost", "duration_sum", "duration_count",
		}).AddRow("2026-11-01", int64(2), int64(200), 0.5, 0.4, 0.3, int64(1000), int64(2)))
	mock.ExpectRollback()

	mock.ExpectBegin()
	mock.ExpectExec(`SET LOCAL statement_timeout = '4500ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`(?s)GROUP BY GROUPING SETS`).
		WithArgs(int64(7), start, end).
		WillReturnError(errors.New("temporary breakdown failure"))
	mock.ExpectRollback()

	resp, err := repo.loadAccountUsageStatsWithMode(context.Background(), 7, start, end, true)
	require.NoError(t, err)
	require.Len(t, resp.History, 1)
	require.Equal(t, int64(2), resp.Summary.TotalRequests)
	require.Empty(t, resp.Models)
	require.NotNil(t, resp.Models)
	require.NoError(t, mock.ExpectationsWereMet())
}
