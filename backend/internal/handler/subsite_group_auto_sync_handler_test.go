//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type autoSyncHandlerRepoStub struct {
	service.SubsiteRepository
	subsite    *service.Subsite
	distGroups []service.SubsiteDistributableGroup
	configs    map[int64]service.SubsiteGroupConfig
	audits     []service.SubsiteAuditLog
}

func (r *autoSyncHandlerRepoStub) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if r.subsite == nil || r.subsite.ID != id {
		return nil, service.ErrSubsiteNotFound
	}
	cp := *r.subsite
	return &cp, nil
}

func (r *autoSyncHandlerRepoStub) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *autoSyncHandlerRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	out := make([]service.SubsiteGroupConfig, 0, len(r.configs))
	for _, cfg := range r.configs {
		out = append(out, cfg)
	}
	return out, nil
}

func (r *autoSyncHandlerRepoStub) UpdateSubsiteGroupAutoSyncRule(_ context.Context, subsiteID int64, rule service.SubsiteGroupAutoSyncRule) (*service.Subsite, error) {
	if r.subsite == nil || r.subsite.ID != subsiteID {
		return nil, service.ErrSubsiteNotFound
	}
	r.subsite.GroupAutoSyncRule = service.NormalizeSubsiteGroupAutoSyncRule(rule)
	cp := *r.subsite
	return &cp, nil
}

func (r *autoSyncHandlerRepoStub) ListActiveAutoSyncSubsites(_ context.Context) ([]service.Subsite, error) {
	if r.subsite != nil && r.subsite.Status == service.SubsiteStatusActive && r.subsite.GroupAutoSyncRule.Enabled {
		return []service.Subsite{*r.subsite}, nil
	}
	return nil, nil
}

func (r *autoSyncHandlerRepoStub) InsertGroupConfigsIfAbsent(_ context.Context, cfgs []*service.SubsiteGroupConfig) (int, error) {
	if r.configs == nil {
		r.configs = make(map[int64]service.SubsiteGroupConfig)
	}
	inserted := 0
	for _, cfg := range cfgs {
		if _, exists := r.configs[cfg.GroupID]; exists {
			continue
		}
		r.configs[cfg.GroupID] = *cfg
		inserted++
	}
	return inserted, nil
}

func (r *autoSyncHandlerRepoStub) CreateAuditLog(_ context.Context, log *service.SubsiteAuditLog) error {
	if log != nil {
		r.audits = append(r.audits, *log)
	}
	return nil
}

func TestSubsiteAdminHandler_GroupAutoSyncRuleEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	sub := &service.Subsite{
		ID:             42,
		OwnerUserID:    420,
		Status:         service.SubsiteStatusActive,
		MaxMarkupRatio: 3.0,
	}
	repo := &autoSyncHandlerRepoStub{
		subsite: sub,
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 1, Name: "Already Configured", Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 2, Name: "Fresh Group", Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1.5, SubsiteDistributable: true},
		},
		configs: map[int64]service.SubsiteGroupConfig{
			1: {SubsiteID: 42, GroupID: 1, Enabled: false, RateMultiplier: 2.0},
		},
	}

	subSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: sub.OwnerUserID})
		c.Set(middleware.ContextKeySubsiteOwnerSubsite, sub)
		c.Next()
	})
	r.GET("/api/v1/subsite-admin/groups", h.ListGroups)
	r.GET("/api/v1/subsite-admin/groups/auto-sync-rule", h.GetGroupAutoSyncRule)
	r.PUT("/api/v1/subsite-admin/groups/auto-sync-rule", h.UpdateGroupAutoSyncRule)

	// 1. GET /groups returns items AND default auto_sync_rule.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var listResp struct {
		Data struct {
			Items        []subsiteGroupConfigDTO          `json:"items"`
			AutoSyncRule service.SubsiteGroupAutoSyncRule `json:"auto_sync_rule"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data.Items, 2)
	require.False(t, listResp.Data.AutoSyncRule.Enabled)
	require.Equal(t, service.SubsiteAutoSyncVisibilityShow, listResp.Data.AutoSyncRule.Visibility)

	// 2. PUT /groups/auto-sync-rule rejects invalid pricing_value (< 0).
	badBody, _ := json.Marshal(map[string]any{
		"enabled":       true,
		"visibility":    "show",
		"pricing_mode":  "percent",
		"pricing_value": -10,
	})
	wBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/auto-sync-rule", bytes.NewReader(badBody))
	reqBad.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)
	require.Contains(t, wBad.Body.String(), "SUBSITE_AUTO_SYNC_RULE_INVALID")

	// 3. PUT /groups/auto-sync-rule with apply_existing=true syncs only group 2 and writes audit log.
	goodBody, _ := json.Marshal(map[string]any{
		"enabled":        true,
		"visibility":     "show",
		"pricing_mode":   "percent",
		"pricing_value":  20,
		"apply_existing": true,
	})
	wOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/auto-sync-rule", bytes.NewReader(goodBody))
	reqOK.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wOK, reqOK)
	require.Equal(t, http.StatusOK, wOK.Code)

	var putResp struct {
		Data service.SubsiteGroupAutoSyncRuleUpdateResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wOK.Body.Bytes(), &putResp))
	require.True(t, putResp.Data.Rule.Enabled)
	require.InDelta(t, 20.0, putResp.Data.Rule.PricingValue, 1e-9)
	require.Equal(t, 1, putResp.Data.SyncedCount)
	require.InDelta(t, 1.8, repo.configs[2].RateMultiplier, 1e-9)
	require.True(t, repo.configs[2].Enabled)
	require.False(t, repo.configs[1].Enabled, "pre-existing manually hidden group must remain hidden")
	require.Len(t, repo.audits, 1)
	require.Equal(t, "group_auto_sync_rule.update", repo.audits[0].Action)

	// 4. GET /groups/auto-sync-rule returns persisted rule.
	wGet := httptest.NewRecorder()
	r.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups/auto-sync-rule", nil))
	require.Equal(t, http.StatusOK, wGet.Code)
	var getResp struct {
		Data service.SubsiteGroupAutoSyncRule `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wGet.Body.Bytes(), &getResp))
	require.True(t, getResp.Data.Enabled)
	require.Equal(t, service.SubsiteAutoSyncPricingModePercent, getResp.Data.PricingMode)
	require.InDelta(t, 20.0, getResp.Data.PricingValue, 1e-9)
}
