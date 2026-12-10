package repository

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newUsageStatsCacheRepo(t *testing.T, rdb *redis.Client, enabled bool) (*usageLogRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock := newSQLMock(t)
	cfg := &config.Config{UsageStatsCache: config.UsageStatsCacheConfig{Enabled: enabled, TTL: time.Minute}}
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.statsCache = newUsageStatsCache(rdb, cfg)
	return repo, mock
}

func usageStatsAggregateRow(mock sqlmock.Sqlmock, requests, inputTokens int64) {
	mock.ExpectQuery(`COUNT\(\*\) as total_requests`).WillReturnRows(
		sqlmock.NewRows([]string{
			"total_requests", "total_input_tokens", "total_output_tokens", "total_cache_tokens",
			"total_cache_creation_tokens", "total_cache_read_tokens", "total_cost",
			"total_actual_cost", "avg_duration_ms",
		}).AddRow(requests, inputTokens, 0, 0, 0, 0, 0.0, 0.0, 0.0))
}

func TestUsageStatsCacheServesRepeatedQueryFromRedis(t *testing.T) {
	ctx := context.Background()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	repo, mock := newUsageStatsCacheRepo(t, client, true)
	start := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	usageStatsAggregateRow(mock, 7, 70)
	first, err := repo.GetUserStatsAggregated(ctx, 42, start, end)
	require.NoError(t, err)
	require.EqualValues(t, 7, first.TotalRequests)

	// No second expectation: a database call here would fail the test.
	second, err := repo.GetUserStatsAggregated(ctx, 42, start, end)
	require.NoError(t, err)
	require.EqualValues(t, 7, second.TotalRequests)
	require.EqualValues(t, 70, second.TotalInputTokens)
	require.NoError(t, mock.ExpectationsWereMet())

	keys := server.Keys()
	require.Len(t, keys, 1)
	require.Contains(t, keys[0], usageStatsCachePrefix)
}

func TestUsageStatsCacheExpiresAfterTTL(t *testing.T) {
	ctx := context.Background()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	repo, mock := newUsageStatsCacheRepo(t, client, true)
	start := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	usageStatsAggregateRow(mock, 1, 10)
	_, err := repo.GetAPIKeyStatsAggregated(ctx, 9, start, end)
	require.NoError(t, err)

	server.FastForward(61 * time.Second)
	usageStatsAggregateRow(mock, 2, 20)
	stats, err := repo.GetAPIKeyStatsAggregated(ctx, 9, start, end)
	require.NoError(t, err)
	require.EqualValues(t, 2, stats.TotalRequests, "an expired entry must be recomputed")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageStatsCacheFallsBackWhenRedisIsUnavailable(t *testing.T) {
	ctx := context.Background()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	repo, mock := newUsageStatsCacheRepo(t, client, true)
	start := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	server.Close()

	usageStatsAggregateRow(mock, 3, 30)
	stats, err := repo.GetAccountStatsAggregated(ctx, 5, start, end)
	require.NoError(t, err, "a dead cache must never fail the request")
	require.EqualValues(t, 3, stats.TotalRequests)

	// The failure pauses cache IO, so the next request goes straight to the
	// database instead of retrying a dead connection.
	usageStatsAggregateRow(mock, 4, 40)
	stats, err = repo.GetAccountStatsAggregated(ctx, 5, start, end)
	require.NoError(t, err)
	require.EqualValues(t, 4, stats.TotalRequests)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageStatsCacheIsolatesDifferentQueries(t *testing.T) {
	ctx := context.Background()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	repo, mock := newUsageStatsCacheRepo(t, client, true)
	start := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	// Same query text, different user / range / time zone must not share a key.
	usageStatsAggregateRow(mock, 1, 10)
	_, err := repo.GetUserStatsAggregated(ctx, 1, start, end)
	require.NoError(t, err)
	usageStatsAggregateRow(mock, 2, 20)
	_, err = repo.GetUserStatsAggregated(ctx, 2, start, end)
	require.NoError(t, err)
	usageStatsAggregateRow(mock, 3, 30)
	_, err = repo.GetUserStatsAggregated(ctx, 1, start.Add(time.Hour), end)
	require.NoError(t, err)

	// The repeated (user, range) pair must be served from Redis: no fourth
	// expectation is registered, so a database call would fail this test.
	stats, err := repo.GetUserStatsAggregated(ctx, 1, start, end)
	require.NoError(t, err)
	require.EqualValues(t, 1, stats.TotalRequests, "the first user's original entry must still be intact")
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, server.Keys(), 3, "each distinct parameter set gets its own key")
}

func TestUsageStatsCacheDisabledQueriesDatabaseEveryTime(t *testing.T) {
	ctx := context.Background()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	repo, mock := newUsageStatsCacheRepo(t, client, false)
	start := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	usageStatsAggregateRow(mock, 1, 10)
	_, err := repo.GetModelStatsAggregated(ctx, "claude", start, end)
	require.NoError(t, err)
	usageStatsAggregateRow(mock, 2, 20)
	stats, err := repo.GetModelStatsAggregated(ctx, "claude", start, end)
	require.NoError(t, err)
	require.EqualValues(t, 2, stats.TotalRequests)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, server.Keys(), "a disabled cache must not write to Redis")
}

