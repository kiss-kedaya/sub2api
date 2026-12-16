package handler

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type codexUsageTestUserRepo struct {
	service.UserRepository
	user  *service.User
	calls int
}

func (r *codexUsageTestUserRepo) GetByID(context.Context, int64) (*service.User, error) {
	r.calls++
	return r.user, nil
}

type codexUsageTestAPIKeyRepo struct {
	service.APIKeyRepository
	keys         map[string]*service.APIKey
	touchCount   int
	teamWalletFn func(context.Context, int64) (*service.AccountWallet, error)
}

func (r *codexUsageTestAPIKeyRepo) GetByKeyForAuth(_ context.Context, rawKey string) (*service.APIKey, error) {
	if key, ok := r.keys[rawKey]; ok {
		return key, nil
	}
	return nil, service.ErrAPIKeyNotFound
}

func (r *codexUsageTestAPIKeyRepo) UpdateLastUsed(_ context.Context, _ int64, _ time.Time) error {
	r.touchCount++
	return nil
}

type codexUsageTestUsageRepo struct {
	service.UsageLogRepository
	actualCost float64
	calls      int
	lastStart  time.Time
	lastEnd    time.Time
	err        error
}

func (r *codexUsageTestUsageRepo) GetAPIKeyStatsAggregated(_ context.Context, _ int64, start, end time.Time) (*usagestats.UsageStats, error) {
	r.calls++
	r.lastStart = start
	r.lastEnd = end
	if r.err != nil {
		return nil, r.err
	}
	return &usagestats.UsageStats{
		TotalCost:        r.actualCost * 1.25,
		TotalActualCost:  r.actualCost,
		TotalAccountCost: ptrFloat(999.99), // upstream cost must never leak
	}, nil
}

func TestFormatCodexUSDAmount(t *testing.T) {
	validPattern := regexp.MustCompile(`^[0-9]+\.[0-9]{2,9}$`)
	cases := []struct {
		in   float64
		want string
	}{
		{0, "0.00"},
		{-12.34, "0.00"},
		{math.NaN(), "0.00"},
		{math.Inf(1), "0.00"},
		{math.Inf(-1), "0.00"},
		{100, "100.00"},
		{12.3, "12.30"},
		{12.34, "12.34"},
		{0.0005, "0.0005"},
		{0.000001, "0.000001"},
		{1e-9, "0.00"},
		{123456.789012, "123456.789012"},
	}
	for _, tc := range cases {
		got := formatCodexUSDAmount(tc.in)
		require.Equal(t, tc.want, got, "in=%v", tc.in)
		require.Regexp(t, validPattern, got, "in=%v", tc.in)
	}
}

