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

type stubRankingUsageRepo struct {
	service.UsageLogRepository
	lastDim   usagestats.UserBreakdownDimension
	lastLimit int
	calls     int
	items     []usagestats.UserBreakdownItem
}

func (r *stubRankingUsageRepo) GetUserBreakdownStats(
	_ context.Context,
	_, _ time.Time,
	dim usagestats.UserBreakdownDimension,
	limit int,
) ([]usagestats.UserBreakdownItem, error) {
	r.calls++
	r.lastDim = dim
	r.lastLimit = limit
	return append([]usagestats.UserBreakdownItem(nil), r.items...), nil
}

type stubRankingSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *stubRankingSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func TestMaskEmailForPublicRanking(t *testing.T) {
	require.Equal(t, "a***e@e***.com", maskEmailForPublicRanking("alice@example.com", 1))
	require.Equal(t, "a***@g***.com", maskEmailForPublicRanking("ab@gmail.com", 2))
	require.Equal(t, "k***@e***.ai", maskEmailForPublicRanking("k@example.ai", 3))
	require.Equal(t, "#4 ***", maskEmailForPublicRanking("", 4))
	require.Equal(t, "#5 ***", maskEmailForPublicRanking("not-an-email", 5))
}

func TestUsageHandler_DashboardRanking_FailClosedWhenDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &stubRankingUsageRepo{}
	settingSvc := service.NewSettingService(&stubRankingSettingRepo{
		values: map[string]string{service.SettingKeyUsageUserRankingEnabled: "false"},
	}, nil)
	h := NewUsageHandler(service.NewUsageService(repo, nil, nil, nil), nil, nil, settingSvc)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/usage/dashboard/ranking", nil)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})

	h.DashboardRanking(c)

	require.Equal(t, http.StatusForbidden, w.Code)
	require.Zero(t, repo.calls)
}

func TestUsageHandler_DashboardRanking_MasksPeersAndIsolatesTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &stubRankingUsageRepo{
		items: []usagestats.UserBreakdownItem{
			{
				UserID:       100,
				Email:        "whale@secret-corp.com",
				Requests:     250,
				InputTokens:  50000,
				OutputTokens: 20000,
				CacheTokens:  10000,
				TotalTokens:  80000,
				Cost:         5.0,
				ActualCost:   4.2,
				AccountCost:  1.1,
			},
			{
				UserID:       42,
				Email:        "viewer@kedaya.test",
				Requests:     50,
				InputTokens:  10000,
				OutputTokens: 5000,
				CacheTokens:  1000,
				TotalTokens:  16000,
				Cost:         1.0,
				ActualCost:   0.8,
				AccountCost:  0.2,
			},
		},
	}
	settingSvc := service.NewSettingService(&stubRankingSettingRepo{
		values: map[string]string{service.SettingKeyUsageUserRankingEnabled: "true"},
	}, nil)
	h := NewUsageHandler(service.NewUsageService(repo, nil, nil, nil), nil, nil, settingSvc)

	// Main-site viewer #42
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/usage/dashboard/ranking?start_date=2026-12-01&end_date=2026-12-06&sort_by=total_tokens&limit=20", nil)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})

	h.DashboardRanking(c)

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	require.True(t, repo.lastDim.MainSiteOnly)
	require.Nil(t, repo.lastDim.UserSubsiteID)
	require.Equal(t, usagestats.ModelSourceRequested, repo.lastDim.ModelType)

	body := w.Body.String()
	require.NotContains(t, body, "whale@secret-corp.com")
	require.NotContains(t, body, "viewer@kedaya.test")
	require.NotContains(t, body, "account_cost")
	require.NotContains(t, body, "\"user_id\"")

	var parsed struct {
		Data struct {
			SelfRank *int                      `json:"self_rank"`
			Users    []userUsageRankingItemDTO `json:"users"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
	require.NotNil(t, parsed.Data.SelfRank)
	require.Equal(t, 2, *parsed.Data.SelfRank)
	require.Len(t, parsed.Data.Users, 2)
	require.Equal(t, "w***e@s***.com", parsed.Data.Users[0].DisplayLabel)
	require.False(t, parsed.Data.Users[0].IsSelf)
	require.Equal(t, "v***r@k***.test", parsed.Data.Users[1].DisplayLabel)
	require.True(t, parsed.Data.Users[1].IsSelf)

	// Subsite tenant with usage_ranking_public_enabled=true scopes strictly to subsite_id=72.
	subEnabled := true
	sub72 := int64(72)
	wSub := httptest.NewRecorder()
	cSub, _ := gin.CreateTestContext(wSub)
	reqSub := httptest.NewRequest(http.MethodGet, "/api/v1/usage/dashboard/ranking?start_date=2026-12-01&end_date=2026-12-06", nil)
	reqSub = reqSub.WithContext(service.WithSubsiteTenant(reqSub.Context(), &service.SubsiteTenant{
		ID:                        sub72,
		Status:                    service.SubsiteStatusActive,
		Domain:                    "sub72.example.test",
		DomainStatus:              service.SubsiteDomainStatusActive,
		UsageRankingPublicEnabled: &subEnabled,
	}))
	cSub.Request = reqSub
	cSub.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 42})

	h.DashboardRanking(cSub)
	require.Equal(t, http.StatusOK, wSub.Code)
	require.False(t, repo.lastDim.MainSiteOnly)
	require.NotNil(t, repo.lastDim.UserSubsiteID)
	require.Equal(t, sub72, *repo.lastDim.UserSubsiteID)
}
