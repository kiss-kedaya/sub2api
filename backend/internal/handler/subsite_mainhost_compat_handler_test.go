//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type mainHostHandlerSubsiteRepo struct {
	stubHandlerSubsiteRepo
	userSubsite    map[int64]*int64
	primaryDomains map[int64]string
}

func (r *mainHostHandlerSubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if sid, ok := r.userSubsite[userID]; ok && sid != nil {
		cp := *sid
		return &cp, nil
	}
	return nil, nil
}

func (r *mainHostHandlerSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	if dom, ok := r.primaryDomains[subsiteID]; ok && dom != "" {
		return dom, nil
	}
	return "", service.ErrSubsiteDomainNotFound
}

func (r *mainHostHandlerSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *mainHostHandlerSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *mainHostHandlerSubsiteRepo) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return nil, nil
}

func TestAuthMe_TenantProfileContractHeadersAndInvalidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subID := int64(7)
	invEnabled := true
	subRepo := &mainHostHandlerSubsiteRepo{
		stubHandlerSubsiteRepo: stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				subID: {
					ID:                         subID,
					OwnerUserID:                8299,
					Status:                     service.SubsiteStatusActive,
					SiteName:                   "Zhenghui Cloud",
					SiteSubtitle:               "Fast AI Relay",
					LogoURL:                    "https://cdn.partner.test/logo.png",
					ContactURL:                 "https://t.me/partner_support",
					FooterText:                 "© 2026 Zhenghui",
					ModelPlazaDescription:      "Subsite plaza notes",
					RebateMode:                 service.SubsiteRebateModeHybrid,
					InviteRebateEnabled:        &invEnabled,
					UsageRankingPublicEnabled:  true,
					APIKeyPlatformOrder:        []string{"openai", "anthropic", "cn", "other"},
					DefaultSmartRoutingEnabled: true,
				},
			},
		},
		userSubsite:    map[int64]*int64{32: &subID},
		primaryDomains: map[int64]string{subID: "sub7.example.test"},
	}
	subSvc := service.NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	settingSvc := service.NewSettingService(&stubHandlerSettingRepo{
		values: map[string]string{
			service.SettingKeyFrontendURL:      "https://main.example.test",
			service.SettingKeyAPIBaseURL:       "https://api.main.example.test",
			service.SettingKeyAffiliateEnabled: "true",
		},
	}, &config.Config{Server: config.ServerConfig{FrontendURL: "https://main.example.test"}})

	userRepo := &userHandlerRepoStub{
		user: &service.User{
			ID:        32,
			Email:     "subuser@example.com",
			Username:  "subuser",
			Role:      service.RoleUser,
			Status:    service.StatusActive,
			SubsiteID: &subID,
		},
	}

	h := &AuthHandler{
		cfg:         &config.Config{Server: config.ServerConfig{FrontendURL: "https://main.example.test"}},
		userService: service.NewUserService(userRepo, nil, nil, nil),
		settingSvc:  settingSvc,
	}
	h.SetSubsiteServices(subSvc, nil)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	h.currentUserCache.now = func() time.Time { return now }

	// 1. Main host + subsite user: sets Cache-Control: private, no-store & Vary: Host, Authorization
	//    and returns exact locked tenant_profile contract.
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	c1.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 32, SubsiteID: &subID})
	h.GetCurrentUser(c1)

	require.Equal(t, http.StatusOK, w1.Code)
	require.Equal(t, "private, no-store", w1.Header().Get("Cache-Control"))
	require.Equal(t, "Host, Authorization", w1.Header().Get("Vary"))

	var resp1 struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w1.Body.Bytes(), &resp1))
	require.Equal(t, true, resp1.Data["tenant_isolated"])
	_, hasSubsiteID := resp1.Data["subsite_id"]
	require.False(t, hasSubsiteID)

	tp, ok := resp1.Data["tenant_profile"].(map[string]any)
	require.True(t, ok, "main-host subsite user must receive tenant_profile")
	require.Equal(t, "Zhenghui Cloud", tp["site_name"])
	require.Equal(t, "Fast AI Relay", tp["site_subtitle"])
	require.Equal(t, "https://cdn.partner.test/logo.png", tp["site_logo"])
	require.Equal(t, "https://t.me/partner_support", tp["contact_url"])
	require.Equal(t, "© 2026 Zhenghui", tp["footer_text"])
	require.Equal(t, true, tp["affiliate_enabled"])
	require.Equal(t, true, tp["usage_user_ranking_enabled"])
	require.Equal(t, true, tp["tenant_active"])
	require.Equal(t, "Subsite plaza notes", tp["model_plaza_description"])
	require.Equal(t, []any{"openai", "anthropic", "cn", "other"}, tp["api_key_platform_order"])
	require.Equal(t, true, tp["default_smart_routing_enabled"])
	rev1, ok := tp["profile_revision"].(string)
	require.True(t, ok && len(rev1) == 16)

	// 2. Active subsite host (isolatedHost == true) on immediate cache hit MUST OMIT tenant_profile!
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req2 = req2.WithContext(service.WithSubsiteTenant(req2.Context(), &service.SubsiteTenant{
		ID: subID, Status: service.SubsiteStatusActive, Domain: "sub7.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}))
	c2.Request = req2
	c2.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 32, SubsiteID: &subID})
	h.GetCurrentUser(c2)

	require.Equal(t, http.StatusOK, w2.Code)
	require.Equal(t, "private, no-store", w2.Header().Get("Cache-Control"))
	require.Equal(t, "Host, Authorization", w2.Header().Get("Vary"))
	var resp2 struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &resp2))
	_, hasTenantProfileOnSubsiteHost := resp2.Data["tenant_profile"]
	require.False(t, hasTenantProfileOnSubsiteHost, "CRITICAL white-label invariant: active subsite host MUST omit tenant_profile")

	// 3. Subsite cache invalidation clears authCurrentUserCache via OnInvalidate + reflects updated logo sanitization / suspended state.
	callsBeforeInvalidation := userRepo.getByIDCalls
	subRepo.subsites[subID].Status = service.SubsiteStatusSuspended
	subRepo.subsites[subID].LogoURL = "https://main.example.test/leaked-logo.png"
	subSvc.InvalidateCaches(context.Background())

	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	c3.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	c3.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 32, SubsiteID: &subID})
	h.GetCurrentUser(c3)

	require.Greater(t, userRepo.getByIDCalls, callsBeforeInvalidation, "subsiteService.InvalidateCaches must evict authCurrentUserCache")
	var resp3 struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w3.Body.Bytes(), &resp3))
	tp3, ok := resp3.Data["tenant_profile"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, false, tp3["tenant_active"])
	require.Equal(t, false, tp3["affiliate_enabled"])
	require.Equal(t, false, tp3["usage_user_ranking_enabled"])
	require.Equal(t, "", tp3["site_logo"], "main-site logo URL must be stripped")
	require.NotEqual(t, rev1, tp3["profile_revision"])

	// 4. profile_revision uses structured JSON encoding and never collides on "|" boundaries.
	revA := computeCurrentUserTenantProfileRevision(subID, service.SubsiteStatusActive, &CurrentUserTenantProfile{
		SiteName:     "Alpha|Beta",
		SiteSubtitle: "Gamma",
		TenantActive: true,
	})
	revB := computeCurrentUserTenantProfileRevision(subID, service.SubsiteStatusActive, &CurrentUserTenantProfile{
		SiteName:     "Alpha",
		SiteSubtitle: "Beta|Gamma",
		TenantActive: true,
	})
	require.NotEmpty(t, revA)
	require.NotEqual(t, revA, revB)

	// 5. Display preferences participate in profile_revision so main-host overlay refreshes.
	revPrefsA := computeCurrentUserTenantProfileRevision(subID, service.SubsiteStatusActive, &CurrentUserTenantProfile{
		APIKeyPlatformOrder:        []string{"openai", "anthropic"},
		DefaultSmartRoutingEnabled: true,
	})
	revPrefsB := computeCurrentUserTenantProfileRevision(subID, service.SubsiteStatusActive, &CurrentUserTenantProfile{
		APIKeyPlatformOrder:        []string{"anthropic", "openai"},
		DefaultSmartRoutingEnabled: true,
	})
	revPrefsC := computeCurrentUserTenantProfileRevision(subID, service.SubsiteStatusActive, &CurrentUserTenantProfile{
		APIKeyPlatformOrder:        []string{"openai", "anthropic"},
		DefaultSmartRoutingEnabled: false,
	})
	require.NotEqual(t, revPrefsA, revPrefsB)
	require.NotEqual(t, revPrefsA, revPrefsC)
}

