//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type issue945HandlerAccountRepo struct {
	*r1r2HandlerAccountRepo
}

func (r *issue945HandlerAccountRepo) ListSchedulableByGroupID(_ context.Context, groupID int64) ([]service.Account, error) {
	out := make([]service.Account, 0)
	for _, acc := range r.accounts {
		for _, gid := range acc.GroupIDs {
			if gid == groupID {
				out = append(out, *acc)
				break
			}
		}
	}
	return out, nil
}

type issue945HandlerGroupRepo struct {
	*r1r2HandlerGroupRepo
}

func (r *issue945HandlerGroupRepo) GetByIDLite(_ context.Context, id int64) (*service.Group, error) {
	g, ok := r.groups[id]
	if !ok {
		return nil, service.ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

func TestIssue945_SubsiteAdminHandler_DisabledModelsAndAvailableModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(10)
	sub := &service.Subsite{
		ID:                   subID,
		OwnerUserID:          100,
		Status:               service.SubsiteStatusActive,
		SiteName:             "Demo Relay",
		RebateMode:           service.SubsiteRebateModeSpreadOnly,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
		DailyTransferLimit:   1000,
	}

	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		distGroups: []service.SubsiteDistributableGroup{
			{
				ID:                   10,
				Name:                 "OpenAI Main",
				Platform:             service.PlatformOpenAI,
				RateMultiplier:       1.0,
				SubsiteDistributable: true,
			},
			{
				ID:                   11,
				Name:                 "Exclusive Locked",
				Platform:             service.PlatformAnthropic,
				RateMultiplier:       1.0,
				SubsiteDistributable: true,
				IsExclusive:          true,
			},
		},
		groupConfigs: map[int64]service.SubsiteGroupConfig{},
		wallets:      map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}

	subSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	grpRepo := &issue945HandlerGroupRepo{r1r2HandlerGroupRepo: &r1r2HandlerGroupRepo{
		groups: map[int64]*service.Group{
			10: {
				ID:       10,
				Name:     "OpenAI Main",
				Platform: service.PlatformOpenAI,
				Status:   service.StatusActive,
				ModelAllowlist: service.GroupModelAllowlist{
					Enabled: true,
					Models:  []string{"gpt-4o", "gpt-5.4"},
				},
			},
			11: {
				ID:          11,
				Name:        "Exclusive Locked",
				Platform:    service.PlatformAnthropic,
				Status:      service.StatusActive,
				IsExclusive: true,
			},
		},
	}}
	accRepo := &issue945HandlerAccountRepo{r1r2HandlerAccountRepo: &r1r2HandlerAccountRepo{
		accounts: map[int64]*service.Account{
			1: {
				ID: 1, Platform: service.PlatformOpenAI, Status: service.StatusActive, Schedulable: true, GroupIDs: []int64{10},
				Credentials: map[string]any{"model_mapping": map[string]any{"gpt-4o": "gpt-4o", "gpt-5.4": "gpt-5.4", "hidden-by-allowlist": "gpt-4o"}},
			},
		},
	}}
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)
	h := NewSubsiteAdminHandler(consoleSvc)

	r := mountSubsiteAdminTestRouter(h, sub)
	r.GET("/api/v1/subsite-admin/groups/:group_id/models", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
		h.ListGroupModels(c)
	})

	// 1. GET /groups/10/models returns main-site allowed models only
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups/10/models", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var modelsEnv struct {
		Data struct {
			Models []string `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &modelsEnv))
	require.Equal(t, []string{"gpt-4o", "gpt-5.4"}, modelsEnv.Data.Models)

	// 2. Unauthorized exclusive group returns 403 SUBSITE_GROUP_NOT_DISTRIBUTABLE (zero oracle)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups/11/models", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_GROUP_NOT_DISTRIBUTABLE")

	// 3. PUT /groups/10 sets normalized disabled_models
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{
		"enabled": true,
		"display_name": "OpenAI Sub",
		"rate_multiplier": 1.3,
		"disabled_models": [" gpt-4o ", "GPT-4O", "o3-pro"]
	}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var dtoEnv struct {
		Data subsiteGroupConfigDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dtoEnv))
	require.Equal(t, []string{"gpt-4o", "o3-pro"}, dtoEnv.Data.DisabledModels)

	// 4. Display-only inline rename preserves disabled_models
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"display_name":"OpenAI Sub Renamed"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dtoEnv))
	require.Equal(t, []string{"gpt-4o", "o3-pro"}, dtoEnv.Data.DisabledModels)

	// 5. Rate update omitting disabled_models preserves disabled_models
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{
		"enabled": true,
		"display_name": "OpenAI Sub Renamed",
		"rate_multiplier": 1.5
	}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dtoEnv))
	require.Equal(t, []string{"gpt-4o", "o3-pro"}, dtoEnv.Data.DisabledModels)

	// 6. Control characters in disabled_models rejected with 400
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{
		"enabled": true,
		"display_name": "OpenAI Sub Renamed",
		"rate_multiplier": 1.5,
		"disabled_models": ["gpt-4o\n"]
	}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 7. Explicit empty array clears disabled_models
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{
		"enabled": true,
		"display_name": "OpenAI Sub Renamed",
		"rate_multiplier": 1.5,
		"disabled_models": []
	}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &dtoEnv))
	require.Empty(t, dtoEnv.Data.DisabledModels)
}

func TestIssue945_GatewayModelListingsAndBatchImageAndWSAndClassification(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. /v1/models hides blacklisted models and never falls back to defaults when all disabled
	groupID := int64(31)
	h := newGatewayModelsHandlerForTest(
		&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {
					{
						ID:       1,
						Platform: service.PlatformOpenAI,
						Credentials: map[string]any{
							"model_mapping": map[string]any{
								"gpt-4o":  "gpt-4o",
								"gpt-5.4": "gpt-5.4",
							},
						},
					},
				},
			},
		},
	)

	// Partial blacklist: only gpt-5.4 visible
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		GroupID: &groupID,
		Group: &service.Group{
			ID:                    groupID,
			Platform:              service.PlatformOpenAI,
			SubsiteDisabledModels: []string{"gpt-4o"},
		},
		SubsiteHasAnyModelRestrictions: true,
	})
	h.Models(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, []string{"gpt-5.4"}, modelIDsForTest(got.Data))

	// All models blacklisted: returns empty list, NEVER falls back to openai.DefaultModels
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		GroupID: &groupID,
		Group: &service.Group{
			ID:                    groupID,
			Platform:              service.PlatformOpenAI,
			SubsiteDisabledModels: []string{"gpt-4o", "gpt-5.4"},
		},
		SubsiteHasAnyModelRestrictions: true,
	})
	h.Models(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Empty(t, modelIDsForTest(got.Data))

	// 2. /v1beta/models upstream body filtering drops blacklisted Gemini models with models/ prefix
	geminiGroup := &service.Group{
		ID:                    41,
		Platform:              service.PlatformGemini,
		SubsiteDisabledModels: []string{"gemini-2.5-pro"},
	}
	rawGemini := []byte(`{"models":[{"name":"models/gemini-2.5-pro"},{"name":"models/gemini-2.5-flash"}],"nextPageToken":"tok"}`)
	filteredGemini, dropped, ok := filterUpstreamGeminiModelsBodyWithPredicate(rawGemini, geminiGroup.AllowsModel)
	require.True(t, ok)
	require.True(t, dropped)
	require.NotContains(t, string(filteredGemini), "gemini-2.5-pro")
	require.Contains(t, string(filteredGemini), "models/gemini-2.5-flash")
	require.Contains(t, string(filteredGemini), `"nextPageToken":"tok"`)

	// 3. /antigravity/models hides subsite-disabled models
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/antigravity/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{
			ID:                    51,
			Platform:              service.PlatformAntigravity,
			SubsiteDisabledModels: []string{"gemini-2.5-flash"},
		},
	})
	(&GatewayHandler{}).AntigravityModels(c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), `"gemini-2.5-flash"`)

	// 4. Batch image models filter & Submit 404 gate
	batchModels := []service.BatchImagePublicModel{
		{ID: "gemini-2.5-flash-image", Object: "model", Provider: "gemini"},
		{ID: "gemini-3-pro-image-preview", Object: "model", Provider: "gemini"},
	}
	filteredBatch := filterBatchImageModelsByGroup(batchModels, &service.Group{
		SubsiteDisabledModels: []string{"gemini-2.5-flash-image"},
	})
	require.Len(t, filteredBatch, 1)
	require.Equal(t, "gemini-3-pro-image-preview", filteredBatch[0].ID)

	batchHandler := NewBatchImageHandler(nil, nil, nil)
	rec = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/batches", bytes.NewBufferString(`{"model":"gemini-2.5-flash-image","items":[{"custom_id":"1","prompt":"cat"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID: 1, UserID: 2, GroupID: &groupID,
		Group: &service.Group{ID: groupID, Platform: service.PlatformGemini, SubsiteDisabledModels: []string{"gemini-2.5-flash-image"}},
	})
	batchHandler.Submit(c)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Contains(t, rec.Body.String(), "MODEL_NOT_AVAILABLE")

	// 5. WS ingress & turn helpers block blacklisted models and handle smart routing
	g1, g2 := int64(10), int64(20)
	wsSingle := &service.APIKey{
		GroupID: &g1,
		Group:   &service.Group{ID: g1, SubsiteDisabledModels: []string{"gpt-4o"}},
	}
	require.Equal(t, "GPT-4O", blockedModelCandidateForIngress(wsSingle, []string{"GPT-4O"}))
	require.Empty(t, blockedModelCandidateForIngress(wsSingle, []string{"gpt-5.4"}))

	wsSmartPartial := &service.APIKey{
		GroupID:       &g1,
		RouteGroupIDs: []int64{g1, g2},
		Group:         &service.Group{ID: g1, SubsiteDisabledModels: []string{"gpt-4o"}},
	}
	require.Empty(t, blockedModelCandidateForIngress(wsSmartPartial, []string{"gpt-4o"}))

	wsSmartAll := &service.APIKey{
		GroupID:                        &g1,
		RouteGroupIDs:                  []int64{g1, g2},
		Group:                          &service.Group{ID: g1, SubsiteDisabledModels: []string{"gpt-4o"}},
		SubsiteAllGroupsDisabledModels: []string{"gpt-4o"},
	}
	require.Equal(t, "gpt-4o", blockedModelCandidateForIngress(wsSmartAll, []string{"gpt-4o"}))

	// 6. classifySelectionFailureError maps ErrGroupModelNotAllowed to 404 model_not_found
	wrapped := fmt.Errorf("%w: %w (routes_skipped=2 filtered: model_not_in_group_allowlist=2)", service.ErrNoAvailableAccounts, service.ErrGroupModelNotAllowed)
	cls := classifySelectionFailureError(wrapped, noAccountErrorClassification{Status: http.StatusServiceUnavailable, ErrType: "api_error"})
	require.Equal(t, http.StatusNotFound, cls.Status)
	require.Equal(t, "model_not_found", cls.ErrType)
	require.True(t, cls.ModelNotFound)
}
