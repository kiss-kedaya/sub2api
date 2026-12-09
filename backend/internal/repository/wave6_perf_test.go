package repository

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestWave6ParallelGuards(t *testing.T) {
	t.Parallel()

	require.False(t, canParallelizeWave6SQLDB(nil))
	require.False(t, canParallelizeWave6SQLExecutor(nil))
	require.False(t, canParallelizeWave6EntClient(context.Background(), nil))

	mockDB, _ := newSQLMock(t)
	require.False(t, canParallelizeWave6SQLDB(mockDB))
	require.False(t, canParallelizeWave6SQLExecutor(mockDB))

	mockEntClient := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, mockDB)))
	require.False(t, canParallelizeWave6EntClient(context.Background(), mockEntClient))

	pgDB, err := sql.Open("postgres", "postgres://127.0.0.1:1/sub2api?sslmode=disable")
	require.NoError(t, err)
	t.Cleanup(func() { _ = pgDB.Close() })

	require.True(t, canParallelizeWave6SQLDB(pgDB))
	require.True(t, canParallelizeWave6SQLExecutor(pgDB))

	pgEntClient := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, pgDB)))
	require.True(t, canParallelizeWave6EntClient(context.Background(), pgEntClient))

	debugEntClient := dbent.NewClient(dbent.Driver(dialect.Debug(entsql.OpenDB(dialect.Postgres, pgDB))))
	require.True(t, canParallelizeWave6EntClient(context.Background(), debugEntClient))
}