func TestMainHostCompat_PageSubsiteAppWeChatRedeemAndChannelMonitorV2(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(7)

	// 1. PageHandler returns 404 on main host when AuthSubject.SubsiteID > 0.
	dataDir := t.TempDir()
	pagesDir := filepath.Join(dataDir, "pages")
	require.NoError(t, os.MkdirAll(pagesDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(pagesDir, "guide.md"), []byte("# Main Guide"), 0o600))
	pageSettings := service.NewSettingService(&passkeySwitchSettingRepo{
		values: map[string]string{
			service.SettingKeyCustomMenuItems: `[{"page_slug":"guide","url":"md:guide","visibility":"user"}]`,
		},
	}, &config.Config{})
	pageH := NewPageHandler(dataDir, pageSettings)
	wPage := httptest.NewRecorder()
	cPage, _ := gin.CreateTestContext(wPage)
	cPage.Request = httptest.NewRequest(http.MethodGet, "/api/v1/pages/guide", nil)
	cPage.Params = gin.Params{{Key: "slug", Value: "guide"}}
	cPage.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 50, SubsiteID: &subID})
	pageH.GetPageContent(cPage)
	require.Equal(t, http.StatusNotFound, wPage.Code)

	// 2. SubsiteHandler.GetMyApplication / SubmitMyApplication return 404 on main host for user.SubsiteID > 0.
	subH := NewSubsiteHandler(nil, &config.Config{})
	for _, call := range []func(*gin.Context){subH.GetMyApplication, subH.SubmitMyApplication} {
		wSub := httptest.NewRecorder()
		cSub, _ := gin.CreateTestContext(wSub)
		cSub.Request = httptest.NewRequest(http.MethodGet, "/api/v1/user/subsite-application", nil)
		cSub.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 50, SubsiteID: &subID})
		call(cSub)
		require.Equal(t, http.StatusNotFound, wSub.Code)
	}

	// 3. WeChat OAuth user-context matching allows user.SubsiteID > 0 on main host, keeps active subsite host strict.
	mainCtx := context.Background()
	sub7Ctx := service.WithSubsiteTenant(mainCtx, &service.SubsiteTenant{ID: 7, Status: service.SubsiteStatusActive, Domain: "sub7.example.test", DomainStatus: service.SubsiteDomainStatusActive})
	otherSub := int64(8)
	require.True(t, serviceUserMatchesSubsiteContext(mainCtx, &service.User{ID: 1, SubsiteID: &subID}))
	require.True(t, serviceUserMatchesSubsiteContext(sub7Ctx, &service.User{ID: 1, SubsiteID: &subID}))
	require.False(t, serviceUserMatchesSubsiteContext(sub7Ctx, &service.User{ID: 1, SubsiteID: &otherSub}))
	require.False(t, serviceUserMatchesSubsiteContext(sub7Ctx, &service.User{ID: 1, SubsiteID: nil}))

	// 4. RedeemHandler isSubsiteRedeemScope rejects raw ?type=subsite_bonus for subsite user on main host.
	wRed := httptest.NewRecorder()
	cRed, _ := gin.CreateTestContext(wRed)
	cRed.Request = httptest.NewRequest(http.MethodGet, "/api/v1/redeem/history?type=subsite_bonus", nil)
	cRed.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 50, SubsiteID: &subID})
	_, valid := parseRedeemHistoryTypeQuery(cRed)
	require.False(t, valid)
	require.True(t, isSubsiteRedeemScope(cRed))

	// 5. ChannelMonitorV2Handler populates filter.SubsiteID from AuthSubject.SubsiteID on main host.
	cmH := &ChannelMonitorV2Handler{
		apiKeyService: channelMonitorV2StubAuthorizer{},
	}
	wCM := httptest.NewRecorder()
	cCM, _ := gin.CreateTestContext(wCM)
	cCM.Request = httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitor-v2/snapshot", nil)
	cCM.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 50, SubsiteID: &subID})
	var filter service.ChannelMonitorV2Filter
	_, ok := cmH.scopeFilterWithDisplayNames(cCM, &filter, false)
	require.True(t, ok)
	require.NotNil(t, filter.SubsiteID)
	require.Equal(t, subID, *filter.SubsiteID)
}

type channelMonitorV2StubAuthorizer struct{}

func (channelMonitorV2StubAuthorizer) GetAvailableGroups(_ context.Context, _ int64) ([]service.Group, error) {
	return []service.Group{{ID: 1, Name: "Alpha"}}, nil
}