func TestCodexUsageMeHandlerModesAndInvariants(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fixedNow := time.Date(2026, time.December, 16, 15, 30, 0, 0, time.UTC)
	origNow := codexUsageMeNowFunc
	codexUsageMeNowFunc = func() time.Time { return fixedNow }
	t.Cleanup(func() { codexUsageMeNowFunc = origNow })

	wantStart := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC).Unix()
	wantEnd := time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC).Unix()

	parseResp := func(t *testing.T, rec *httptest.ResponseRecorder) codexUsageMeResponse {
		t.Helper()
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
		require.Equal(t, "Authorization", rec.Header().Get("Vary"))
		require.Less(t, rec.Body.Len(), 64*1024)
		// White-label / privacy hygiene: never leak email, upstream cost, or internal brand names.
		bodyStr := rec.Body.String()
		require.NotContains(t, bodyStr, "999.99")
		require.NotContains(t, bodyStr, "secret-owner@example.com")
		require.NotContains(t, strings.ToLower(bodyStr), "kedaya")
		require.NotContains(t, strings.ToLower(bodyStr), "sub2api")

		var resp codexUsageMeResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.UsagePeriods, 1)
		p := resp.UsagePeriods[0]
		require.Equal(t, "month", p.Period)
		require.Equal(t, wantStart, p.PeriodStart)
		require.Equal(t, wantEnd, p.PeriodEnd)
		require.Equal(t, "usd", p.CurrentUsageAmount.Unit)
		require.Contains(t, p.CurrentUsageAmount.Amount, ".")
		if p.EffectiveUsageLimit != nil {
			require.Equal(t, "usd", p.EffectiveUsageLimit.Unit)
			require.Contains(t, p.EffectiveUsageLimit.Amount, ".")
		}
		return resp
	}

	t.Run("quota-limited key active reports key quota without exposing owner balance", func(t *testing.T) {
		userRepo := &codexUsageTestUserRepo{user: &service.User{ID: 7, Email: "secret-owner@example.com", Status: service.StatusActive, Balance: 5000}}
		usageRepo := &codexUsageTestUsageRepo{actualCost: 99}
		apiKeySvc := service.NewAPIKeyService(&codexUsageTestAPIKeyRepo{}, userRepo, nil, nil, nil, nil, &config.Config{})
		h := &GatewayHandler{
			apiKeyService: apiKeySvc,
			usageService:  service.NewUsageService(usageRepo, nil, nil, nil),
			cfg:           &config.Config{RunMode: config.RunModeStandard},
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:        101,
			UserID:    7,
			Status:    service.StatusAPIKeyActive,
			Quota:     100,
			QuotaUsed: 12.34,
			User:      userRepo.user,
		})

		h.CodexUsageMe(c)
		resp := parseResp(t, rec)
		require.False(t, resp.Reached)
		require.Equal(t, "12.34", resp.UsagePeriods[0].CurrentUsageAmount.Amount)
		require.NotNil(t, resp.UsagePeriods[0].EffectiveUsageLimit)
		require.Equal(t, "100.00", resp.UsagePeriods[0].EffectiveUsageLimit.Amount)
		require.Equal(t, 0, usageRepo.calls, "quota-limited key should not query usage_logs")
	})

	t.Run("quota-limited key exhausted skips wallet read and returns reached=true", func(t *testing.T) {
		userRepo := &codexUsageTestUserRepo{user: &service.User{ID: 7, Status: service.StatusActive, Balance: 5000}}
		apiKeySvc := service.NewAPIKeyService(&codexUsageTestAPIKeyRepo{}, userRepo, nil, nil, nil, nil, &config.Config{})
		h := &GatewayHandler{
			apiKeyService: apiKeySvc,
			cfg:           &config.Config{RunMode: config.RunModeStandard},
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:        102,
			UserID:    7,
			Status:    service.StatusAPIKeyQuotaExhausted,
			Quota:     50,
			QuotaUsed: 50,
			User:      userRepo.user,
		})

		h.CodexUsageMe(c)
		resp := parseResp(t, rec)
		require.True(t, resp.Reached)
		require.Equal(t, "50.00", resp.UsagePeriods[0].CurrentUsageAmount.Amount)
		require.NotNil(t, resp.UsagePeriods[0].EffectiveUsageLimit)
		require.Equal(t, "50.00", resp.UsagePeriods[0].EffectiveUsageLimit.Amount)
		require.Equal(t, 0, userRepo.calls, "exhausted quota key must not read owner wallet")
	})

	t.Run("quota-limited key with zero owner balance reports reached=true", func(t *testing.T) {
		userRepo := &codexUsageTestUserRepo{user: &service.User{ID: 7, Status: service.StatusActive, Balance: 0}}
		apiKeySvc := service.NewAPIKeyService(&codexUsageTestAPIKeyRepo{}, userRepo, nil, nil, nil, nil, &config.Config{})
		h := &GatewayHandler{
			apiKeyService: apiKeySvc,
			cfg:           &config.Config{RunMode: config.RunModeStandard},
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:        103,
			UserID:    7,
			Status:    service.StatusAPIKeyActive,
			Quota:     100,
			QuotaUsed: 10,
			User:      userRepo.user,
		})

		h.CodexUsageMe(c)
		resp := parseResp(t, rec)
		require.True(t, resp.Reached)
		require.Equal(t, "10.00", resp.UsagePeriods[0].CurrentUsageAmount.Amount)
		require.Equal(t, "100.00", resp.UsagePeriods[0].EffectiveUsageLimit.Amount)
	})

	t.Run("unrestricted key combines UTC monthly spend with available wallet balance", func(t *testing.T) {
		userRepo := &codexUsageTestUserRepo{user: &service.User{ID: 7, Email: "secret-owner@example.com", Status: service.StatusActive, Balance: 87.66}}
		usageRepo := &codexUsageTestUsageRepo{actualCost: 12.34}
		apiKeySvc := service.NewAPIKeyService(&codexUsageTestAPIKeyRepo{}, userRepo, nil, nil, nil, nil, &config.Config{})
		h := &GatewayHandler{
			apiKeyService: apiKeySvc,
			usageService:  service.NewUsageService(usageRepo, nil, nil, nil),
			cfg:           &config.Config{RunMode: config.RunModeStandard},
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:     104,
			UserID: 7,
			Status: service.StatusAPIKeyActive,
			User:   userRepo.user,
		})

		h.CodexUsageMe(c)
		resp := parseResp(t, rec)
		require.False(t, resp.Reached)
		require.Equal(t, "12.34", resp.UsagePeriods[0].CurrentUsageAmount.Amount)
		require.NotNil(t, resp.UsagePeriods[0].EffectiveUsageLimit)
		require.Equal(t, "100.00", resp.UsagePeriods[0].EffectiveUsageLimit.Amount)
		require.Equal(t, 1, usageRepo.calls)
		require.Equal(t, wantStart, usageRepo.lastStart.UTC().Unix())
		require.Equal(t, wantEnd, usageRepo.lastEnd.UTC().Unix())
	})

	t.Run("unrestricted key with zero balance returns reached=true and limit==current", func(t *testing.T) {
		userRepo := &codexUsageTestUserRepo{user: &service.User{ID: 7, Status: service.StatusActive, Balance: 0}}
		usageRepo := &codexUsageTestUsageRepo{actualCost: 25.5}
		apiKeySvc := service.NewAPIKeyService(&codexUsageTestAPIKeyRepo{}, userRepo, nil, nil, nil, nil, &config.Config{})
		h := &GatewayHandler{
			apiKeyService: apiKeySvc,
			usageService:  service.NewUsageService(usageRepo, nil, nil, nil),
			cfg:           &config.Config{RunMode: config.RunModeStandard},
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:     105,
			UserID: 7,
			Status: service.StatusAPIKeyActive,
			User:   userRepo.user,
		})

		h.CodexUsageMe(c)
		resp := parseResp(t, rec)
		require.True(t, resp.Reached)
		require.Equal(t, "25.50", resp.UsagePeriods[0].CurrentUsageAmount.Amount)
		require.NotNil(t, resp.UsagePeriods[0].EffectiveUsageLimit)
		require.Equal(t, "25.50", resp.UsagePeriods[0].EffectiveUsageLimit.Amount)
	})

	t.Run("subscription group with monthly limit reports monthly usage and cap", func(t *testing.T) {
		monthlyLimit := 200.0
		subStart := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
		h := &GatewayHandler{cfg: &config.Config{RunMode: config.RunModeStandard}}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:     106,
			UserID: 7,
			Status: service.StatusAPIKeyActive,
			Group: &service.Group{
				ID:               5,
				Platform:         service.PlatformOpenAI,
				SubscriptionType: service.SubscriptionTypeSubscription,
				MonthlyLimitUSD:  &monthlyLimit,
			},
		})
		c.Set(string(middleware2.ContextKeySubscription), &service.UserSubscription{
			ID:                 9,
			UserID:             7,
			GroupID:            5,
			Status:             service.SubscriptionStatusActive,
			MonthlyUsageUSD:    170.25,
			MonthlyWindowStart: &subStart,
			ExpiresAt:          fixedNow.Add(10 * 24 * time.Hour),
		})

		h.CodexUsageMe(c)
		resp := parseResp(t, rec)
		require.False(t, resp.Reached)
		require.Equal(t, "170.25", resp.UsagePeriods[0].CurrentUsageAmount.Amount)
		require.NotNil(t, resp.UsagePeriods[0].EffectiveUsageLimit)
		require.Equal(t, "200.00", resp.UsagePeriods[0].EffectiveUsageLimit.Amount)
	})

	t.Run("simple mode returns null effective_usage_limit", func(t *testing.T) {
		h := &GatewayHandler{cfg: &config.Config{RunMode: config.RunModeSimple}}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{ID: 107, UserID: 7, Status: service.StatusAPIKeyActive})

		h.CodexUsageMe(c)
		resp := parseResp(t, rec)
		require.False(t, resp.Reached)
		require.Equal(t, "0.00", resp.UsagePeriods[0].CurrentUsageAmount.Amount)
		require.Nil(t, resp.UsagePeriods[0].EffectiveUsageLimit)
		require.Contains(t, rec.Body.String(), `"effective_usage_limit":null`)
	})

	t.Run("unrestricted key marked quota_exhausted never leaks owner wallet", func(t *testing.T) {
		userRepo := &codexUsageTestUserRepo{user: &service.User{ID: 7, Status: service.StatusActive, Balance: 4321.54}}
		usageRepo := &codexUsageTestUsageRepo{actualCost: 5}
		apiKeySvc := service.NewAPIKeyService(&codexUsageTestAPIKeyRepo{}, userRepo, nil, nil, nil, nil, &config.Config{})
		h := &GatewayHandler{
			apiKeyService: apiKeySvc,
			usageService:  service.NewUsageService(usageRepo, nil, nil, nil),
			cfg:           &config.Config{RunMode: config.RunModeStandard},
		}

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			ID:     108,
			UserID: 7,
			Status: service.StatusAPIKeyQuotaExhausted,
			User:   userRepo.user,
		})

		h.CodexUsageMe(c)
		resp := parseResp(t, rec)
		require.True(t, resp.Reached)
		require.Nil(t, resp.UsagePeriods[0].EffectiveUsageLimit)
		require.Equal(t, 0, userRepo.calls)
		require.NotContains(t, rec.Body.String(), "4321")
	})
}

