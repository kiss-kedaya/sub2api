//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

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
		{
			name:        "imagen predict model blocked",
			modelAction: "/imagen-3.0-generate-002:predict",
			body:        `{"instances":[{"prompt":"draw a duck"}],"parameters":{"sampleCount":1}}`,
		},
		{
			name:        "custom alias predict action blocked",
			modelAction: "/custom-alias:predict",
			body:        `{"instances":[{"prompt":"draw a duck"}]}`,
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

	// Multi-group key [disabled, enabled]: pre-routing must NOT early-403 and
	// must inject OpenAIImageGenerationIntent onto request context so routing
	// skips image-disabled groups.
	t.Run("multi-group key injects image intent instead of early 403", func(t *testing.T) {
		multiKey := &service.APIKey{
			ID:            71,
			UserID:        99,
			GroupID:       &groupID,
			RouteGroupIDs: []int64{groupID, 43},
			Group:         apiKey.Group,
			User:          apiKey.User,
		}
		hMulti := &GatewayHandler{
			gatewayService: &service.GatewayService{},
			concurrencyHelper: &ConcurrencyHelper{
				concurrencyService: service.NewConcurrencyService(&issue993StopAtUserSlotCache{}),
			},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/imagen-3.0-generate-002:predict", bytes.NewBufferString(`{"instances":[{"prompt":"draw a duck"}]}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = gin.Params{{Key: "modelAction", Value: "/imagen-3.0-generate-002:predict"}}
		c.Set(string(middleware2.ContextKeyAPIKey), multiKey)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99, Concurrency: 1})

		hMulti.GeminiV1BetaModels(c)
		require.NotEqual(t, http.StatusForbidden, w.Code, "multi-group key must not early-403 before route selection")
		require.True(t, service.OpenAIImageGenerationIntentFromContext(c.Request.Context()), "image intent must be injected onto request context for multi-group routing")
	})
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

