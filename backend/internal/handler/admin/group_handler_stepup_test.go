package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// 分组改价（rate_multiplier / 各模态单价 / 利润控制阈值）与 search_provider_api_key
// 写入属资金与凭据敏感写操作：必须与路由级 step-up 使用同一套错误码语义。
type groupStepUpHarness struct {
	stepUpEnabled bool
	granted       bool
	adminAPIKey   bool
}

func setupGroupStepUpRouter(t *testing.T, h groupStepUpHarness) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	svc := newStubAdminService()
	actorRepo := &totpDemotionActorRepo{actor: &service.User{
		ID: 41, Role: service.RoleAdmin, Status: service.StatusActive, TotpEnabled: true,
	}}
	cache := &totpDemotionGrantCache{}
	if h.granted {
		cache.grantUserID = 41
		cache.grantSession = "admin-session"
	}
	totpSvc := service.NewTotpService(actorRepo, nil, cache, nil, nil, nil)
	userSvc := service.NewUserService(actorRepo, nil, nil, nil)
	enabled := "false"
	if h.stepUpEnabled {
		enabled = "true"
	}
	settings := service.NewSettingService(&settingHandlerRepoStub{values: map[string]string{
		service.SettingKeyStepUpEnabled: enabled,
	}}, nil)

	groupHandler := NewGroupHandler(svc, nil, nil)
	groupHandler.SetStepUpDependencies(totpSvc, userSvc, settings)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 41})
		c.Set(middleware.ContextKeySessionID, "admin-session")
		if h.adminAPIKey {
			c.Set("auth_method", service.AuditAuthMethodAdminAPIKey)
		} else {
			c.Set("auth_method", service.AuditAuthMethodJWT)
		}
		c.Next()
	})
	router.POST("/api/v1/admin/groups", groupHandler.Create)
	router.PUT("/api/v1/admin/groups/:id", groupHandler.Update)
	return router
}

func disableGroupStepUpForTest(h *GroupHandler) {
	actorRepo := &totpDemotionActorRepo{}
	h.SetStepUpDependencies(
		service.NewTotpService(actorRepo, nil, &totpDemotionGrantCache{}, nil, nil, nil),
		service.NewUserService(actorRepo, nil, nil, nil),
		service.NewSettingService(&settingHandlerRepoStub{values: map[string]string{
			service.SettingKeyStepUpEnabled: "false",
		}}, nil),
	)
}

func doGroupRequest(t *testing.T, router *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	return rec
}

// 改价必须要求 step-up；完成后放行。
func TestGroupPricingChangeRequiresStepUp(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		t.Run(method, func(t *testing.T) {
			router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true})
			path := "/api/v1/admin/groups"
			if method == http.MethodPut {
				path += "/1"
			}
			rec := doGroupRequest(t, router, method, path, `{"name":"fixture","platform":"anthropic","rate_multiplier":1.5}`)
			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "STEP_UP_REQUIRED")
		})
	}

	// 完成 step-up 后放行。
	router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true, granted: true})
	rec := doGroupRequest(t, router, http.MethodPut, "/api/v1/admin/groups/1", `{"name":"fixture","platform":"anthropic","rate_multiplier":1.5}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// 只改名称/描述不触发门控：前端整表单回传默认定价不应打断日常运营。
func TestGroupNonPricingEditSkipsStepUp(t *testing.T) {
	router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true})
	rec := doGroupRequest(t, router, http.MethodPost, "/api/v1/admin/groups", `{"name":"fixture","platform":"anthropic","rate_multiplier":1}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = doGroupRequest(t, router, http.MethodPut, "/api/v1/admin/groups/1", `{"name":"renamed","description":"daily edit","rate_multiplier":1}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// 写入只写不读的 search_provider_api_key 等同写入上游凭据：要求 step-up。
func TestGroupSearchProviderCredentialRequiresStepUp(t *testing.T) {
	router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true})
	rec := doGroupRequest(t, router, http.MethodPut, "/api/v1/admin/groups/1", `{"name":"fixture","search_provider_api_key":"sk-search-secret"}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "STEP_UP_REQUIRED")
}