func TestCodexUsageMeAndSpendLimitThroughAPIKeyAuthMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fixedNow := time.Date(2026, time.December, 16, 15, 30, 0, 0, time.UTC)
	origNow := codexUsageMeNowFunc
	codexUsageMeNowFunc = func() time.Time { return fixedNow }
	t.Cleanup(func() { codexUsageMeNowFunc = origNow })

	past := fixedNow.Add(-time.Hour)
	subsiteID := int64(42)
	activeGroup := &service.Group{ID: 1, Name: "openai-main", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, Hydrated: true}
	groupID := activeGroup.ID

	userActive := &service.User{ID: 10, Status: service.StatusActive, Balance: 80}
	userZero := &service.User{ID: 11, Status: service.StatusActive, Balance: 0}
	userSubsite := &service.User{ID: 12, Status: service.StatusActive, Balance: 50, SubsiteID: &subsiteID}

	repo := &codexUsageTestAPIKeyRepo{
		keys: map[string]*service.APIKey{
			"codex-active": {
				ID: 1, UserID: userActive.ID, Status: service.StatusAPIKeyActive, GroupID: &groupID, Group: activeGroup, User: userActive,
			},
			"codex-exhausted": {
				ID: 2, UserID: userActive.ID, Status: service.StatusAPIKeyQuotaExhausted, Quota: 20, QuotaUsed: 20, GroupID: &groupID, Group: activeGroup, User: userActive,
			},
			"codex-zero-bal": {
				ID: 3, UserID: userZero.ID, Status: service.StatusAPIKeyActive, GroupID: &groupID, Group: activeGroup, User: userZero,
			},
			"codex-expired": {
				ID: 4, UserID: userActive.ID, Status: service.StatusAPIKeyActive, ExpiresAt: &past, GroupID: &groupID, Group: activeGroup, User: userActive,
			},
			"codex-disabled": {
				ID: 5, UserID: userActive.ID, Status: service.StatusAPIKeyDisabled, GroupID: &groupID, Group: activeGroup, User: userActive,
			},
			"codex-subsite": {
				ID: 6, UserID: userSubsite.ID, Status: service.StatusAPIKeyActive, GroupID: &groupID, Group: activeGroup, User: userSubsite,
			},
		},
	}
	userRepo := &codexUsageTestUserRepo{user: userZero}
	usageRepo := &codexUsageTestUsageRepo{actualCost: 12.34}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	apiKeySvc := service.NewAPIKeyService(repo, userRepo, nil, nil, nil, nil, cfg)
	h := &GatewayHandler{
		apiKeyService: apiKeySvc,
		usageService:  service.NewUsageService(usageRepo, nil, nil, nil),
		cfg:           cfg,
	}

	router := gin.New()
	var lastBizLimited bool
	router.Use(func(c *gin.Context) {
		lastBizLimited = false
		c.Next()
		lastBizLimited = service.HasOpsClientBusinessLimited(c)
	})
	authMW := middleware2.NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg)
	router.GET("/v1/usage/me", gin.HandlerFunc(authMW), h.CodexUsageMe)
	router.GET("/usage/me", gin.HandlerFunc(authMW), h.CodexUsageMe)
	router.POST("/v1/responses", gin.HandlerFunc(authMW), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	// 1. Unauthenticated / invalid key -> 401
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// 2. Disabled key -> 401
	reqDisabled := httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
	reqDisabled.Header.Set("Authorization", "Bearer codex-disabled")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, reqDisabled)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// 3. Expired key -> 403 API_KEY_EXPIRED
	reqExpired := httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
	reqExpired.Header.Set("Authorization", "Bearer codex-expired")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, reqExpired)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Contains(t, rec.Body.String(), "API_KEY_EXPIRED")

	// 4. Quota-exhausted key allowed on BOTH /v1/usage/me and /usage/me, returns reached=true without bumping last_used_at
	for _, p := range []string{"/v1/usage/me", "/usage/me"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("Authorization", "Bearer codex-exhausted")
		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, p)
		var out codexUsageMeResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.True(t, out.Reached, p)
		require.Equal(t, "20.00", out.UsagePeriods[0].CurrentUsageAmount.Amount, p)
		require.Equal(t, "20.00", out.UsagePeriods[0].EffectiveUsageLimit.Amount, p)
	}
	require.Equal(t, 0, repo.touchCount, "polling /v1/usage/me must not bump last_used_at")

	// 5. Active subsite host rejects main-site key with zero-oracle 401 INVALID_API_KEY
	reqCrossTenant := httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
	reqCrossTenant.Header.Set("Authorization", "Bearer codex-active")
	reqCrossTenant = reqCrossTenant.WithContext(service.WithSubsiteTenant(reqCrossTenant.Context(), &service.SubsiteTenant{
		ID:     subsiteID,
		Status: service.StatusActive,
	}))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, reqCrossTenant)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Contains(t, rec.Body.String(), "INVALID_API_KEY")

	// 6. Codex client hitting exhausted API key quota or zero balance on /v1/responses -> 429 usage_limit_reached / spend_limit_reached
	for _, tc := range []struct {
		name   string
		key    string
		ua     string
		orig   string
		expect string
	}{
		{"codex cli quota exhausted", "codex-exhausted", "codex_cli_rs/0.178.0 (Ubuntu 22.4.0; x86_64) xterm", "", "spend_limit_reached"},
		{"codex desktop zero balance", "codex-zero-bal", "Codex Desktop/0.179.0", "codex_chatgpt_desktop", "spend_limit_reached"},
		{"non-codex client quota exhausted keeps legacy", "codex-exhausted", "openai-python/1.50.0", "", "insufficient_quota"},
		{"non-codex client zero balance keeps legacy", "codex-zero-bal", "curl/8.7.1", "", "insufficient_quota"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-6.3-astra"}`))
			req.Header.Set("Authorization", "Bearer "+tc.key)
			req.Header.Set("User-Agent", tc.ua)
			if tc.orig != "" {
				req.Header.Set("originator", tc.orig)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusTooManyRequests, rec.Code)
			var payload struct {
				Error struct {
					Type    string `json:"type"`
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
			require.Equal(t, tc.expect, payload.Error.Code)
			if tc.expect == "spend_limit_reached" {
				require.True(t, lastBizLimited, "middleware spend_limit_reached must mark client business limited for ops SLA hygiene")
				require.Equal(t, "usage_limit_reached", payload.Error.Type)
				require.NotEmpty(t, payload.Error.Message)
				require.NotContains(t, strings.ToLower(payload.Error.Message), "kedaya")
				require.NotContains(t, strings.ToLower(payload.Error.Message), "sub2api")
				require.Empty(t, rec.Header().Get("Retry-After"))
			}
		})
	}
}