func TestIssue993_OpenAIChatCompletionsBlocksImageGenerationWhenGroupDisallows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &OpenAIGatewayHandler{
		gatewayService:      &service.OpenAIGatewayService{},
		billingCacheService: service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple}, nil),
		apiKeyService:       &service.APIKeyService{},
		concurrencyHelper: &ConcurrencyHelper{
			concurrencyService: service.NewConcurrencyService(&issue993StopAtUserSlotCache{}),
		},
		cfg: &config.Config{},
	}
	groupID := int64(44)
	baseKey := func(platform string) *service.APIKey {
		gid := groupID
		return &service.APIKey{
			ID:      80,
			UserID:  99,
			GroupID: &gid,
			Group: &service.Group{
				ID:                   gid,
				Platform:             platform,
				Status:               service.StatusActive,
				AllowImageGeneration: false,
			},
			User: &service.User{ID: 99, Status: service.StatusActive},
		}
	}

	for _, tc := range []struct {
		name     string
		platform string
		body     string
	}{
		{
			name:     "grok-imagine-image blocked on OpenAI chat completions handler",
			platform: service.PlatformGrok,
			body:     `{"model":"grok-imagine-image-2.0","messages":[{"role":"user","content":"draw a duck"}]}`,
		},
		{
			name:     "xai prefixed grok-imagine-image blocked",
			platform: service.PlatformGrok,
			body:     `{"model":"xai/grok-imagine-image","messages":[{"role":"user","content":"draw a duck"}]}`,
		},
		{
			name:     "modalities image blocked on OpenAI chat completions handler",
			platform: service.PlatformOpenAI,
			body:     `{"model":"gpt-4o","modalities":["text","image"],"messages":[{"role":"user","content":"draw a duck"}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware2.ContextKeyAPIKey), baseKey(tc.platform))
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99, Concurrency: 5})

			h.ChatCompletions(c)
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Contains(t, w.Body.String(), service.ImageGenerationPermissionMessage())
		})
	}

	// Multi-group key must inject OpenAIImageGenerationIntent and not early-403.
	t.Run("multi-group key injects image intent", func(t *testing.T) {
		key := baseKey(service.PlatformGrok)
		key.RouteGroupIDs = []int64{groupID, groupID + 1}
		hMulti := &OpenAIGatewayHandler{
			gatewayService:      &service.OpenAIGatewayService{},
			billingCacheService: service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &config.Config{RunMode: config.RunModeSimple}, nil),
			apiKeyService:       &service.APIKeyService{},
			concurrencyHelper: &ConcurrencyHelper{
				concurrencyService: service.NewConcurrencyService(&issue993StopAtUserSlotCache{}),
			},
			cfg: &config.Config{},
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"grok-imagine-image-2.0","messages":[{"role":"user","content":"draw a duck"}]}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware2.ContextKeyAPIKey), key)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99, Concurrency: 1})

		hMulti.ChatCompletions(c)
		require.NotEqual(t, http.StatusForbidden, w.Code)
		require.True(t, service.OpenAIImageGenerationIntentFromContext(c.Request.Context()))
	})
}

func TestIssue993_MessagesEndpointBlocksImageGenerationModelWhenGroupDisallows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &GatewayHandler{
		gatewayService: &service.GatewayService{},
		cfg:            &config.Config{},
	}
	groupID := int64(45)
	apiKey := &service.APIKey{
		ID:      81,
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

	for _, model := range []string{"gemini-3-pro-image-preview", "imagen-3.0-generate-002"} {
		t.Run(model, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			body := `{"model":"` + model + `","max_tokens":256,"messages":[{"role":"user","content":"draw a duck"}]}`
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewBufferString(body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99, Concurrency: 5})

			h.Messages(c)
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Contains(t, w.Body.String(), service.ImageGenerationPermissionMessage())
		})
	}
}

func TestIssue993_GatewayResponsesExplicitVsPassiveImageIntent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(46)
	makeKey := func() *service.APIKey {
		gid := groupID
		return &service.APIKey{
			ID:      82,
			UserID:  99,
			GroupID: &gid,
			Group: &service.Group{
				ID:                             gid,
				Platform:                       service.PlatformAnthropic,
				Status:                         service.StatusActive,
				AllowImageGeneration:           false,
				CrossProtocolConversionEnabled: true,
			},
			User: &service.User{ID: 99, Status: service.StatusActive},
		}
	}
	h := &GatewayHandler{
		gatewayService: &service.GatewayService{},
		concurrencyHelper: &ConcurrencyHelper{
			concurrencyService: service.NewConcurrencyService(&issue993StopAtUserSlotCache{}),
		},
		cfg: &config.Config{},
	}

	// Explicit native image_generation tool must return 403 on single-group disabled key.
	t.Run("explicit native image_generation returns 403", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		body := `{"model":"claude-sonnet-4-6","tools":[{"type":"image_generation"}],"input":"draw a duck"}`
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware2.ContextKeyAPIKey), makeKey())
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99, Concurrency: 1})

		h.Responses(c)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), service.ImageGenerationPermissionMessage())
	})

	// Codex passive image_gen namespace declaration must NOT set image intent or 403.
	t.Run("passive image_gen namespace does not set image intent or 403", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		body := `{"model":"claude-sonnet-4-6","tools":[{"type":"namespace","name":"image_gen","tools":[{"type":"function","name":"imagegen"}]}],"tool_choice":"auto","input":"write code"}`
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(string(middleware2.ContextKeyAPIKey), makeKey())
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 99, Concurrency: 1})

		h.Responses(c)
		require.NotEqual(t, http.StatusForbidden, w.Code)
		require.False(t, service.OpenAIImageGenerationIntentFromContext(c.Request.Context()))
	})
}

type issue993StopAtUserSlotCache struct {
	helperConcurrencyCacheStub
}

func (s *issue993StopAtUserSlotCache) AcquireUserSlot(_ context.Context, _ int64, _ int, _ string) (bool, error) {
	return false, context.Canceled
}

type issue993WSLookupWithSubsite struct {
	key        *service.APIKey
	groups     map[int64]*service.Group
	apiKeySvc  *service.APIKeyService
	subsiteSvc *service.SubsiteService
}

func (s *issue993WSLookupWithSubsite) GetByKey(_ context.Context, _ string) (*service.APIKey, error) {
	cp := *s.key
	return &cp, nil
}

func (s *issue993WSLookupWithSubsite) GetGroupByIDLite(_ context.Context, id int64) (*service.Group, error) {
	if g, ok := s.groups[id]; ok {
		return g, nil
	}
	return nil, service.ErrGroupNotFound
}

func (s *issue993WSLookupWithSubsite) IsGroupAllowedForSubsiteAPIKey(ctx context.Context, key *service.APIKey, group *service.Group) bool {
	if s.subsiteSvc == nil || key == nil || key.User == nil || group == nil {
		return true
	}
	return s.subsiteSvc.IsGroupAllowedForSubsiteUser(ctx, key.User, group)
}

func (s *issue993WSLookupWithSubsite) ApplySubsiteRuntimeGroupConstraints(ctx context.Context, apiKey *service.APIKey) {
	if s.apiKeySvc != nil {
		s.apiKeySvc.ApplySubsiteRuntimeGroupConstraints(ctx, apiKey)
	}
}

func TestIssue993_OpenAIWSTurnRefreshAppliesSubsiteImageConstraint(t *testing.T) {
	subID := int64(77)
	primaryGID := int64(201)
	boundGID := int64(202)
	disallow := false
	subRepo := &h4SubsiteRepoStub{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: primaryGID, Name: "Primary", Platform: service.PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true, AllowImageGeneration: true, ImageConfigKnown: true},
			{ID: boundGID, Name: "BoundRoute", Platform: service.PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true, AllowImageGeneration: true, ImageConfigKnown: true},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			subID: {
				{SubsiteID: subID, GroupID: primaryGID, Enabled: true, RateMultiplier: 1.2},
				{SubsiteID: subID, GroupID: boundGID, Enabled: true, RateMultiplier: 1.2, AllowImageGeneration: &disallow},
			},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	apiKeySvc := service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, &config.Config{})
	apiKeySvc.SetSubsiteService(subSvc)

	livePrimary := &service.Group{
		ID: primaryGID, Name: "Primary", Platform: service.PlatformOpenAI, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, SubsiteDistributable: true, AllowImageGeneration: true,
	}
	liveBound := &service.Group{
		ID: boundGID, Name: "BoundRoute", Platform: service.PlatformOpenAI, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, SubsiteDistributable: true, AllowImageGeneration: true, AllowBatchImageGeneration: true,
	}
	user := &service.User{ID: 505, Email: "ws-sub@example.test", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &subID}

	// Latest DB key points to primaryGID, authorizing both [primaryGID, boundGID];
	// the live WS connection was bound to boundGID.
	latestKey := &service.APIKey{
		ID: 901, UserID: user.ID, Key: "ws-subsite-key", Status: service.StatusActive,
		GroupID: &primaryGID, RouteGroupIDs: []int64{primaryGID, boundGID}, Group: livePrimary, User: user,
	}
	connKey := &service.APIKey{
		ID: 901, UserID: user.ID, Key: "ws-subsite-key", Status: service.StatusActive,
		GroupID: &boundGID, RouteGroupIDs: []int64{primaryGID, boundGID}, Group: liveBound, User: user,
	}

	lookup := &issue993WSLookupWithSubsite{
		key:        latestKey,
		groups:     map[int64]*service.Group{primaryGID: livePrimary, boundGID: liveBound},
		apiKeySvc:  apiKeySvc,
		subsiteSvc: subSvc,
	}

	refreshed, err := refreshOpenAIWSTurnBillingAPIKey(context.Background(), lookup, connKey)
	require.NoError(t, err)
	require.NotNil(t, refreshed)
	require.NotNil(t, refreshed.Group)
	require.Equal(t, boundGID, refreshed.Group.ID)
	require.False(t, refreshed.Group.AllowImageGeneration, "WS turn refresh MUST apply subsite allow_image_generation=false onto live bound group")
	require.False(t, refreshed.Group.AllowBatchImageGeneration)
	require.True(t, liveBound.AllowImageGeneration, "shared liveGroup pointer MUST NOT be mutated")
}

func TestIssue993_PerRequestImagePreauthorizationUsesImageAndSubsiteMultipliers(t *testing.T) {
	subID := int64(88)
	groupID := int64(501)
	customImgRate := 2.5
	subRepo := &h4SubsiteRepoStub{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{
				ID:                   groupID,
				Name:                 "ImageDistGroup",
				Platform:             service.PlatformOpenAI,
				RateMultiplier:       1.0,
				SubsiteDistributable: true,
				AllowImageGeneration: true,
				ImageRateIndependent: true,
				ImageRateMultiplier:  1.5,
				ImageConfigKnown:     true,
			},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			subID: {{
				SubsiteID:           subID,
				GroupID:             groupID,
				Enabled:             true,
				RateMultiplier:      1.2,
				ImageRateMultiplier: &customImgRate,
			}},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

	oaiSvc := &service.OpenAIGatewayService{}
	oaiSvc.SetSubsiteService(subSvc)
	gwSvc := &service.GatewayService{}
	gwSvc.SetSubsiteService(subSvc)

	group := &service.Group{
		ID:                   groupID,
		Platform:             service.PlatformOpenAI,
		Status:               service.StatusActive,
		RateMultiplier:       1.0,
		PeakRateEnabled:      true,
		PeakStart:            "00:00",
		PeakEnd:              "23:59",
		PeakRateMultiplier:   2.0,
		SubsiteDistributable: true,
		AllowImageGeneration: true,
		ImageRateIndependent: true,
		ImageRateMultiplier:  1.5,
	}
	subKey := &service.APIKey{
		ID: 510, UserID: 511, GroupID: &groupID, Group: group,
		User: &service.User{ID: 511, Email: "sub@example.test", Role: service.RoleUser, SubsiteID: &subID},
	}
	mainKey := &service.APIKey{
		ID: 512, UserID: 513, GroupID: &groupID, Group: group,
		User: &service.User{ID: 513, Email: "main@example.test", Role: service.RoleUser},
	}
	now := time.Now()

	// 1. OpenAIGatewayService: subsite user per-request image preauth gets 2.5x (not text*peak 2.4x).
	preauthSub := &preauthorizerStub{requires: true}
	_, err := preauthorizePerRequestGatewayRequest(
		context.Background(), preauthSub, oaiSvc, subKey, nil,
		[]byte(`{"model":"gpt-image-2","prompt":"duck"}`), "gpt-image-2", now,
		service.PerRequestPreauthorizationEstimate{RequestCount: 2, SizeTier: "2K"},
	)
	require.NoError(t, err)
	require.NotNil(t, preauthSub.captured)
	require.InDelta(t, 2.5, preauthSub.captured.CostInput.RateMultiplier, 1e-9)

	// 2. OpenAIGatewayService: main-site user per-request image preauth gets group independent image rate 1.5x (not peak 2.0x).
	preauthMain := &preauthorizerStub{requires: true}
	_, err = preauthorizePerRequestGatewayRequest(
		context.Background(), preauthMain, oaiSvc, mainKey, nil,
		[]byte(`{"model":"gpt-image-2","prompt":"duck"}`), "gpt-image-2", now,
		service.PerRequestPreauthorizationEstimate{RequestCount: 1, SizeTier: "1K"},
	)
	require.NoError(t, err)
	require.NotNil(t, preauthMain.captured)
	require.InDelta(t, 1.5, preauthMain.captured.CostInput.RateMultiplier, 1e-9)

	// 3. GatewayService matches the exact same image multiplier semantics.
	preauthGW := &preauthorizerStub{requires: true}
	_, err = preauthorizePerRequestGatewayRequest(
		context.Background(), preauthGW, gwSvc, subKey, nil,
		[]byte(`{"model":"gemini-3-pro-image-preview"}`), "gemini-3-pro-image-preview", now,
		service.PerRequestPreauthorizationEstimate{RequestCount: 1, SizeTier: "1K"},
	)
	require.NoError(t, err)
	require.NotNil(t, preauthGW.captured)
	require.InDelta(t, 2.5, preauthGW.captured.CostInput.RateMultiplier, 1e-9)
}