func TestRunWave6Tasks_ParallelConcurrencyAndCancellation(t *testing.T) {
	t.Parallel()

	// Prove tasks genuinely overlap when parallel=true.
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	err := runWave6Tasks(context.Background(), true,
		func(ctx context.Context) error {
			started <- struct{}{}
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		func(ctx context.Context) error {
			started <- struct{}{}
			// Wait until both goroutines entered before releasing.
			<-started
			<-started
			close(release)
			return nil
		},
	)
	require.NoError(t, err)

	// Prove fail-fast cancellation when one task errors.
	boom := errors.New("boom")
	var siblingCanceled atomic.Bool
	err = runWave6Tasks(context.Background(), true,
		func(ctx context.Context) error {
			return boom
		},
		func(ctx context.Context) error {
			<-ctx.Done()
			siblingCanceled.Store(true)
			return ctx.Err()
		},
	)
	require.ErrorIs(t, err, boom)
	require.True(t, siblingCanceled.Load())

	// Prove sequential order when parallel=false.
	var order []int
	err = runWave6Tasks(context.Background(), false,
		func(context.Context) error { order = append(order, 1); return nil },
		func(context.Context) error { order = append(order, 2); return nil },
		func(context.Context) error { order = append(order, 3); return nil },
	)
	require.NoError(t, err)
	require.Equal(t, []int{1, 2, 3}, order)
}

func TestWave6OpsRequestDetails_ParallelCountAndListAndInvalidSortShortCircuit(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &opsRepository{db: db}

	start := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)

	// Invalid sort must fail before hitting the database.
	_, _, err := repo.listRequestDetailsWithMode(context.Background(), &service.OpsRequestDetailFilter{
		StartTime: &start,
		EndTime:   &end,
		Sort:      "bad_sort",
	}, true)
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery(`SELECT COUNT\(1\) FROM \(SELECT 1 FROM combined LIMIT \$3\) _c`).
		WithArgs(start, end, 10001).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(`(?s)FROM combined.*ORDER BY created_at DESC, request_id DESC, error_id DESC NULLS LAST\s+LIMIT \$3 OFFSET \$4`).
		WithArgs(start, end, 10, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"kind", "created_at", "request_id", "platform", "model", "duration_ms", "first_token_ms",
			"status_code", "error_id", "phase", "severity", "message", "user_id", "api_key_id", "account_id", "group_id", "stream",
		}).AddRow("success", start, "req-1", "openai", "gpt-5", 1200, 300, nil, nil, nil, nil, nil, 1, 2, 3, 4, true))

	items, total, err := repo.listRequestDetailsWithMode(context.Background(), &service.OpsRequestDetailFilter{
		StartTime: &start,
		EndTime:   &end,
		Kind:      "success",
		Page:      1,
		PageSize:  10,
	}, true)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, items, 1)
	require.Equal(t, "req-1", items[0].RequestID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave6OpsDashboard_ParallelRawWithLatencyTimeoutDegrades(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &opsRepository{db: db}

	start := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	end := start.Add(10 * time.Minute)
	filter := &service.OpsDashboardFilter{StartTime: start, EndTime: end}

	// 1. queryUsageCounts [start, end)
	mock.ExpectQuery(`COALESCE\(COUNT\(\*\), 0\) AS success_count`).
		WithArgs(start, end).
		WillReturnRows(sqlmock.NewRows([]string{"count", "tokens"}).AddRow(int64(120), int64(60000)))
	// 2. queryUsageLatency [start, end) times out -> should degrade cleanly without failing overview
	mock.ExpectQuery(`percentile_cont`).
		WithArgs(start, end).
		WillReturnError(context.DeadlineExceeded)
	// 3. queryErrorCounts [start, end)
	mock.ExpectQuery(`FROM ops_error_logs`).
		WithArgs(start, end).
		WillReturnRows(sqlmock.NewRows([]string{"total", "biz", "sla", "up_excl", "up_429", "up_529"}).
			AddRow(int64(10), int64(2), int64(8), int64(3), int64(1), int64(0)))
	// 4. queryCurrentRates [end-1m, end) (1 usage + 1 error query)
	mock.ExpectQuery(`COALESCE\(COUNT\(\*\), 0\) AS success_count`).
		WithArgs(end.Add(-time.Minute), end).
		WillReturnRows(sqlmock.NewRows([]string{"cnt", "tokens"}).AddRow(int64(60), int64(30000)))
	mock.ExpectQuery(`FROM ops_error_logs`).
		WithArgs(end.Add(-time.Minute), end).
		WillReturnRows(sqlmock.NewRows([]string{"total", "biz", "sla", "up_excl", "up_429", "up_529"}).
			AddRow(int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)))
	// 5. queryPeakRates [start, end)
	mock.ExpectQuery(`WITH usage_buckets AS`).
		WithArgs(start, end, start, end).
		WillReturnRows(sqlmock.NewRows([]string{"max_req", "max_tok"}).AddRow(int64(180), int64(90000)))

	overview, err := repo.getDashboardOverviewRawWithMode(context.Background(), filter, true)
	require.NoError(t, err)
	require.EqualValues(t, 120, overview.SuccessCount)
	require.EqualValues(t, 10, overview.ErrorCountTotal)
	require.EqualValues(t, 60000, overview.TokenConsumed)
	require.Nil(t, overview.Duration.P50)
	require.Greater(t, overview.QPS.Peak, 0.0)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave6ChannelMonitorV2_ParallelSnapshotAndUsersSkipIgnoredOnZeroErrors(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &channelMonitorV2Repository{db: db}

	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute}
	cfg := service.ChannelMonitorV2Config{
		Enabled:                true,
		Platforms:              []service.ChannelMonitorV2PlatformConfig{{Platform: "anthropic", Enabled: true}},
		IgnoredErrorCategories: []string{"client_cancelled"},
	}

	// Parallel GetSnapshot: watermark -> (facts + histograms + ignored errors)
	mock.ExpectQuery(`SELECT usage_coverage_start, error_coverage_start, data_through`).
		WillReturnRows(sqlmock.NewRows([]string{"usage_coverage_start", "error_coverage_start", "data_through", "last_successful_at", "backfill_cursor"}).
			AddRow(start, start, end, end, start))
	mock.ExpectQuery(`FROM channel_monitor_v2_metrics_rollup m`).
		WillReturnRows(sqlmock.NewRows([]string{
			"bucket_start", "platform", "group_id", "group_name", "model",
			"success", "errors", "up_aff", "up_att", "in", "out", "cc", "cr", "cfr", "cft", "ts", "tc", "ds", "dc",
		}).AddRow(start, "", int64(0), "", "", int64(90), int64(10), int64(0), int64(0), int64(100), int64(50), int64(0), int64(20), int64(20), int64(100), int64(9000), int64(90), int64(18000), int64(90)))
	mock.ExpectQuery(`FROM channel_monitor_v2_latency_histograms_rollup h`).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start", "metric", "upper_bound_ms", "sample_count"}).
			AddRow(start, "ttft", int64(250), int64(90)))
	mock.ExpectQuery(`FROM channel_monitor_v2_error_metrics_rollup e`).
		WillReturnRows(sqlmock.NewRows([]string{"bucket_start", "platform", "model", "count"}).
			AddRow(start, "anthropic", "claude-sonnet-5", int64(5)))

	snap, err := repo.getSnapshotWithMode(context.Background(), filter, cfg, true, true)
	require.NoError(t, err)
	require.EqualValues(t, 100, snap.Metrics.RequestCount)
	require.InDelta(t, 0.05, snap.Metrics.ErrorRate, 1e-6)
	require.NotNil(t, snap.Metrics.TTFT.P50Ms)
	require.EqualValues(t, 250, *snap.Metrics.TTFT.P50Ms)
	require.Len(t, snap.Trend, 1)
	require.InDelta(t, 0.05, snap.Trend[0].Metrics.ErrorRate, 1e-6)
	require.NoError(t, mock.ExpectationsWereMet())

	// Parallel GetUsers with 0 errors must skip ignored-error query completely.
	mock.ExpectQuery(`SELECT usage_coverage_start, error_coverage_start, data_through`).
		WillReturnRows(sqlmock.NewRows([]string{"usage_coverage_start", "error_coverage_start", "data_through", "last_successful_at", "backfill_cursor"}).
			AddRow(start, start, end, end, start))
	mock.ExpectQuery(`FROM channel_monitor_v2_user_metrics_rollup m LEFT JOIN users u`).
		WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "email", "username", "platform", "model",
			"success", "errors", "in", "out", "cc", "cr", "ts", "tc", "ds", "dc",
		}).AddRow(int64(7), "u7@example.com", "u7", "anthropic", "claude-sonnet-5",
			int64(50), int64(0), int64(100), int64(50), int64(0), int64(0), int64(5000), int64(50), int64(10000), int64(50)))
	mock.ExpectQuery(`FROM channel_monitor_v2_latency_histograms_rollup h`).
		WithArgs(start, end, pq.Array([]string{"anthropic"}), 300, pq.Array([]int64{7})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "metric", "upper_bound_ms", "sample_count"}).
			AddRow(int64(7), "ttft", int64(500), int64(50)))

	users, err := repo.getUsersWithMode(context.Background(), filter, cfg, 7, false, true)
	require.NoError(t, err)
	require.Len(t, users.Items, 1)
	require.NotNil(t, users.Items[0].Metrics.TTFT.P50Ms)
	require.EqualValues(t, 500, *users.Items[0].Metrics.TTFT.P50Ms)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave6ChannelRepo_ParallelGetByIDAndList(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &channelRepository{db: db}
	now := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)

	// Parallel List: COUNT + SELECT concurrently, then 3-way relation hydration concurrently.
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM channels c`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery(`SELECT c\.id, c\.subsite_id, c\.name, c\.description`).
		WithArgs(20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "subsite_id", "name", "description", "status", "model_mapping", "billing_model_source",
			"restrict_models", "features", "features_config", "apply_pricing_to_account_stats",
			"domestic_default_pricing_enabled", "domestic_cny_exchange_rate", "domestic_official_peak_enabled",
			"created_at", "updated_at",
		}).AddRow(int64(11), nil, "ch-1", "desc", "active", []byte("{}"), "requested", false, "", []byte("{}"), false, false, nil, false, now, now))
	mock.ExpectQuery(`(?s)SELECT cg\.channel_id, cg\.group_id\s+FROM channel_groups cg\s+JOIN channels c ON c\.id = cg\.channel_id\s+JOIN groups g ON g\.id = cg\.group_id\s+AND g\.deleted_at IS NULL\s+AND c\.subsite_id IS NOT DISTINCT FROM g\.subsite_id`).
		WithArgs(pq.Array([]int64{11})).
		WillReturnRows(sqlmock.NewRows([]string{"channel_id", "group_id"}).AddRow(int64(11), int64(99)))
	mock.ExpectQuery(`FROM channel_model_pricing`).
		WithArgs(pq.Array([]int64{11})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "channel_id", "platform", "models", "billing_mode", "input_price", "output_price", "cache_write_price", "cache_read_price", "image_output_price", "per_request_price", "time_pricing", "created_at", "updated_at"}))
	mock.ExpectQuery(`FROM channel_account_stats_pricing_rules`).
		WithArgs(pq.Array([]int64{11})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "channel_id", "name", "group_ids", "account_ids", "created_at", "updated_at"}))

	channels, page, err := repo.listWithScope(context.Background(), false, nil, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", true)
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Total)
	require.Len(t, channels, 1)
	require.Equal(t, []int64{99}, channels[0].GroupIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave6UsageLogPagination_ParallelCountAndList(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &usageLogRepository{sql: db}

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM \(SELECT 1 FROM usage_logs WHERE user_id = \$1 LIMIT \$2\) _c`).
		WithArgs(int64(42), 10001).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(3)))
	mock.ExpectQuery(`SELECT id, user_id, api_key_id, account_id, request_id`).
		WithArgs(int64(42), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	logs, page, err := repo.listUsageLogsWithPaginationCore(
		context.Background(),
		"WHERE user_id = $1",
		[]any{int64(42)},
		pagination.PaginationParams{Page: 1, PageSize: 20},
		0,
		true,
		false,
		true,
	)
	require.NoError(t, err)
	require.Empty(t, logs)
	require.EqualValues(t, 3, page.Total)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave6IsQueryTimeoutErrForCtx_SQLState57014(t *testing.T) {
	t.Parallel()

	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	canceledCtx, cancelManual := context.WithCancel(context.Background())
	cancelManual()

	pq57014 := &pq.Error{Code: "57014", Message: "canceling statement due to user request"}
	pqOther := &pq.Error{Code: "40001", Message: "serialization failure"}

	require.True(t, isQueryTimeoutErrForCtx(expiredCtx, pq57014))
	require.True(t, isQueryTimeoutErrForCtx(context.Background(), context.DeadlineExceeded))
	require.False(t, isQueryTimeoutErrForCtx(canceledCtx, pq57014))
	require.False(t, isQueryTimeoutErrForCtx(context.Background(), pq57014))
	require.False(t, isQueryTimeoutErrForCtx(expiredCtx, pqOther))
	require.False(t, isQueryTimeoutErrForCtx(canceledCtx, context.Canceled))
}

func TestWave6ChannelMonitorV2_RouteQualityEmptySkipsHistogram(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	repo := &channelMonitorV2Repository{db: db}

	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute}
	cfg := service.ChannelMonitorV2Config{
		Enabled:   true,
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "anthropic", Enabled: true}},
	}

	mock.ExpectQuery(`SELECT usage_coverage_start, error_coverage_start, data_through`).
		WillReturnRows(sqlmock.NewRows([]string{"usage_coverage_start", "error_coverage_start", "data_through", "last_successful_at", "backfill_cursor"}).
			AddRow(start, start, end, end, start))
	mock.ExpectQuery(`FROM channel_monitor_v2_metrics_rollup m`).
		WillReturnRows(sqlmock.NewRows([]string{
			"platform", "group_id", "model", "success", "errors", "in", "cc", "cr", "cfr", "cft", "ts", "tc",
		}))

	rows, err := repo.GetRouteQualityRows(context.Background(), filter, cfg)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.NoError(t, mock.ExpectationsWereMet())
}