func TestHandlerCodexSpendLimit429AndLegacyParity(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, errCase := range []struct {
		name string
		err  error
	}{
		{"ErrAPIKeyQuotaExhausted", service.ErrAPIKeyQuotaExhausted},
		{"ErrInsufficientBalance", service.ErrInsufficientBalance},
		{"ErrBalanceWithholdingFailed", service.ErrBalanceWithholdingFailed},
	} {
		t.Run("codex client receives 429 spend_limit_reached for "+errCase.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("User-Agent", "codex-tui/0.178.0 (Ubuntu 22.4.0; x86_64) xterm-256color")

			h := &OpenAIGatewayHandler{}
			require.True(t, h.handlePreauthorizationError(c, errCase.err, false))
			require.Equal(t, http.StatusTooManyRequests, rec.Code)
			require.Empty(t, rec.Header().Get("Retry-After"))

			var out struct {
				Error struct {
					Type    string `json:"type"`
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			require.Equal(t, "usage_limit_reached", out.Error.Type)
			require.Equal(t, "spend_limit_reached", out.Error.Code)
			require.NotEmpty(t, out.Error.Message)
			require.NotContains(t, strings.ToLower(out.Error.Message), "kedaya")
			require.NotContains(t, strings.ToLower(out.Error.Message), "sub2api")
		})

		t.Run("non-codex client keeps legacy billing error for "+errCase.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header.Set("User-Agent", "openai-node/4.0.0")

			h := &OpenAIGatewayHandler{}
			require.True(t, h.handlePreauthorizationError(c, errCase.err, false))
			require.Equal(t, http.StatusTooManyRequests, rec.Code)
			require.NotContains(t, rec.Body.String(), "spend_limit_reached")
		})
	}

	t.Run("codex client stream started emits response.failed with spend_limit_reached", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("originator", "codex_cli_rs")

		require.True(t, writeCodexSpendLimitError(c, service.ErrInsufficientBalance, true))
		require.Contains(t, rec.Body.String(), `"type":"response.failed"`)
		require.Contains(t, rec.Body.String(), `"code":"spend_limit_reached"`)
	})

	t.Run("retry-after classifier suppresses Retry-After for spend_limit_reached", func(t *testing.T) {
		require.Equal(t, retryAfterNone, classifyGatewayRetryAfter(http.StatusTooManyRequests, "usage_limit_reached", "spend_limit_reached", "limit reached"))
	})
}

