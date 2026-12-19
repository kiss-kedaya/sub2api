package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type dashboardUsageRepoCacheProbe struct {
	service.UsageLogRepository
	statsCalls           atomic.Int32
	trendCalls           atomic.Int32
	modelCalls           atomic.Int32
	usersTrendCalls      atomic.Int32
	rankingCalls         atomic.Int32
	lastTrendBypass      atomic.Bool
	lastModelBypass      atomic.Bool
	lastUsersTrendBypass atomic.Bool
	lastRankingBypass    atomic.Bool
}

func (r *dashboardUsageRepoCacheProbe) GetDashboardStats(ctx context.Context) (*usagestats.DashboardStats, error) {
	n := r.statsCalls.Add(1)
	return &usagestats.DashboardStats{
		TotalUsers:    int64(n * 10),
		TodayRequests: int64(n * 5),
	}, nil
}

func (r *dashboardUsageRepoCacheProbe) GetModelStatsWithFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	userID, apiKeyID, accountID, groupID int64,
	requestType *int16,
	stream *bool,
	billingType *int8,
) ([]usagestats.ModelStat, error) {
	r.lastModelBypass.Store(usagestats.ShouldBypassUsageStatsCache(ctx))
	n := r.modelCalls.Add(1)
	return []usagestats.ModelStat{{
		Model:       "claude-sonnet-4-5",
		Requests:    int64(n),
		TotalTokens: int64(n * 100),
		Cost:        float64(n),
		ActualCost:  float64(n),
		AccountCost: float64(n),
	}}, nil
}

func (r *dashboardUsageRepoCacheProbe) GetUserSpendingRanking(
	ctx context.Context,
	startTime, endTime time.Time,
	limit int,
) (*usagestats.UserSpendingRankingResponse, error) {
	r.lastRankingBypass.Store(usagestats.ShouldBypassUsageStatsCache(ctx))
	n := r.rankingCalls.Add(1)
	return &usagestats.UserSpendingRankingResponse{
		Ranking: []usagestats.UserSpendingRankingItem{{
			UserID:     1,
			Email:      "rank@test.dev",
			Requests:   int64(n),
			Tokens:     int64(n * 50),
			ActualCost: float64(n),
		}},
		TotalRequests:   int64(n),
		TotalTokens:     int64(n * 50),
		TotalActualCost: float64(n),
	}, nil
}

func (r *dashboardUsageRepoCacheProbe) GetUsageTrendWithFilters(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	userID, apiKeyID, accountID, groupID int64,
	model string,
	requestType *int16,
	stream *bool,
	billingType *int8,
) ([]usagestats.TrendDataPoint, error) {
	r.lastTrendBypass.Store(usagestats.ShouldBypassUsageStatsCache(ctx))
	r.trendCalls.Add(1)
	return []usagestats.TrendDataPoint{{
		Date:        "2026-03-11",
		Requests:    1,
		TotalTokens: 2,
		Cost:        3,
		ActualCost:  4,
	}}, nil
}

func (r *dashboardUsageRepoCacheProbe) GetUserUsageTrend(
	ctx context.Context,
	startTime, endTime time.Time,
	granularity string,
	limit int,
) ([]usagestats.UserUsageTrendPoint, error) {
	r.lastUsersTrendBypass.Store(usagestats.ShouldBypassUsageStatsCache(ctx))
	r.usersTrendCalls.Add(1)
	return []usagestats.UserUsageTrendPoint{{
		Date:       "2026-03-11",
		UserID:     1,
		Email:      "cache@test.dev",
		Requests:   2,
		Tokens:     20,
		Cost:       2,
		ActualCost: 1,
	}}, nil
}

func resetDashboardReadCachesForTest() {
	dashboardTrendCache = newSnapshotCache(30 * time.Second)
	dashboardUsersTrendCache = newSnapshotCache(30 * time.Second)
	dashboardAPIKeysTrendCache = newSnapshotCache(30 * time.Second)
	dashboardModelStatsCache = newSnapshotCache(30 * time.Second)
	dashboardGroupStatsCache = newSnapshotCache(30 * time.Second)
	dashboardSnapshotV2Cache = newSnapshotCache(30 * time.Second)
	dashboardUsersRankingCache = newSnapshotCache(30 * time.Second)
}

func TestDashboardHandler_GetUsageTrend_UsesCache(t *testing.T) {
	t.Cleanup(resetDashboardReadCachesForTest)
	resetDashboardReadCachesForTest()

	gin.SetMode(gin.TestMode)
	repo := &dashboardUsageRepoCacheProbe{}
	dashboardSvc := service.NewDashboardService(repo, nil, nil, nil)
	handler := NewDashboardHandler(dashboardSvc, nil)
	router := gin.New()
	router.GET("/admin/dashboard/trend", handler.GetUsageTrend)

	req1 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day", nil)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Equal(t, "miss", rec1.Header().Get("X-Snapshot-Cache"))

	req2 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Equal(t, "hit", rec2.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(1), repo.trendCalls.Load())
}

