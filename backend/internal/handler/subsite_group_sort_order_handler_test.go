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

type sortOrderHandlerRepoStub struct {
	service.SubsiteRepository
	subsite    *service.Subsite
	distGroups []service.SubsiteDistributableGroup
	configs    map[int64]service.SubsiteGroupConfig
	audits     []service.SubsiteAuditLog
}

func (r *sortOrderHandlerRepoStub) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if r.subsite == nil || r.subsite.ID != id {
		return nil, service.ErrSubsiteNotFound
	}
	cp := *r.subsite
	return &cp, nil
}

func (r *sortOrderHandlerRepoStub) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *sortOrderHandlerRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	out := make([]service.SubsiteGroupConfig, 0, len(r.configs))
	for _, cfg := range r.configs {
		out = append(out, cfg)
	}
	return out, nil
}

func (r *sortOrderHandlerRepoStub) BatchUpsertGroupSortOrders(_ context.Context, subsiteID int64, items []service.SubsiteGroupSortOrderUpsertItem) error {
	if r.configs == nil {
		r.configs = make(map[int64]service.SubsiteGroupConfig)
	}
	for _, item := range items {
		cfg, ok := r.configs[item.GroupID]
		if !ok {
			cfg = service.SubsiteGroupConfig{
				SubsiteID:      subsiteID,
				GroupID:        item.GroupID,
				Enabled:        false,
				RateMultiplier: item.DefaultRateMultiplier,
			}
		}
		cfg.SortOrder = item.SortOrder
		r.configs[item.GroupID] = cfg
	}
	return nil
}

func (r *sortOrderHandlerRepoStub) CreateAuditLog(_ context.Context, log *service.SubsiteAuditLog) error {
	if log != nil {
		r.audits = append(r.audits, *log)
	}
	return nil
}

func TestSubsiteAdminHandler_UpdateGroupSortOrders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	sub := &service.Subsite{
		ID:             55,
		OwnerUserID:    550,
		Status:         service.SubsiteStatusActive,
		MaxMarkupRatio: 3.0,
	}
	repo := &sortOrderHandlerRepoStub{
		subsite: sub,
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 11, Name: "OpenAI-1", Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 12, Name: "OpenAI-2", Platform: service.PlatformOpenAI, Status: service.StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		configs: map[int64]service.SubsiteGroupConfig{
			11: {SubsiteID: 55, GroupID: 11, Enabled: true, DisplayName: "1", RateMultiplier: 1.5, SortOrder: 20},
			12: {SubsiteID: 55, GroupID: 12, Enabled: true, DisplayName: "2", RateMultiplier: 1.5, SortOrder: 10},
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
	// Register sort-order before :group_id just like routes/subsite_admin.go.
	r.PUT("/api/v1/subsite-admin/groups/sort-order", h.UpdateGroupSortOrders)
	r.PUT("/api/v1/subsite-admin/groups/:group_id", h.UpdateGroup)
	r.GET("/api/v1/subsite-admin/groups", h.ListGroups)

	// 1. Valid sort-order update succeeds and writes audit log.
	body := `{"updates":[{"group_id":11,"sort_order":0},{"group_id":12,"sort_order":10}]}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/sort-order", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Code int `json:"code"`
		Data struct {
			UpdatedCount int `json:"updated_count"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, 2, resp.Data.UpdatedCount)
	require.Equal(t, 0, repo.configs[11].SortOrder)
	require.Equal(t, 10, repo.configs[12].SortOrder)
	require.Len(t, repo.audits, 1)
	require.Equal(t, "subsite.group.sort_order.update", repo.audits[0].Action)

	// 2. GET /groups returns items sorted by sort_order ASC.
	wList := httptest.NewRecorder()
	r.ServeHTTP(wList, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups", nil))
	require.Equal(t, http.StatusOK, wList.Code)
	var listResp struct {
		Data struct {
			Items []struct {
				GroupID   int64 `json:"group_id"`
				SortOrder int   `json:"sort_order"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wList.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data.Items, 2)
	require.Equal(t, int64(11), listResp.Data.Items[0].GroupID)
	require.Equal(t, int64(12), listResp.Data.Items[1].GroupID)

	// 3. Empty updates rejected with 400.
	wEmpty := httptest.NewRecorder()
	reqEmpty := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/sort-order", bytes.NewBufferString(`{"updates":[]}`))
	reqEmpty.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wEmpty, reqEmpty)
	require.Equal(t, http.StatusBadRequest, wEmpty.Code)

	// 4. Unauthorized group_id rejected fail-closed.
	wUnauth := httptest.NewRecorder()
	reqUnauth := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/sort-order", bytes.NewBufferString(`{"updates":[{"group_id":999,"sort_order":0}]}`))
	reqUnauth.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wUnauth, reqUnauth)
	require.NotEqual(t, http.StatusOK, wUnauth.Code)
}

func TestToModelPlazaGroupDTO_SortOrderOmittedOnMainAndNeutralOnSubsite(t *testing.T) {
	mainDTO := toModelPlazaGroupDTO(&service.PlazaGroup{
		ID:                 1,
		Name:               "Main",
		Platform:           service.PlatformOpenAI,
		RateMultiplier:     1.0,
		SortOrder:          10,
		HasCustomSortOrder: false,
	}, nil, nil)
	mainRaw, err := json.Marshal(mainDTO)
	require.NoError(t, err)
	require.NotContains(t, string(mainRaw), `"sort_order"`)

	customDTO := toModelPlazaGroupDTO(&service.PlazaGroup{
		ID:                 2,
		Name:               "Subsite-1",
		Platform:           service.PlatformOpenAI,
		RateMultiplier:     1.0,
		SortOrder:          0,
		HasCustomSortOrder: true,
	}, nil, nil)
	customRaw, err := json.Marshal(customDTO)
	require.NoError(t, err)
	require.Contains(t, string(customRaw), `"sort_order":0`)
}