func TestResponsesWebSocketHandshakeIncludesCachedModelsETag(t *testing.T) {
	gin.SetMode(gin.TestMode)

	group := &service.Group{
		ID:       301,
		Platform: service.PlatformOpenAI,
		Status:   service.StatusActive,
	}
	groupID := group.ID
	apiKey := &service.APIKey{
		ID:      901,
		UserID:  55,
		Status:  service.StatusAPIKeyActive,
		GroupID: &groupID,
		Group:   group,
	}

	runDial := func(t *testing.T, gwSvc *service.OpenAIGatewayService) http.Header {
		t.Helper()
		h := &OpenAIGatewayHandler{
			gatewayService:      gwSvc,
			billingCacheService: &service.BillingCacheService{},
			apiKeyService:       &service.APIKeyService{},
			concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(nil), SSEPingFormatComment, 0),
			cfg:                 &config.Config{},
		}
		router := gin.New()
		router.GET("/v1/responses", func(c *gin.Context) {
			c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 55, Concurrency: 5})
			h.ResponsesWebSocket(c)
		})
		srv := httptest.NewServer(router)
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/responses"
		conn, resp, err := coderws.Dial(ctx, wsURL, nil)
		require.NoError(t, err)
		require.NotNil(t, resp)
		headers := resp.Header.Clone()
		_ = conn.Close(coderws.StatusNormalClosure, "done")
		return headers
	}

	newTestOpenAIGatewaySvc := func(cfg *config.Config) *service.OpenAIGatewayService {
		return service.NewOpenAIGatewayService(
			nil, nil, nil, nil, nil, nil, nil,
			cfg,
			nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		)
	}

	// 1. Cold cache -> no X-Models-Etag header and zero DB queries.
	coldSvc := newTestOpenAIGatewaySvc(&config.Config{})
	require.Empty(t, runDial(t, coldSvc).Get("X-Models-Etag"))

	// 2. Warm group ETag cache -> 101 handshake attaches exact X-Models-Etag.
	const wantETag = `"sha256-codex-models-etag-301"`
	coldSvc.RememberGroupCodexModelsETag(group, wantETag)
	require.Equal(t, wantETag, runDial(t, coldSvc).Get("X-Models-Etag"))

	// 3. Operator force_remove on x-models-etag suppresses the 101 header.
	blockedCfg := &config.Config{
		Security: config.SecurityConfig{
			ResponseHeaders: config.ResponseHeaderConfig{
				Enabled:     true,
				ForceRemove: []string{"x-models-etag"},
			},
		},
	}
	require.True(t, responseheaders.CompileHeaderFilter(blockedCfg.Security.ResponseHeaders).IsForceRemoved("X-Models-Etag"))
	blockedSvc := newTestOpenAIGatewaySvc(blockedCfg)
	blockedSvc.RememberGroupCodexModelsETag(group, wantETag)
	require.Empty(t, runDial(t, blockedSvc).Get("X-Models-Etag"))
}