func TestDashboardHandler_GetUserUsageTrend_UsesCache(t *testing.T) {
	t.Cleanup(resetDashboardReadCachesForTest)
	resetDashboardReadCachesForTest()

	gin.SetMode(gin.TestMode)
	repo := &dashboardUsageRepoCacheProbe{}
	dashboardSvc := service.NewDashboardService(repo, nil, nil, nil)
	handler := NewDashboardHandler(dashboardSvc, nil)
	router := gin.New()
	router.GET("/admin/dashboard/users-trend", handler.GetUserUsageTrend)

	req1 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day&limit=8", nil)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Equal(t, "miss", rec1.Header().Get("X-Snapshot-Cache"))

	req2 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day&limit=8", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Equal(t, "hit", rec2.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(1), repo.usersTrendCalls.Load())
}

func TestDashboardSnapshotBuildDoesNotAcquireNestedReportLoadSlot(t *testing.T) {
	// GetSnapshotV2 already owns one report-load slot while it builds the
	// response. Filling the shared budget reproduces the old nested-cache
	// deadlock without waiting for the production 180 second timeout.
	for i := 0; i < cap(reportCacheLoadSlots); i++ {
		reportCacheLoadSlots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(reportCacheLoadSlots); i++ {
			<-reportCacheLoadSlots
		}
	}()

	repo := &dashboardUsageRepoCacheProbe{}
	dashboardSvc := service.NewDashboardService(repo, nil, nil, nil)
	handler := NewDashboardHandler(dashboardSvc, nil)
	start := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)

	done := make(chan error, 1)
	go func() {
		_, err := handler.buildSnapshotV2Response(
			context.Background(), start, end, "day", &dashboardSnapshotV2Filters{},
			false, true, false, false, false, 12,
		)
		done <- err
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
		require.Equal(t, int32(1), repo.trendCalls.Load())
	case <-time.After(time.Second):
		t.Fatal("snapshot build blocked while report load slots were occupied")
	}
}

