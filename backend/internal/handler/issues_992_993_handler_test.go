//go:build unit

package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIssues992And993_SubsiteGroupImageConfigAndChineseNameHandlers(t *testing.T) {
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
	price1K := 0.134
	price2K := 0.201
	price4K := 0.268

	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		distGroups: []service.SubsiteDistributableGroup{
			{
				ID:                        10,
				Name:                      "主站生图分组",
				Platform:                  service.PlatformGemini,
				RateMultiplier:            1.0,
				SubsiteDistributable:      true,
				AllowImageGeneration:      true,
				AllowBatchImageGeneration: true,
				ImageRateIndependent:      true,
				ImageRateMultiplier:       1.5,
				ImagePrice1K:              &price1K,
				ImagePrice2K:              &price2K,
				ImagePrice4K:              &price4K,
				ImageConfigKnown:          true,
			},
			{
				ID:                   11,
				Name:                 "主站纯文本分组",
				Platform:             service.PlatformOpenAI,
				RateMultiplier:       1.0,
				SubsiteDistributable: true,
				AllowImageGeneration: false,
				ImageConfigKnown:     true,
			},
		},
		groupConfigs: map[int64]service.SubsiteGroupConfig{},
		wallets:      map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}

	subSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	grpRepo := &r1r2HandlerGroupRepo{groups: make(map[int64]*service.Group)}
	accRepo := &r1r2HandlerAccountRepo{accounts: make(map[int64]*service.Account)}
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)
	h := NewSubsiteAdminHandler(consoleSvc)

	r := mountSubsiteAdminTestRouter(h, sub)
	selfGrp := r.Group("/api/v1/subsite-admin/self-operated", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
		c.Next()
	})
	selfGrp.POST("/groups", h.CreateSelfOperatedGroup)
	selfGrp.PUT("/groups/:id", h.UpdateSelfOperatedGroup)

	// 1. Main-site distributed group: set Chinese display name + image_rate_multiplier=2.2 + allow_image_generation=false
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{
		"enabled": true,
		"display_name": "「主力」生图通道 1 号",
		"description": "支持中文展示名",
		"rate_multiplier": 1.2,
		"allow_image_generation": false,
		"image_rate_multiplier": 2.2
	}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var env struct {
		Data subsiteGroupConfigDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, "「主力」生图通道 1 号", env.Data.DisplayName)
	require.True(t, env.Data.GroupAllowImageGeneration)
	require.NotNil(t, env.Data.AllowImageGeneration)
	require.False(t, *env.Data.AllowImageGeneration)
	require.False(t, env.Data.EffectiveAllowImageGeneration)
	require.NotNil(t, env.Data.ImageRateMultiplier)
	require.InDelta(t, 2.2, *env.Data.ImageRateMultiplier, 1e-9)
	require.InDelta(t, 1.5, env.Data.ImageFloorRateMultiplier, 1e-9)

	// 2. Inline rename (display_name only) preserves allow_image_generation=false and image_rate_multiplier=2.2
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"display_name":"「主力」生图通道（改名）"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, "「主力」生图通道（改名）", env.Data.DisplayName)
	require.NotNil(t, env.Data.AllowImageGeneration)
	require.False(t, *env.Data.AllowImageGeneration)
	require.NotNil(t, env.Data.ImageRateMultiplier)
	require.InDelta(t, 2.2, *env.Data.ImageRateMultiplier, 1e-9)

	// 3. Clearing image_rate_multiplier with explicit JSON null resets to default (nil)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{
		"enabled": true,
		"display_name": "「主力」生图通道（改名）",
		"rate_multiplier": 1.2,
		"allow_image_generation": true,
		"image_rate_multiplier": null
	}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.True(t, env.Data.EffectiveAllowImageGeneration)
	require.Nil(t, env.Data.ImageRateMultiplier)
	require.InDelta(t, 1.5, env.Data.EffectiveImageRateMultiplier, 1e-9)

	// 4. Attempting to enable image generation on main-site disabled group returns 400
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/11", bytes.NewBufferString(`{
		"enabled": true,
		"display_name": "纯文本分组",
		"rate_multiplier": 1.2,
		"allow_image_generation": true
	}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	// 5. Self-operated group POST/PUT with 50-char Chinese name (150 bytes) + image controls
	longChineseName := strings.Repeat("画", 50)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/self-operated/groups", bytes.NewBufferString(`{
		"name": "`+longChineseName+`",
		"platform": "gemini",
		"rate_multiplier": 1.2,
		"self_operated_funding_mode": "bonus_only",
		"allow_image_generation": true,
		"allow_batch_image_generation": true,
		"image_rate_independent": true,
		"image_rate_multiplier": 2.4
	}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var selfEnv struct {
		Data struct {
			ID                        int64   `json:"id"`
			Name                      string  `json:"name"`
			AllowImageGeneration      bool    `json:"allow_image_generation"`
			AllowBatchImageGeneration bool    `json:"allow_batch_image_generation"`
			ImageRateIndependent      bool    `json:"image_rate_independent"`
			ImageRateMultiplier       float64 `json:"image_rate_multiplier"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &selfEnv))
	require.Equal(t, longChineseName, selfEnv.Data.Name)
	require.True(t, selfEnv.Data.AllowImageGeneration)
	require.True(t, selfEnv.Data.AllowBatchImageGeneration)
	require.True(t, selfEnv.Data.ImageRateIndependent)
	require.InDelta(t, 2.4, selfEnv.Data.ImageRateMultiplier, 1e-9)

	// 6. Self-operated group PUT: 100-char Chinese name + disabling allow_image_generation clears batch image
	maxChineseName := strings.Repeat("图", 100)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/self-operated/groups/"+strconv.FormatInt(selfEnv.Data.ID, 10), bytes.NewBufferString(`{
		"name": "`+maxChineseName+`",
		"allow_image_generation": false,
		"allow_batch_image_generation": true,
		"image_rate_independent": false
	}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &selfEnv))
	require.Equal(t, maxChineseName, selfEnv.Data.Name)
	require.False(t, selfEnv.Data.AllowImageGeneration)
	require.False(t, selfEnv.Data.AllowBatchImageGeneration)
	require.False(t, selfEnv.Data.ImageRateIndependent)
}