func TestCodexSpendLimitOpsClassificationAndNonFlusherStreamSafety(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("spend_limit_reached normalizes to billing_error P3 and local business limit", func(t *testing.T) {
		require.Equal(t, "billing_error", normalizeOpsErrorType("usage_limit_reached", "spend_limit_reached"))
		require.Equal(t, "billing_error", normalizeOpsErrorType("usage_limit_reached", ""))
		require.Equal(t, "P3", classifyOpsSeverity("billing_error", http.StatusTooManyRequests))
		require.True(t, isOpsLocalBusinessLimitError("spend_limit_reached", ""))
		require.True(t, isOpsLocalBusinessLimitError("usage_limit_reached", ""))

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("User-Agent", "codex_cli_rs/0.178.0")

		require.True(t, writeCodexSpendLimitError(c, service.ErrInsufficientBalance, false))
		require.True(t, service.HasOpsClientBusinessLimited(c))

		parsed := parseOpsErrorResponse(rec.Body.Bytes())
		normType := normalizeOpsErrorType(parsed.ErrorType, parsed.Code)
		require.Equal(t, "billing_error", normType)
		_, isBizLimited, _, _ := classifyOpsErrorLog(c, normType, parsed.Message, parsed.Code, http.StatusTooManyRequests)
		require.True(t, isBizLimited)
		require.Equal(t, "P3", classifyOpsSeverity(normType, http.StatusTooManyRequests))

		settingRepo := &codexOpsTestSettingRepo{}
		ops := service.NewOpsService(nil, settingRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		// Default IgnoreInsufficientBalanceErrors=false keeps the row visible.
		require.False(t, shouldSkipOpsErrorLog(context.Background(), ops, parsed.Message, rec.Body.String(), "/v1/responses", false))
		// When IgnoreInsufficientBalanceErrors=true, local spend_limit_reached is skipped while upstream usage_limit_reached is preserved.
		_, err := ops.UpdateOpsAdvancedSettings(context.Background(), &service.OpsAdvancedSettings{
			IgnoreInsufficientBalanceErrors: true,
			AutoRefreshIntervalSec:          30,
			DataRetention: service.OpsDataRetentionSettings{
				ErrorLogRetentionDays:      7,
				MinuteMetricsRetentionDays: 30,
				HourlyMetricsRetentionDays: 30,
			},
		})
		require.NoError(t, err)
		require.True(t, shouldSkipOpsErrorLog(context.Background(), ops, parsed.Message, rec.Body.String(), "/v1/responses", false))
		require.False(t, shouldSkipOpsErrorLog(context.Background(), ops, "The usage limit has been reached", `{"error":{"type":"usage_limit_reached","code":"rate_limit_exceeded"}}`, "/v1/responses", true))
	})

	t.Run("streamStarted on non-responses endpoint emits single SSE error frame without JSON fallthrough", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Request.Header.Set("originator", "codex_cli_rs")

		require.True(t, writeCodexSpendLimitError(c, service.ErrAPIKeyQuotaExhausted, true))
		require.True(t, service.HasOpsClientBusinessLimited(c))
		body := rec.Body.String()
		require.True(t, strings.HasPrefix(body, "event: error\ndata: "), body)
		require.True(t, strings.HasSuffix(body, "\n\n"), body)
		require.Contains(t, body, `"code":"spend_limit_reached"`)
		require.Equal(t, 1, strings.Count(body, `"spend_limit_reached"`))
	})
}

func TestCodexUsageMeFailClosedOnNilWallet(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origNow := codexUsageMeNowFunc
	codexUsageMeNowFunc = func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { codexUsageMeNowFunc = origNow })

	// UserService returns (nil, nil) -> must fail closed (500, never 200 reached=false).
	userRepo := &codexUsageTestUserRepo{user: nil}
	h := &GatewayHandler{
		userService:  service.NewUserService(userRepo, nil, nil, nil),
		usageService: service.NewUsageService(&codexUsageTestUsageRepo{actualCost: 5.0}, nil, nil, nil),
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/usage/me", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:     501,
		UserID: 99,
		Status: service.StatusAPIKeyActive,
	})
	h.CodexUsageMe(c)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.NotContains(t, rec.Body.String(), `"reached":false`)
}

type codexOpsTestSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *codexOpsTestSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *codexOpsTestSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *codexOpsTestSettingRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}