func TestDashboardHandler_RefreshBypassesSnapshotUsersTrendAndRankingCaches(t *testing.T) {
	t.Cleanup(resetDashboardReadCachesForTest)
	resetDashboardReadCachesForTest()

	gin.SetMode(gin.TestMode)
	repo := &dashboardUsageRepoCacheProbe{}
	dashboardSvc := service.NewDashboardService(repo, nil, nil, nil)
	handler := NewDashboardHandler(dashboardSvc, nil)
	router := gin.New()
	router.GET("/admin/dashboard/snapshot-v2", handler.GetSnapshotV2)
	router.GET("/admin/dashboard/users-trend", handler.GetUserUsageTrend)
	router.GET("/admin/dashboard/users-ranking", handler.GetUserSpendingRanking)

	// Snapshot v2: miss -> 304 ETag hit -> refresh=true bypasses both cache and 304.
	req1 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/snapshot-v2?start_date=2026-03-01&end_date=2026-03-07&granularity=day&include_stats=true&include_trend=true&include_model_stats=true", nil)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Equal(t, "miss", rec1.Header().Get("X-Snapshot-Cache"))
	etag1 := rec1.Header().Get("ETag")
	require.NotEmpty(t, etag1)
	require.Equal(t, int32(1), repo.statsCalls.Load())
	require.Equal(t, int32(1), repo.trendCalls.Load())
	require.Equal(t, int32(1), repo.modelCalls.Load())
	require.False(t, repo.lastTrendBypass.Load())
	require.False(t, repo.lastModelBypass.Load())

	req304 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/snapshot-v2?start_date=2026-03-01&end_date=2026-03-07&granularity=day&include_stats=true&include_trend=true&include_model_stats=true", nil)
	req304.Header.Set("If-None-Match", etag1)
	rec304 := httptest.NewRecorder()
	router.ServeHTTP(rec304, req304)
	require.Equal(t, http.StatusNotModified, rec304.Code)
	require.Equal(t, int32(1), repo.statsCalls.Load())

	reqRefresh := httptest.NewRequest(http.MethodGet, "/admin/dashboard/snapshot-v2?start_date=2026-03-01&end_date=2026-03-07&granularity=day&include_stats=true&include_trend=true&include_model_stats=true&refresh=true", nil)
	reqRefresh.Header.Set("If-None-Match", etag1)
	recRefresh := httptest.NewRecorder()
	router.ServeHTTP(recRefresh, reqRefresh)
	require.Equal(t, http.StatusOK, recRefresh.Code)
	require.Equal(t, "refresh", recRefresh.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, "no-store", recRefresh.Header().Get("Cache-Control"))
	require.Equal(t, int32(2), repo.statsCalls.Load())
	require.Equal(t, int32(2), repo.trendCalls.Load())
	require.Equal(t, int32(2), repo.modelCalls.Load())
	require.True(t, repo.lastTrendBypass.Load())
	require.True(t, repo.lastModelBypass.Load())

	var snapEnvelope struct {
		Data struct {
			Stats struct {
				TodayRequests int64 `json:"today_requests"`
			} `json:"stats"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recRefresh.Body.Bytes(), &snapEnvelope))
	require.Equal(t, int64(10), snapEnvelope.Data.Stats.TodayRequests)

	// Users trend: miss -> hit -> nocache=1 refreshes.
	ut1 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day&limit=8", nil)
	utRec1 := httptest.NewRecorder()
	router.ServeHTTP(utRec1, ut1)
	require.Equal(t, http.StatusOK, utRec1.Code)
	require.Equal(t, int32(1), repo.usersTrendCalls.Load())

	utRefresh := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-trend?start_date=2026-03-01&end_date=2026-03-07&granularity=day&limit=8&nocache=1", nil)
	utRecRefresh := httptest.NewRecorder()
	router.ServeHTTP(utRecRefresh, utRefresh)
	require.Equal(t, http.StatusOK, utRecRefresh.Code)
	require.Equal(t, "refresh", utRecRefresh.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(2), repo.usersTrendCalls.Load())
	require.True(t, repo.lastUsersTrendBypass.Load())

	// Users ranking: miss -> hit -> refresh=true refreshes.
	rk1 := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-ranking?start_date=2026-03-01&end_date=2026-03-07&limit=12", nil)
	rkRec1 := httptest.NewRecorder()
	router.ServeHTTP(rkRec1, rk1)
	require.Equal(t, http.StatusOK, rkRec1.Code)
	require.Equal(t, "miss", rkRec1.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(1), repo.rankingCalls.Load())

	rkHit := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-ranking?start_date=2026-03-01&end_date=2026-03-07&limit=12", nil)
	rkRecHit := httptest.NewRecorder()
	router.ServeHTTP(rkRecHit, rkHit)
	require.Equal(t, http.StatusOK, rkRecHit.Code)
	require.Equal(t, "hit", rkRecHit.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, int32(1), repo.rankingCalls.Load())

	rkRefresh := httptest.NewRequest(http.MethodGet, "/admin/dashboard/users-ranking?start_date=2026-03-01&end_date=2026-03-07&limit=12&refresh=true", nil)
	rkRecRefresh := httptest.NewRecorder()
	router.ServeHTTP(rkRecRefresh, rkRefresh)
	require.Equal(t, http.StatusOK, rkRecRefresh.Code)
	require.Equal(t, "refresh", rkRecRefresh.Header().Get("X-Snapshot-Cache"))
	require.Equal(t, "no-store", rkRecRefresh.Header().Get("Cache-Control"))
	require.Equal(t, int32(2), repo.rankingCalls.Load())
	require.True(t, repo.lastRankingBypass.Load())
}

type inMemoryDashboardStatsCache struct {
	mu   sync.Mutex
	data string
	dels atomic.Int32
}

func (c *inMemoryDashboardStatsCache) GetDashboardStats(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.data == "" {
		return "", service.ErrDashboardStatsCacheMiss
	}
	return c.data, nil
}

func (c *inMemoryDashboardStatsCache) SetDashboardStats(ctx context.Context, data string, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = data
	return nil
}

func (c *inMemoryDashboardStatsCache) DeleteDashboardStats(ctx context.Context) error {
	c.dels.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = ""
	return nil
}

type mutableAccountStatsRepoProbe struct {
	dashboardUsageRepoCacheProbe
	totalAccounts  atomic.Int64
	normalAccounts atomic.Int64
	errorAccounts  atomic.Int64
}

func (r *mutableAccountStatsRepoProbe) GetDashboardStats(ctx context.Context) (*usagestats.DashboardStats, error) {
	r.statsCalls.Add(1)
	return &usagestats.DashboardStats{
		TotalAccounts:  r.totalAccounts.Load(),
		NormalAccounts: r.normalAccounts.Load(),
		ErrorAccounts:  r.errorAccounts.Load(),
	}, nil
}

type dashboardDeleteAccountAdminStub struct {
	stubAdminService
	onDelete func(ctx context.Context, id int64) error
}

func (s *dashboardDeleteAccountAdminStub) DeleteAccount(ctx context.Context, id int64) error {
	if s.onDelete != nil {
		return s.onDelete(ctx, id)
	}
	return nil
}

func TestDashboardHandler_StatsOnlySnapshotV2BypassesReportCacheAndReflectsAccountDelete(t *testing.T) {
	t.Cleanup(func() {
		ConfigureDashboardStatsInvalidator(nil)
		resetDashboardReadCachesForTest()
	})
	resetDashboardReadCachesForTest()

	gin.SetMode(gin.TestMode)
	repo := &mutableAccountStatsRepoProbe{}
	repo.totalAccounts.Store(20)
	repo.normalAccounts.Store(12)
	repo.errorAccounts.Store(1)

	statsCache := &inMemoryDashboardStatsCache{}
	cfg := &config.Config{
		Dashboard: config.DashboardCacheConfig{
			Enabled:              true,
			StatsFreshTTLSeconds: 15,
			StatsTTLSeconds:      30,
		},
	}
	dashboardSvc := service.NewDashboardService(repo, nil, statsCache, cfg)
	dashboardHandler := NewDashboardHandler(dashboardSvc, nil)
	ConfigureDashboardStatsInvalidator(dashboardHandler.InvalidateStatsCache)

	adminSvc := &dashboardDeleteAccountAdminStub{
		onDelete: func(ctx context.Context, id int64) error {
			repo.totalAccounts.Add(-1)
			repo.errorAccounts.Add(-1)
			return nil
		},
	}
	accountHandler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	router := gin.New()
	router.GET("/admin/dashboard/snapshot-v2", dashboardHandler.GetSnapshotV2)
	router.DELETE("/admin/accounts/:id", accountHandler.Delete)

	readStats := func(query string) (int, string, int64, int64) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/admin/dashboard/snapshot-v2?"+query, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var env struct {
			Data struct {
				Stats struct {
					TotalAccounts int64 `json:"total_accounts"`
					ErrorAccounts int64 `json:"error_accounts"`
				} `json:"stats"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
		return rec.Code, rec.Header().Get("X-Snapshot-Cache"), env.Data.Stats.TotalAccounts, env.Data.Stats.ErrorAccounts
	}

	const statsOnlyQuery = "include_stats=true&include_trend=false&include_model_stats=false&include_group_stats=false&include_users_trend=false"
	const combinedQuery = "start_date=2026-03-01&end_date=2026-03-07&granularity=day&include_stats=true&include_trend=true&include_model_stats=false"

	// 1. Initial stats-only load populates DashboardService cache, not the 5m snapshot cache.
	code, cacheHdr, total, errCount := readStats(statsOnlyQuery)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "bypass", cacheHdr)
	require.Equal(t, int64(20), total)
	require.Equal(t, int64(1), errCount)
	require.Equal(t, int32(1), repo.statsCalls.Load())

	// 2. Repeated stats-only read reuses DashboardService's short cache (no extra DB query).
	code, _, total, _ = readStats(statsOnlyQuery)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, int64(20), total)
	require.Equal(t, int32(1), repo.statsCalls.Load())

	// 3. Prime a combined snapshot-v2 cache entry as well.
	code, cacheHdr, total, _ = readStats(combinedQuery)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "miss", cacheHdr)
	require.Equal(t, int64(20), total)

	// 4. Delete the error account via AccountHandler.Delete.
	delReq := httptest.NewRequest(http.MethodDelete, "/admin/accounts/42", nil)
	delRec := httptest.NewRecorder()
	router.ServeHTTP(delRec, delReq)
	require.Equal(t, http.StatusOK, delRec.Code)
	require.GreaterOrEqual(t, statsCache.dels.Load(), int32(1))

	// 5. Next stats-only dashboard read (without refresh=true) immediately sees 19 total / 0 error.
	code, cacheHdr, total, errCount = readStats(statsOnlyQuery)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "bypass", cacheHdr)
	require.Equal(t, int64(19), total)
	require.Equal(t, int64(0), errCount)
	require.Equal(t, int32(2), repo.statsCalls.Load())

	// 6. Combined snapshot-v2 also misses and returns the updated 19 total / 0 error.
	code, cacheHdr, total, errCount = readStats(combinedQuery)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "miss", cacheHdr)
	require.Equal(t, int64(19), total)
	require.Equal(t, int64(0), errCount)
}

func TestDashboardHandler_BatchUsagePOSTs_SkipAuditAndNeutralBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewDashboardHandler(nil, nil)

	for _, tc := range []struct {
		path string
		fn   gin.HandlerFunc
	}{
		{path: "/admin/dashboard/users-usage", fn: handler.GetBatchUsersUsage},
		{path: "/admin/dashboard/api-keys-usage", fn: handler.GetBatchAPIKeysUsage},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var auditSkipped bool
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Next()
				auditSkipped = middleware.IsAuditSkipped(c)
			})
			router.POST(tc.path, tc.fn)

			req := httptest.NewRequest(http.MethodPost, tc.path, http.NoBody)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			require.True(t, auditSkipped, "%s must call middleware.SkipAudit", tc.path)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			var body struct {
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, "Invalid request", body.Message)
		})
	}
}