func TestIssue993_GeminiV1BetaBlocksImageGenerationWhenGroupDisallows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &GatewayHandler{
		gatewayService: &service.GatewayService{},
	}
	groupID := int64(42)
	apiKey := &service.APIKey{
		ID:      7,
		UserID:  99,
		GroupID: &groupID,
		Group: &service.Group{
			ID:                   groupID,
			Platform:             service.PlatformGemini,
			Status:               service.StatusActive,
			AllowImageGeneration: false,
		},
		User: &service.User{ID: 99, Status: service.StatusActive},
	}

	for _, tc := range []struct {
		name        string
		modelAction string
		body        string
	}{
		{
			name:        "gemini image model blocked",
			modelAction: "/gemini-3-pro-image-preview:generateContent",
			body:        `{"contents":[{"role":"user","parts":[{"text":"draw a duck"}]}]}`,
		},
		{
			name:        "responseModalities IMAGE blocked",
			modelAction: "/gemini-2.5-flash:generateContent",
			body:        `{"contents":[{"role":"user","parts":[{"text":"draw a duck"}]}],"generationConfig":{"responseModalities":["TEXT","IMAGE"]}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models"+tc.modelAction, bytes.NewBufferString(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Params = gin.Params{{Key: "modelAction", Value: tc.modelAction}}
			c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99, Concurrency: 5})

			h.GeminiV1BetaModels(c)
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Contains(t, w.Body.String(), service.ImageGenerationPermissionMessage())
		})
	}
}

func TestIssue993_ChatCompletionsBlocksImageGenerationWhenGroupDisallows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &GatewayHandler{
		gatewayService: &service.GatewayService{},
	}
	groupID := int64(43)
	apiKey := &service.APIKey{
		ID:      8,
		UserID:  99,
		GroupID: &groupID,
		Group: &service.Group{
			ID:                   groupID,
			Platform:             service.PlatformGemini,
			Status:               service.StatusActive,
			AllowImageGeneration: false,
		},
		User: &service.User{ID: 99, Status: service.StatusActive},
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"gemini-3-pro-image-preview","messages":[{"role":"user","content":"draw a duck"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99, Concurrency: 5})

	h.ChatCompletions(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), service.ImageGenerationPermissionMessage())
}
