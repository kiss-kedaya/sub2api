//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type waveCUsageChartStubRepo struct {
	m1StubUsageRepo
	trendCalls       int
	modelCalls       int
	lastTrendFilters usagestats.UsageLogFilters
	lastGranularity  string
	lastModelFilters usagestats.UsageLogFilters
	lastModelSource  string
	trendResult      []usagestats.TrendDataPoint
	modelResult      []usagestats.ModelStat
}

func (r *waveCUsageChartStubRepo) GetUsageTrendWithUsageFilters(_ context.Context, _, _ time.Time, granularity string, filters usagestats.UsageLogFilters) ([]usagestats.TrendDataPoint, error) {
	r.trendCalls++
	r.lastTrendFilters = filters
	r.lastGranularity = granularity
	return r.trendResult, nil
}

func (r *waveCUsageChartStubRepo) GetModelStatsWithUsageFiltersBySource(_ context.Context, _, _ time.Time, filters usagestats.UsageLogFilters, source string) ([]usagestats.ModelStat, error) {
	r.modelCalls++
	r.lastModelFilters = filters
	r.lastModelSource = source
	return r.modelResult, nil
}

func TestSubsiteUsageCharts_TenantIsolationAndZeroCostLeakage(t *testing.T) {
	h, _, _, _, accRepo, _, sub := newM1TestHarness(t)
	accRepo.accounts[7001] = &service.Account{ID: 7001, Name: "Owned-SelfOp-Chart", SubsiteID: &sub.ID}
	chartRepo := &waveCUsageChartStubRepo{
		trendResult: []usagestats.TrendDataPoint{
			{
				Date:                "2026-11-20",
				Requests:            12,
				InputTokens:         1200,
				OutputTokens:        600,
				CacheCreationTokens: 100,
				CacheReadTokens:     50,
				TotalTokens:         1950,
				Cost:                0.45,
				ActualCost:          0.63,
			},
		},
		modelResult: []usagestats.ModelStat{
			{
				Model:               "claude-sonnet-4-6",
				Requests:            12,
				InputTokens:         1200,
				OutputTokens:        600,
				CacheCreationTokens: 100,
				CacheReadTokens:     50,
				TotalTokens:         1950,
				Cost:                0.45,
				ActualCost:          0.63,
				AccountCost:         0.19, // Must NEVER appear in subsite JSON output.
			},
		},
	}
	h.SetUsageService(service.NewUsageService(chartRepo, nil, nil, nil))

	t.Run("GET /usage/dashboard/trend enforces subsite scope, fail-closes unowned account_id, and validates granularity", func(t *testing.T) {
		// Invalid granularity -> 400
		wBad := runSubsiteHandlerReq(h.GetUsageTrend, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/trend?granularity=minute", nil)
		require.Equal(t, http.StatusBadRequest, wBad.Code)

		// Cross-tenant user_id (user 999 belongs to main site) -> 403/404 rejected before hitting usage repo
		wCross := runSubsiteHandlerReq(h.GetUsageTrend, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/trend?user_id=999&granularity=day", nil)
		require.NotEqual(t, http.StatusOK, wCross.Code)

		// Injected non-owned account_id=8888 must fail closed with 404 (anti-enumeration)
		wUnowned := runSubsiteHandlerReq(h.GetUsageTrend, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/trend?start_date=2026-11-18&end_date=2026-11-20&granularity=hour&account_id=8888", nil)
		require.Equal(t, http.StatusNotFound, wUnowned.Code, wUnowned.Body.String())
		require.Contains(t, wUnowned.Body.String(), "ACCOUNT_NOT_FOUND")

		// Valid request without account_id returns 200 with subsite scope
		w := runSubsiteHandlerReq(h.GetUsageTrend, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/trend?start_date=2026-11-18&end_date=2026-11-20&granularity=hour", nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, sub.ID, chartRepo.lastTrendFilters.UserSubsiteID)
		require.Zero(t, chartRepo.lastTrendFilters.AccountID)
		require.True(t, chartRepo.lastTrendFilters.OmitAccountCost)
		require.Equal(t, "hour", chartRepo.lastGranularity)
		require.NotContains(t, w.Body.String(), "account_cost")
		require.NotContains(t, w.Body.String(), "account_stats_cost")

		var resp struct {
			Code int `json:"code"`
			Data struct {
				Trend       []map[string]any `json:"trend"`
				Granularity string           `json:"granularity"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Equal(t, "hour", resp.Data.Granularity)
		require.Len(t, resp.Data.Trend, 1)
		require.Equal(t, "2026-11-20", resp.Data.Trend[0]["date"])
		require.Equal(t, float64(0.63), resp.Data.Trend[0]["actual_cost"])

		// Owned self-operated account_id=7001 passes and enforces SelfOperatedSubsiteID
		wOwned := runSubsiteHandlerReq(h.GetUsageTrend, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/trend?start_date=2026-11-18&end_date=2026-11-20&granularity=hour&account_id=7001", nil)
		require.Equal(t, http.StatusOK, wOwned.Code, wOwned.Body.String())
		require.Equal(t, int64(7001), chartRepo.lastTrendFilters.AccountID)
		require.Equal(t, sub.ID, chartRepo.lastTrendFilters.SelfOperatedSubsiteID)
	})

	t.Run("GET /usage/dashboard/models forces requested source, fail-closes unowned account_id, and strips AccountCost completely", func(t *testing.T) {
		// Injected non-owned account_id=777 must fail closed with 404 (anti-enumeration)
		wUnowned := runSubsiteHandlerReq(h.GetUsageModels, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/models?start_date=2026-11-18&end_date=2026-11-20&model_source=upstream&account_id=777", nil)
		require.Equal(t, http.StatusNotFound, wUnowned.Code, wUnowned.Body.String())

		// Even if caller passes model_source=upstream, handler forces requested and strips AccountCost.
		w := runSubsiteHandlerReq(h.GetUsageModels, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/models?start_date=2026-11-18&end_date=2026-11-20&model_source=upstream", nil)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, sub.ID, chartRepo.lastModelFilters.UserSubsiteID)
		require.Zero(t, chartRepo.lastModelFilters.AccountID)
		require.True(t, chartRepo.lastModelFilters.OmitAccountCost)
		require.Equal(t, usagestats.ModelSourceRequested, chartRepo.lastModelSource)

		rawBody := w.Body.String()
		require.NotContains(t, rawBody, "account_cost")
		require.NotContains(t, rawBody, "account_stats_cost")
		require.NotContains(t, rawBody, "0.19")

		var resp struct {
			Data struct {
				Models []map[string]any `json:"models"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Len(t, resp.Data.Models, 1)
		require.Equal(t, "claude-sonnet-4-6", resp.Data.Models[0]["model"])
		_, hasAccountCost := resp.Data.Models[0]["account_cost"]
		require.False(t, hasAccountCost)

		// Owned self-operated account_id=7001 passes and enforces SelfOperatedSubsiteID
		wOwned := runSubsiteHandlerReq(h.GetUsageModels, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/models?start_date=2026-11-18&end_date=2026-11-20&account_id=7001", nil)
		require.Equal(t, http.StatusOK, wOwned.Code, wOwned.Body.String())
		require.Equal(t, int64(7001), chartRepo.lastModelFilters.AccountID)
		require.Equal(t, sub.ID, chartRepo.lastModelFilters.SelfOperatedSubsiteID)
	})

	t.Run("chart endpoints enforce exact 90-day range limit without extra 24h allowance", func(t *testing.T) {
		// 90-day inclusive date range (2026-09-01..2026-11-29 => 30+31+29 = 90 days) passes.
		wTrendOk := runSubsiteHandlerReq(h.GetUsageTrend, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/trend?start_date=2026-09-01&end_date=2026-11-29&granularity=day", nil)
		require.Equal(t, http.StatusOK, wTrendOk.Code, wTrendOk.Body.String())

		wModelsOk := runSubsiteHandlerReq(h.GetUsageModels, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/models?start_date=2026-09-01&end_date=2026-11-29", nil)
		require.Equal(t, http.StatusOK, wModelsOk.Code, wModelsOk.Body.String())

		// 91-day inclusive date range (2026-09-01..2026-11-30 => 30+31+30 = 91 days) is rejected.
		prevTrendCalls := chartRepo.trendCalls
		prevModelCalls := chartRepo.modelCalls

		wTrendTooWide := runSubsiteHandlerReq(h.GetUsageTrend, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/trend?start_date=2026-09-01&end_date=2026-11-30&granularity=day", nil)
		require.Equal(t, http.StatusBadRequest, wTrendTooWide.Code, wTrendTooWide.Body.String())
		require.Contains(t, wTrendTooWide.Body.String(), "INVALID_DATE_RANGE")
		require.Equal(t, prevTrendCalls, chartRepo.trendCalls)

		wModelsTooWide := runSubsiteHandlerReq(h.GetUsageModels, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/models?start_date=2026-09-01&end_date=2026-11-30", nil)
		require.Equal(t, http.StatusBadRequest, wModelsTooWide.Code, wModelsTooWide.Body.String())
		require.Contains(t, wModelsTooWide.Body.String(), "INVALID_DATE_RANGE")
		require.Equal(t, prevModelCalls, chartRepo.modelCalls)
	})

	t.Run("chart endpoints reject non-empty request_id with 400 instead of returning unfiltered aggregates", func(t *testing.T) {
		prevTrendCalls := chartRepo.trendCalls
		prevModelCalls := chartRepo.modelCalls

		wTrend := runSubsiteHandlerReq(h.GetUsageTrend, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/trend?start_date=2026-11-18&end_date=2026-11-20&request_id=req-abc-123", nil)
		require.Equal(t, http.StatusBadRequest, wTrend.Code, wTrend.Body.String())
		require.Contains(t, wTrend.Body.String(), "INVALID_REQUEST")
		require.Contains(t, wTrend.Body.String(), "request_id")
		require.Equal(t, prevTrendCalls, chartRepo.trendCalls)

		wModels := runSubsiteHandlerReq(h.GetUsageModels, sub, http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/models?start_date=2026-11-18&end_date=2026-11-20&request_id=req-abc-123", nil)
		require.Equal(t, http.StatusBadRequest, wModels.Code, wModels.Body.String())
		require.Contains(t, wModels.Body.String(), "INVALID_REQUEST")
		require.Contains(t, wModels.Body.String(), "request_id")
		require.Equal(t, prevModelCalls, chartRepo.modelCalls)
	})

	t.Run("mismatched ActorScope in request context fails closed with 403", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/models", nil)
		req = req.WithContext(service.WithActorScope(req.Context(), service.SubsiteOwnerActorScope(sub.OwnerUserID, sub.ID+999)))
		c.Request = req
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
		h.GetUsageModels(c)
		require.Equal(t, http.StatusForbidden, w.Code)
	})
}