// 机器凭据无法完成 TOTP：改价必须返回 STEP_UP_ADMIN_API_KEY_FORBIDDEN。
func TestGroupPricingChangeRejectsAdminAPIKey(t *testing.T) {
	router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true, granted: true, adminAPIKey: true})
	rec := doGroupRequest(t, router, http.MethodPut, "/api/v1/admin/groups/1", `{"name":"fixture","rate_multiplier":2}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "STEP_UP_ADMIN_API_KEY_FORBIDDEN")
}

// step_up 开关关闭时保持门控引入前的行为（改价不再要求 2FA）。
func TestGroupPricingChangeStepUpDisabledKeepsLegacyBehavior(t *testing.T) {
	router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: false})
	rec := doGroupRequest(t, router, http.MethodPut, "/api/v1/admin/groups/1", `{"name":"fixture","rate_multiplier":2}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// DeepSeek 工具定价字段（fetch_price_per_1k / tool_rate_independent / tool_rate_multiplier）改动须触发 step-up；
// 传默认值不误拦截。
func TestGroupToolPricingChangeRequiresStepUp(t *testing.T) {
	for _, body := range []string{
		`{"name":"ds","platform":"deepseek","rate_multiplier":1,"fetch_price_per_1k":3.5}`,
		`{"name":"ds","platform":"deepseek","rate_multiplier":1,"tool_rate_independent":true}`,
		`{"name":"ds","platform":"deepseek","rate_multiplier":1,"tool_rate_multiplier":0.5}`,
	} {
		t.Run(body, func(t *testing.T) {
			router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true})
			rec := doGroupRequest(t, router, http.MethodPost, "/api/v1/admin/groups", body)
			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "STEP_UP_REQUIRED")
		})
	}

	router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true})
	rec := doGroupRequest(t, router, http.MethodPost, "/api/v1/admin/groups", `{"name":"ds","platform":"deepseek","rate_multiplier":1,"tool_rate_independent":false,"tool_rate_multiplier":1}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

// 非 DeepSeek 分组（如 Grok）PUT 传入 null 对共享价格字段保持“不修改”语义，不误触发 step-up；
// DeepSeek 分组传入 null 则清除价格，必须触发 step-up。
func TestUpdateGroupRequestTouchesPricing_PlatformNullSemantics(t *testing.T) {
	price := 5.0
	grok := &service.Group{
		ID:                           1,
		Platform:                     service.PlatformGrok,
		SearchPricePer1k:             &price,
		AudioTTSPricePerMillionChars: &price,
		AudioSTTPricePerHour:         &price,
	}
	reqNull := &UpdateGroupRequest{
		SearchPricePer1k:             optionalLimitField{set: true, value: nil},
		AudioTtsPricePerMillionChars: optionalLimitField{set: true, value: nil},
		AudioSttPricePerHour:         optionalLimitField{set: true, value: nil},
	}
	require.False(t, updateGroupRequestTouchesPricing(grok, reqNull), "Grok null shared price means unchanged")

	clear := -1.0
	reqClear := &UpdateGroupRequest{
		SearchPricePer1k: optionalLimitField{set: true, value: &clear},
	}
	require.True(t, updateGroupRequestTouchesPricing(grok, reqClear), "Grok -1 sentinel clears price and must trigger step-up")

	ds := &service.Group{
		ID:               2,
		Platform:         service.PlatformDeepseek,
		SearchPricePer1k: &price,
	}
	require.True(t, updateGroupRequestTouchesPricing(ds, reqNull), "DeepSeek null clears search_price_per_1k and must trigger step-up")
}

// H5 回归：补齐全部 13 个遗漏字段（OpenAI Fast/Ultrafast 开关与倍率、订阅类型与
// 日/周/月配额、独享/分站专属暴露面、跨组复制账号、降级/兜底分组）在建组与编辑时的
// step-up 判定，同时确保未改动的回显字段不误触发 2FA。
func TestGroupStepUpCoversAllThirteenSensitiveFields(t *testing.T) {
	floatPtr := func(v float64) *float64 { return &v }
	int64Ptr := func(v int64) *int64 { return &v }
	boolPtr := func(v bool) *bool { return &v }

	createTriggered := []struct {
		name string
		req  CreateGroupRequest
	}{
		{"free_openai_fast", CreateGroupRequest{FreeOpenAIFast: true}},
		{"force_openai_fast", CreateGroupRequest{ForceOpenAIFast: true}},
		{"openai_fast_multiplier", CreateGroupRequest{OpenAIFastMultiplier: floatPtr(1.5)}},
		{"openai_ultrafast_multiplier", CreateGroupRequest{OpenAIUltrafastMultiplier: floatPtr(2.5)}},
		{"subscription_type", CreateGroupRequest{SubscriptionType: service.SubscriptionTypeSubscription}},
		{"daily_limit_usd", CreateGroupRequest{DailyLimitUSD: optionalLimitField{set: true, value: floatPtr(10)}}},
		{"weekly_limit_usd_zero", CreateGroupRequest{WeeklyLimitUSD: optionalLimitField{set: true, value: floatPtr(0)}}},
		{"monthly_limit_usd", CreateGroupRequest{MonthlyLimitUSD: optionalLimitField{set: true, value: floatPtr(100)}}},
		{"is_exclusive", CreateGroupRequest{IsExclusive: true}},
		{"subsite_only", CreateGroupRequest{SubsiteOnly: true}},
		{"copy_accounts_from_group_ids", CreateGroupRequest{CopyAccountsFromGroupIDs: []int64{9}}},
		{"fallback_group_id", CreateGroupRequest{FallbackGroupID: int64Ptr(5)}},
		{"fallback_group_id_on_invalid_request", CreateGroupRequest{FallbackGroupIDOnInvalidRequest: int64Ptr(6)}},
	}
	for _, tc := range createTriggered {
		t.Run("create/"+tc.name, func(t *testing.T) {
			require.True(t, createGroupRequestTouchesPricing(&tc.req))
		})
	}

	// 建组默认值/显式 null 限额/0 清除哨兵不误触发 step-up。
	require.False(t, createGroupRequestTouchesPricing(&CreateGroupRequest{
		Name:                      "plain",
		Platform:                  service.PlatformOpenAI,
		RateMultiplier:            1,
		SubscriptionType:          service.SubscriptionTypeStandard,
		DailyLimitUSD:             optionalLimitField{set: true, value: nil},
		WeeklyLimitUSD:            optionalLimitField{set: true, value: floatPtr(-1)},
		OpenAIFastMultiplier:      floatPtr(0),
		OpenAIUltrafastMultiplier: floatPtr(0),
	}))

	baseTarget := &service.Group{
		ID:                              1,
		Platform:                        service.PlatformOpenAI,
		RateMultiplier:                  1,
		SubscriptionType:                service.SubscriptionTypeStandard,
		FreeOpenAIFast:                  false,
		ForceOpenAIFast:                 false,
		OpenAIFastMultiplier:            floatPtr(1.5),
		OpenAIUltrafastMultiplier:       floatPtr(2.5),
		DailyLimitUSD:                   floatPtr(20),
		WeeklyLimitUSD:                  floatPtr(100),
		MonthlyLimitUSD:                 floatPtr(300),
		IsExclusive:                     false,
		SubsiteOnly:                     false,
		FallbackGroupID:                 int64Ptr(7),
		FallbackGroupIDOnInvalidRequest: int64Ptr(8),
	}

	// 回显全部未修改值不得误触发 step-up。
	require.False(t, updateGroupRequestTouchesPricing(baseTarget, &UpdateGroupRequest{
		Name:                            "renamed",
		RateMultiplier:                  floatPtr(1),
		SubscriptionType:                service.SubscriptionTypeStandard,
		FreeOpenAIFast:                  boolPtr(false),
		ForceOpenAIFast:                 boolPtr(false),
		OpenAIFastMultiplier:            floatPtr(1.5),
		OpenAIUltrafastMultiplier:       floatPtr(2.5),
		DailyLimitUSD:                   optionalLimitField{set: true, value: floatPtr(20)},
		WeeklyLimitUSD:                  optionalLimitField{set: true, value: floatPtr(100)},
		MonthlyLimitUSD:                 optionalLimitField{set: true, value: floatPtr(300)},
		IsExclusive:                     boolPtr(false),
		SubsiteOnly:                     boolPtr(false),
		FallbackGroupID:                 int64Ptr(7),
		FallbackGroupIDOnInvalidRequest: int64Ptr(8),
	}))

	updateTriggered := []struct {
		name string
		req  UpdateGroupRequest
	}{
		{"free_openai_fast", UpdateGroupRequest{FreeOpenAIFast: boolPtr(true)}},
		{"force_openai_fast", UpdateGroupRequest{ForceOpenAIFast: boolPtr(true)}},
		{"openai_fast_multiplier_change", UpdateGroupRequest{OpenAIFastMultiplier: floatPtr(1.2)}},
		{"openai_fast_multiplier_clear", UpdateGroupRequest{OpenAIFastMultiplier: floatPtr(0)}},
		{"openai_ultrafast_multiplier_change", UpdateGroupRequest{OpenAIUltrafastMultiplier: floatPtr(3.0)}},
		{"openai_ultrafast_multiplier_clear", UpdateGroupRequest{OpenAIUltrafastMultiplier: floatPtr(0)}},
		{"subscription_type", UpdateGroupRequest{SubscriptionType: service.SubscriptionTypeSubscription}},
		{"daily_limit_change", UpdateGroupRequest{DailyLimitUSD: optionalLimitField{set: true, value: floatPtr(50)}}},
		{"daily_limit_clear", UpdateGroupRequest{DailyLimitUSD: optionalLimitField{set: true, value: nil}}},
		{"weekly_limit_change", UpdateGroupRequest{WeeklyLimitUSD: optionalLimitField{set: true, value: floatPtr(200)}}},
		{"monthly_limit_clear", UpdateGroupRequest{MonthlyLimitUSD: optionalLimitField{set: true, value: floatPtr(-1)}}},
		{"is_exclusive", UpdateGroupRequest{IsExclusive: boolPtr(true)}},
		{"subsite_only", UpdateGroupRequest{SubsiteOnly: boolPtr(true)}},
		{"copy_accounts_from_group_ids", UpdateGroupRequest{CopyAccountsFromGroupIDs: []int64{9}}},
		{"fallback_group_id_change", UpdateGroupRequest{FallbackGroupID: int64Ptr(12)}},
		{"fallback_group_id_clear", UpdateGroupRequest{FallbackGroupID: int64Ptr(0)}},
		{"fallback_invalid_change", UpdateGroupRequest{FallbackGroupIDOnInvalidRequest: int64Ptr(13)}},
		{"fallback_invalid_clear", UpdateGroupRequest{FallbackGroupIDOnInvalidRequest: int64Ptr(0)}},
	}
	for _, tc := range updateTriggered {
		t.Run("update/"+tc.name, func(t *testing.T) {
			require.True(t, updateGroupRequestTouchesPricing(baseTarget, &tc.req))
		})
	}

	// HTTP 端到端断言：未过 2FA 改 free_openai_fast / copy_accounts_from_group_ids 被 403 拦截。
	for _, body := range []string{
		`{"name":"fixture","free_openai_fast":true}`,
		`{"name":"fixture","is_exclusive":true}`,
		`{"name":"fixture","copy_accounts_from_group_ids":[9]}`,
	} {
		router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true})
		rec := doGroupRequest(t, router, http.MethodPut, "/api/v1/admin/groups/1", body)
		require.Equal(t, http.StatusForbidden, rec.Code, body)
		require.Contains(t, rec.Body.String(), "STEP_UP_REQUIRED", body)
	}
}

func TestGroupStepUpCoversDailyResetMode(t *testing.T) {
	strPtr := func(v string) *string { return &v }

	// Create: anchored_24h triggers step-up; omitted or default calendar does not.
	require.True(t, createGroupRequestTouchesPricing(&CreateGroupRequest{
		Name:           "sub-anchored",
		Platform:       service.PlatformAnthropic,
		RateMultiplier: 1,
		DailyResetMode: service.DailyResetModeAnchored24h,
	}))
	require.False(t, createGroupRequestTouchesPricing(&CreateGroupRequest{
		Name:           "plain-default",
		Platform:       service.PlatformAnthropic,
		RateMultiplier: 1,
		DailyResetMode: service.DailyResetModeCalendar,
	}))
	require.False(t, createGroupRequestTouchesPricing(&CreateGroupRequest{
		Name:           "plain-empty",
		Platform:       service.PlatformAnthropic,
		RateMultiplier: 1,
	}))

	calendarGroup := &service.Group{
		ID:             1,
		Platform:       service.PlatformAnthropic,
		RateMultiplier: 1,
		DailyResetMode: service.DailyResetModeCalendar,
	}
	anchoredGroup := &service.Group{
		ID:             2,
		Platform:       service.PlatformAnthropic,
		RateMultiplier: 1,
		DailyResetMode: service.DailyResetModeAnchored24h,
	}

	// Update: changing mode triggers step-up; echoing unchanged mode or omitting does not.
	require.True(t, updateGroupRequestTouchesPricing(calendarGroup, &UpdateGroupRequest{
		DailyResetMode: strPtr(service.DailyResetModeAnchored24h),
	}))
	require.True(t, updateGroupRequestTouchesPricing(anchoredGroup, &UpdateGroupRequest{
		DailyResetMode: strPtr(service.DailyResetModeCalendar),
	}))
	require.True(t, updateGroupRequestTouchesPricing(anchoredGroup, &UpdateGroupRequest{
		DailyResetMode: strPtr(""),
	}))
	require.False(t, updateGroupRequestTouchesPricing(calendarGroup, &UpdateGroupRequest{
		Name:           "renamed",
		DailyResetMode: strPtr(service.DailyResetModeCalendar),
	}))
	require.False(t, updateGroupRequestTouchesPricing(anchoredGroup, &UpdateGroupRequest{
		Name:           "renamed",
		DailyResetMode: strPtr(service.DailyResetModeAnchored24h),
	}))
	require.False(t, updateGroupRequestTouchesPricing(anchoredGroup, &UpdateGroupRequest{
		Name: "renamed",
	}))

	// HTTP end-to-end assertions for POST and PUT.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/admin/groups", `{"name":"g1","platform":"anthropic","rate_multiplier":1,"daily_reset_mode":"anchored_24h"}`},
		{http.MethodPut, "/api/v1/admin/groups/1", `{"name":"g1","daily_reset_mode":"anchored_24h"}`},
	} {
		router := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true})
		rec := doGroupRequest(t, router, tc.method, tc.path, tc.body)
		require.Equal(t, http.StatusForbidden, rec.Code, tc.body)
		require.Contains(t, rec.Body.String(), "STEP_UP_REQUIRED", tc.body)

		grantedRouter := setupGroupStepUpRouter(t, groupStepUpHarness{stepUpEnabled: true, granted: true})
		recOK := doGroupRequest(t, grantedRouter, tc.method, tc.path, tc.body)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
	}
}
