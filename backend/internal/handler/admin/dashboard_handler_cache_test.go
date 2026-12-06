package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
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
