//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type tzCapturingOverviewRepo struct {
	*fakeConsoleSubsiteRepo
	lastTZ    string
	trendByTZ map[string][]service.SubsiteUsageDaily
}

func (r *tzCapturingOverviewRepo) GetDashboardSummaryByTimezone(
	_ context.Context,
	subsiteID int64,
	_ time.Time,
	tzName string,
	_ *time.Location,
) (*service.SubsiteDashboardSummary, error) {
	r.lastTZ = tzName
	return &service.SubsiteDashboardSummary{
		SubsiteID:     subsiteID,
		TodayRequests: 7,
		TodaySpread:   2.5,
	}, nil
}

func (r *tzCapturingOverviewRepo) QueryUsageDailyByTimezone(
	_ context.Context,
	_ int64,
	_, _ time.Time,
	tzName string,
	_ *time.Location,
) ([]service.SubsiteUsageDaily, error) {
	r.lastTZ = tzName
	return append([]service.SubsiteUsageDaily(nil), r.trendByTZ[tzName]...), nil
}

func TestSubsiteAdminHandler_GetOverview_TimezoneQueryParam(t *testing.T) {
	subsite := &service.Subsite{ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Demo"}
	base := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{1: subsite},
		wallets:  map[int64]*service.SubsiteWallet{1: {SubsiteID: 1}},
	}
	repo := &tzCapturingOverviewRepo{
		fakeConsoleSubsiteRepo: base,
		trendByTZ: map[string][]service.SubsiteUsageDaily{
			"Asia/Shanghai": {
				{SubsiteID: 1, BucketDate: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC), Requests: 5, SpreadAmount: 1.5},
			},
			"UTC": {
				{SubsiteID: 1, BucketDate: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), Requests: 5, SpreadAmount: 1.5},
			},
		},
	}
	subSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, subsite)

	// 1. Omitted timezone defaults to Asia/Shanghai -> 2026-12-23
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "Asia/Shanghai", repo.lastTZ)
	var env1 struct {
		Data struct {
			DailyTrend []struct {
				Date     string `json:"date"`
				Requests int64  `json:"requests"`
			} `json:"daily_trend"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env1))
	require.Len(t, env1.Data.DailyTrend, 1)
	require.Equal(t, "2026-12-23", env1.Data.DailyTrend[0].Date)

	// 2. Explicit timezone=UTC -> 2026-12-22
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview?timezone=UTC", nil))
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Equal(t, "UTC", repo.lastTZ)
	var env2 struct {
		Data struct {
			DailyTrend []struct {
				Date string `json:"date"`
			} `json:"daily_trend"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &env2))
	require.Len(t, env2.Data.DailyTrend, 1)
	require.Equal(t, "2026-12-22", env2.Data.DailyTrend[0].Date)

	// 3. Invalid timezone safely falls back to Asia/Shanghai
	rec3 := httptest.NewRecorder()
	r.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview?timezone=Local", nil))
	require.Equal(t, http.StatusOK, rec3.Code)
	require.Equal(t, "Asia/Shanghai", repo.lastTZ)
}

func TestSubsiteAdminHandler_UpdateGroup_CCSPreferredModel(t *testing.T) {
	subsite := &service.Subsite{ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Demo"}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{1: subsite},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 55, Name: "Claude Pool", Platform: service.PlatformAnthropic, RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64]service.SubsiteGroupConfig{},
	}
	subSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, subsite)

	// Full update sets ccs_preferred_model (trimmed)
	rec := httptest.NewRecorder()
	body := `{"enabled":true,"display_name":"Claude VIP","rate_multiplier":1.25,"ccs_preferred_model":"  claude-opus-5-5  "}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/55", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var env struct {
		Data struct {
			CCSPreferredModel string `json:"ccs_preferred_model"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
	require.Equal(t, "claude-opus-5-5", env.Data.CCSPreferredModel)

	// Control characters rejected with 400
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/55", bytes.NewBufferString(`{"ccs_preferred_model":"bad\nmodel"}`))
	reqBad.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(recBad, reqBad)
	require.Equal(t, http.StatusBadRequest, recBad.Code)

	// Display-only clear resets ccs_preferred_model to ""
	recClear := httptest.NewRecorder()
	reqClear := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/55", bytes.NewBufferString(`{"ccs_preferred_model":""}`))
	reqClear.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(recClear, reqClear)
	require.Equal(t, http.StatusOK, recClear.Code)
	var envClear struct {
		Data struct {
			CCSPreferredModel string `json:"ccs_preferred_model"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recClear.Body.Bytes(), &envClear))
	require.Equal(t, "", envClear.Data.CCSPreferredModel)
}

func TestGroupDTO_CCSPreferredModelSerialization(t *testing.T) {
	withPreset := dto.GroupFromServiceForUser(&service.Group{
		ID:                1,
		Name:              "Alpha",
		Platform:          service.PlatformAnthropic,
		CCSPreferredModel: "claude-sonnet-5-5",
	})
	raw, err := json.Marshal(withPreset)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"ccs_preferred_model":"claude-sonnet-5-5"`)

	withoutPreset := dto.GroupFromServiceForUser(&service.Group{
		ID:       2,
		Name:     "Beta",
		Platform: service.PlatformOpenAI,
	})
	rawEmpty, err := json.Marshal(withoutPreset)
	require.NoError(t, err)
	require.NotContains(t, string(rawEmpty), `"ccs_preferred_model"`)
}