func TestUsageStatsCacheKeyIncludesTimezoneAndFilters(t *testing.T) {
	base := usageStatsCacheKey{Query: "daily_stats_aggregated", UserID: 1, Timezone: "UTC"}
	other := base
	other.Timezone = "Asia/Shanghai"
	require.NotEqual(t, usageStatsRedisKey(base), usageStatsRedisKey(other),
		"the grouping time zone changes the result, so it must change the key")

	trend := usageStatsCacheKey{Query: "usage_trend_with_filters", Start: "a"}
	stream := true
	withStream := trend
	withStream.Filters = &usageFiltersFingerprint{Stream: &stream}
	require.NotEqual(t, usageStatsRedisKey(trend), usageStatsRedisKey(withStream),
		"optional filters must be part of the key")
	require.Contains(t, usageStatsRedisKey(trend), usageStatsCachePrefix)
}

func TestUsageStatsCacheDashboardTrendCachesFullFilters(t *testing.T) {
	cache, _ := newUsageStatsTestCache(t)
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.statsCache = cache
	start := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	ctx := context.Background()
	for _, apiKeyID := range []int64{7, 9} {
		filters := UsageLogFilters{UserID: 42, APIKeyID: apiKeyID}
		mock.ExpectQuery(`(?s)FROM usage_logs.*AND user_id = \$3 AND api_key_id = \$4`).
			WithArgs(start, end, int64(42), apiKeyID).
			WillReturnRows(sqlmock.NewRows([]string{
				"date", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost",
			}).AddRow("2026-11-12", apiKeyID, 0, 0, 0, 0, 0, 0, 0))
		for range 2 {
			stats, err := repo.GetUsageTrendWithUsageFilters(ctx, start, end, "day", filters)
			require.NoError(t, err)
			require.Len(t, stats, 1)
			require.Equal(t, apiKeyID, stats[0].Requests)
		}
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageStatsCacheRateLimitModelTotalsStayLive(t *testing.T) {
	cache, _ := newUsageStatsTestCache(t)
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.statsCache = cache
	start := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	for _, requests := range []int64{1, 2} {
		mock.ExpectQuery(`(?s)FROM usage_logs.*AND account_id = \$3`).
			WithArgs(start, start.Add(time.Hour), int64(9)).
			WillReturnRows(sqlmock.NewRows([]string{
				"model", "requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "cost", "actual_cost", "account_cost",
			}).AddRow("model", requests, 0, 0, 0, 0, 0, 0, 0, 0))
		stats, err := repo.GetModelStatsWithFilters(context.Background(), start, start.Add(time.Hour), 0, 0, 9, 0, nil, nil, nil)
		require.NoError(t, err)
		require.Len(t, stats, 1)
		require.Equal(t, requests, stats[0].Requests)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageStatsCacheKeepsUserKeyStatusLive(t *testing.T) {
	useRollupTestTimezone(t, "Asia/Shanghai")
	cache, _ := newUsageStatsTestCache(t)
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.statsCache = cache
	// Past the first hour of the day the usage is cached as two parts (the days that are over, and today).
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, timezone.Location())
	repo.clock = func() time.Time { return now }
	cut := timezone.StartOfDay(now)
	ctx := context.Background()
	_, err := loadUsageStatsCached(cache, ctx, userDashboardClosedKey(42, dashboardSubjectWindowStart(cut, cut), cut),
		func(context.Context) (*userDashboardPart, error) { return &userDashboardPart{Requests: 100}, nil })
	require.NoError(t, err)
	_, err = loadUsageStatsCached(cache, ctx, userDashboardTodayKey(42, cut),
		func(context.Context) (*userDashboardPart, error) { return &userDashboardPart{Requests: 23}, nil })
	require.NoError(t, err)
	for _, active := range []int64{1, 0} {
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM api_keys WHERE user_id = \$1 AND deleted_at IS NULL`).
			WithArgs(int64(42)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM api_keys WHERE user_id = \$1 AND status = \$2 AND deleted_at IS NULL`).
			WithArgs(int64(42), service.StatusActive).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(active))
		stats, err := repo.GetUserDashboardStats(context.Background(), 42)
		require.NoError(t, err)
		require.EqualValues(t, 123, stats.TotalRequests)
		require.EqualValues(t, 23, stats.TodayRequests)
		require.Equal(t, active, stats.ActiveAPIKeys)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

type usageStatsWaitingContext struct {
	context.Context
	waiting chan<- struct{}
}

func (c usageStatsWaitingContext) Done() <-chan struct{} {
	c.waiting <- struct{}{}
	return c.Context.Done()
}

func TestUsageStatsCacheConcurrentResultsAreIndependent(t *testing.T) {
	cache, _ := newUsageStatsTestCache(t)
	cache.skipUntil.Store(time.Now().Add(time.Minute).UnixNano())
	waiting := make(chan struct{}, 2)
	ctx := usageStatsWaitingContext{Context: context.Background(), waiting: waiting}
	key := usageStatsCacheKey{Query: "independent"}
	started, release := make(chan struct{}), make(chan struct{})
	// Reuse a map-valued aggregate to exercise nested copies without a bespoke clone.
	load := func(ctx context.Context) (map[int64]*BatchAPIKeyUsageStats, error) {
		close(started)
		select {
		case <-release:
			return map[int64]*BatchAPIKeyUsageStats{7: {APIKeyID: 7, TotalActualCost: 3}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	results := make(chan map[int64]*BatchAPIKeyUsageStats, 2)
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			value, err := loadUsageStatsCached(cache, ctx, key, load)
			results <- value
			errs <- err
		}()
	}
	<-started
	<-waiting
	<-waiting
	close(release)
	first, second := <-results, <-results
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	first[7].TotalActualCost = 99
	require.Equal(t, 3.0, second[7].TotalActualCost)
}

func newUsageStatsTestCache(t *testing.T) (*usageStatsCache, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return newUsageStatsCache(client, &config.Config{
		UsageStatsCache: config.UsageStatsCacheConfig{Enabled: true, TTL: time.Minute},
	}), server
}

func TestUsageStatsCacheCollapsesConcurrentRequests(t *testing.T) {
	cache, _ := newUsageStatsTestCache(t)
	key := usageStatsCacheKey{Query: "concurrent", APIKeyID: 7}
	var calls atomic.Int64
	started, release := make(chan struct{}), make(chan struct{})
	load := func(ctx context.Context) (int64, error) {
		calls.Add(1)
		close(started)
		select {
		case <-release:
			return 42, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	const n = 32
	waiting := make(chan struct{}, n)
	ctx := usageStatsWaitingContext{Context: context.Background(), waiting: waiting}
	var wg sync.WaitGroup
	wg.Add(n)
	results := make(chan int64, n)
	errs := make(chan error, n)
	for range n {
		go func() {
			defer wg.Done()
			value, err := loadUsageStatsCached(cache, ctx, key, load)
			results <- value
			errs <- err
		}()
	}
	<-started
	for range n {
		<-waiting
	}
	close(release)
	wg.Wait()
	for range n {
		require.NoError(t, <-errs)
		require.EqualValues(t, 42, <-results)
	}
	require.EqualValues(t, 1, calls.Load())
}

func TestUsageStatsCacheCallerCancellationDoesNotCancelSharedLoad(t *testing.T) {
	cache, _ := newUsageStatsTestCache(t)
	key := usageStatsCacheKey{Query: "cancel", APIKeyID: 7}
	type contextKey struct{}
	caller, cancel := context.WithCancel(context.WithValue(context.Background(), contextKey{}, "trace"))
	defer cancel()
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	var calls atomic.Int64
	load := func(ctx context.Context) (int, error) {
		calls.Add(1)
		started <- ctx
		select {
		case <-release:
			return 42, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	first := make(chan error, 1)
	go func() {
		_, err := loadUsageStatsCached(cache, caller, key, load)
		first <- err
	}()
	loadCtx := <-started
	deadline, ok := loadCtx.Deadline()
	require.True(t, ok)
	require.WithinDuration(t, time.Now().Add(usageStatsCacheLoadTimeout), deadline, time.Second)
	require.Equal(t, "trace", loadCtx.Value(contextKey{}))
	cancel()
	select {
	case err := <-first:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("canceled caller did not return while the shared load was still running")
	}
	require.NoError(t, loadCtx.Err())
	close(release)
	second, err := loadUsageStatsCached(cache, context.Background(), key, load)
	require.NoError(t, err)
	require.Equal(t, 42, second)
	require.EqualValues(t, 1, calls.Load())
}

func TestUsageStatsCacheFailureBackoffExpires(t *testing.T) {
	cache, server := newUsageStatsTestCache(t)
	key := usageStatsCacheKey{Query: "failure", APIKeyID: 7}
	failure := errors.New("database timeout")
	calls := 0
	load := func(context.Context) (int, error) {
		calls++
		if calls == 1 {
			return 0, failure
		}
		return 42, nil
	}
	for range 2 {
		_, err := loadUsageStatsCached(cache, context.Background(), key, load)
		require.ErrorIs(t, err, failure)
	}
	require.Equal(t, 1, calls)
	require.Empty(t, server.Keys(), "errors must not masquerade as usage numbers")
	redisKey := usageStatsRedisKey(key)
	cache.failures.Set(redisKey, failure, time.Nanosecond)
	require.Eventually(t, func() bool {
		_, ok := cache.failures.Get(redisKey)
		return !ok
	}, time.Second, time.Millisecond)
	value, err := loadUsageStatsCached(cache, context.Background(), key, load)
	require.NoError(t, err)
	require.Equal(t, 42, value)
	require.Equal(t, 2, calls)
}

func TestUsageStatsCacheBatchAPIKeysCanonicalDefaultsAndRangeIsolation(t *testing.T) {
	cache, server := newUsageStatsTestCache(t)
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.statsCache = cache
	now := time.Date(2026, 11, 26, 12, 30, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }

	query := `SELECT\s+api_key_id,`
	expectSplit := func(id int64, closedCost, rangeCost, todayCost float64) {
		mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "cost"}).AddRow(id, closedCost))
		mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "range_cost", "today_cost"}).AddRow(id, rangeCost, todayCost))
	}
	expectWhole := func(id int64, cost float64) {
		mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "total_cost", "today_cost"}).AddRow(id, cost, cost))
	}
	ctx := context.Background()
	expectSplit(7, 0.7, 0.35, 0.3)
	ids := []int64{9, 7, 7, 0, -1}
	first, err := repo.GetBatchAPIKeyUsageStats(ctx, ids, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, []int64{9, 7, 7, 0, -1}, ids, "normalization must not mutate caller input")
	require.InDelta(t, 1.05, first[7].TotalActualCost, 1e-9)
	require.InDelta(t, 0.3, first[7].TodayActualCost, 1e-9)
	second, err := repo.GetBatchAPIKeyUsageStats(ctx, []int64{7, 9}, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, first, second, "rolling defaults and ID order must not defeat the cache")

	// After the short TTL expires, only the live boundary slice is re-read while the 26 h closed days stay cached.
	server.FastForward(61 * time.Second)
	now = now.Add(61 * time.Second)
	mock.ExpectQuery(query).WillReturnRows(sqlmock.NewRows([]string{"api_key_id", "range_cost", "today_cost"}).AddRow(int64(7), 0.55, 0.5))
	refreshed, err := repo.GetBatchAPIKeyUsageStats(ctx, []int64{7, 9}, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 1.25, refreshed[7].TotalActualCost, 1e-9)
	require.InDelta(t, 0.5, refreshed[7].TodayActualCost, 1e-9)

	// Per-ID MGET/MSET: querying subset [9] reuses key 9's cached closed+live entries with zero DB queries.
	other, err := repo.GetBatchAPIKeyUsageStats(ctx, []int64{9}, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 0.0, other[9].TotalActualCost, 1e-9)

	// Querying [9, 10] hits cache for 9 and queries DB ONLY for missed key 10.
	expectSplit(10, 1.5, 0.5, 0.5)
	mixed, err := repo.GetBatchAPIKeyUsageStats(ctx, []int64{9, 10}, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.InDelta(t, 0.0, mixed[9].TotalActualCost, 1e-9)
	require.InDelta(t, 2.0, mixed[10].TotalActualCost, 1e-9)

	// Explicit range ending mid-today keeps TodayActualCost independent of endTime.
	explicitStart := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	explicitEnd := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	expectSplit(7, 4.0, 1.0, 2.5)
	explicit, err := repo.GetBatchAPIKeyUsageStats(ctx, []int64{7}, explicitStart, explicitEnd)
	require.NoError(t, err)
	require.InDelta(t, 5.0, explicit[7].TotalActualCost, 1e-9)
	require.InDelta(t, 2.5, explicit[7].TodayActualCost, 1e-9)

	start := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	expectWhole(7, 3)
	ranged, err := repo.GetBatchAPIKeyUsageStats(ctx, []int64{7, 9}, start, start.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, 3.0, ranged[7].TotalActualCost)
	expectWhole(7, 4)
	_, err = repo.GetBatchAPIKeyUsageStats(ctx, []int64{7, 9}, start, start.Add(2*time.Hour))
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageStatsCacheAPIKeyDashboardSeparatesKeys(t *testing.T) {
	useRollupTestTimezone(t, "UTC")
	cache, _ := newUsageStatsTestCache(t)
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.statsCache = cache

	now := time.Date(2026, 12, 5, 10, 25, 0, 0, time.UTC)
	repo.clock = func() time.Time { return now }
	today := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	windowStart := dashboardSubjectWindowStart(now, today) // Nov 5 10:25 UTC
	firstFullDay := time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)

	partCols := []string{"r", "in", "out", "cc", "cr", "cost", "actual", "dur", "dur_n"}
	for _, id := range []int64{7, 9} {
		// Head [Nov 5 10:25, Nov 6 00:00)
		mock.ExpectQuery(`FROM usage_logs\s+WHERE api_key_id = \$1 AND created_at >= \$2 AND created_at < \$3`).
			WithArgs(id, instant(windowStart), instant(firstFullDay)).
			WillReturnRows(sqlmock.NewRows(partCols).AddRow(int64(1), 2, 3, 0, 0, 0.1, 0.08, int64(8), int64(1)))
		// Closed [Nov 6 00:00, Dec 5 00:00)
		mock.ExpectQuery(`FROM usage_logs\s+WHERE api_key_id = \$1 AND created_at >= \$2 AND created_at < \$3`).
			WithArgs(id, instant(firstFullDay), instant(today)).
			WillReturnRows(sqlmock.NewRows(partCols).AddRow(id-2, 4, 11, 0, 0, 0.2, 0.12, (id-2)*8, id-2))
		// Today [Dec 5 00:00, open)
		mock.ExpectQuery(`FROM usage_logs\s+WHERE api_key_id = \$1 AND created_at >= \$2$`).
			WithArgs(id, instant(today)).
			WillReturnRows(sqlmock.NewRows(partCols).AddRow(int64(1), 4, 6, 0, 0, 0.2, 0.2, int64(8), int64(1)))
		// 5m RPM/TPM
		mock.ExpectQuery(`FROM usage_logs\s+WHERE created_at >= \$1 AND api_key_id = \$2`).
			WithArgs(sqlmock.AnyArg(), id).
			WillReturnRows(sqlmock.NewRows([]string{"request_count", "token_count"}).AddRow(10, 100))

		stats, err := repo.GetAPIKeyDashboardStats(context.Background(), id)
		require.NoError(t, err)
		require.Equal(t, id, stats.TotalRequests)
		require.EqualValues(t, 1, stats.TodayRequests)
		require.InDelta(t, 0.4, stats.TotalActualCost, 1e-9)
		require.InDelta(t, 0.2, stats.TodayActualCost, 1e-9)
		require.InDelta(t, 8.0, stats.AverageDurationMs, 1e-9)
	}
	// Repeated read for key 7 hits Redis for all 3 split parts with zero DB queries.
	stats, err := repo.GetAPIKeyDashboardStats(context.Background(), 7)
	require.NoError(t, err)
	require.EqualValues(t, 7, stats.TotalRequests)
	require.EqualValues(t, 1, stats.TodayRequests)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageStatsCacheBypassReloadsUpdatesCacheAndCoalesces(t *testing.T) {
	cache, _ := newUsageStatsTestCache(t)
	key := usageStatsCacheKey{Query: "usage_trend_usage_filters", Start: "2026-12-06T00:00:00Z", End: "2026-12-07T00:00:00Z"}

	var calls atomic.Int32
	var version atomic.Int32
	version.Store(1)

	// 1. Cold load populates L2 Redis cache with version 1.
	first, err := loadUsageStatsCached(cache, context.Background(), key, func(context.Context) (int, error) {
		calls.Add(1)
		return int(version.Load()), nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, first)
	require.EqualValues(t, 1, calls.Load())

	// 2. Normal read hits L2 Redis cache even after underlying value changes.
	version.Store(2)
	cached, err := loadUsageStatsCached(cache, context.Background(), key, func(context.Context) (int, error) {
		calls.Add(1)
		return int(version.Load()), nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, cached)
	require.EqualValues(t, 1, calls.Load())

	// 3. Concurrent bypass calls skip Redis, coalesce via refresh singleflight, and write version 2 back to Redis.
	const callers = 6
	start := make(chan struct{})
	results := make(chan int, callers)
	errCh := make(chan error, callers)
	var wg sync.WaitGroup
	wg.Add(callers)
	for range callers {
		go func() {
			defer wg.Done()
			<-start
			v, loadErr := loadUsageStatsCached(cache, usagestats.WithUsageStatsCacheBypass(context.Background()), key, func(context.Context) (int, error) {
				calls.Add(1)
				time.Sleep(25 * time.Millisecond)
				return int(version.Load()), nil
			})
			results <- v
			errCh <- loadErr
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errCh)

	for loadErr := range errCh {
		require.NoError(t, loadErr)
	}
	for v := range results {
		require.Equal(t, 2, v)
	}
	require.EqualValues(t, 2, calls.Load(), "concurrent bypass refreshes must coalesce via singleflight")

	// 4. Subsequent normal read gets the freshly written version 2 from L2 Redis cache.
	after, err := loadUsageStatsCached(cache, context.Background(), key, func(context.Context) (int, error) {
		calls.Add(1)
		return 999, nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, after)
	require.EqualValues(t, 2, calls.Load())

	// 5. Bypass also skips remembered failure backoff and clears it on success.
	failKey := usageStatsCacheKey{Query: "usage_trend_usage_filters", Extra: "fail"}
	boom := errors.New("transient timeout")
	_, err = loadUsageStatsCached(cache, context.Background(), failKey, func(context.Context) (int, error) {
		return 0, boom
	})
	require.ErrorIs(t, err, boom)
	_, err = loadUsageStatsCached(cache, context.Background(), failKey, func(context.Context) (int, error) {
		return 77, nil
	})
	require.ErrorIs(t, err, boom, "normal call should still see remembered failure backoff")

	recovered, err := loadUsageStatsCached(cache, usagestats.WithUsageStatsCacheBypass(context.Background()), failKey, func(context.Context) (int, error) {
		return 77, nil
	})
	require.NoError(t, err)
	require.Equal(t, 77, recovered)
}

func TestUsageStatsCacheStaleNormalMissDoesNotOverwriteConcurrentBypassRefresh(t *testing.T) {
	cache, _ := newUsageStatsTestCache(t)
	key := usageStatsCacheKey{Query: "usage_trend_usage_filters", Extra: "race-gen"}

	normalStarted := make(chan struct{})
	releaseNormal := make(chan struct{})
	normalDone := make(chan error, 1)

	go func() {
		_, err := loadUsageStatsCached(cache, context.Background(), key, func(context.Context) (int, error) {
			close(normalStarted)
			<-releaseNormal
			return 1, nil
		})
		normalDone <- err
	}()

	<-normalStarted

	fresh, err := loadUsageStatsCached(cache, usagestats.WithUsageStatsCacheBypass(context.Background()), key, func(context.Context) (int, error) {
		return 2, nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, fresh)

	close(releaseNormal)
	require.NoError(t, <-normalDone)

	// Redis must keep version 2 rather than being overwritten by stale version 1.
	got, err := loadUsageStatsCached(cache, context.Background(), key, func(context.Context) (int, error) {
		return 999, nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, got)
}
