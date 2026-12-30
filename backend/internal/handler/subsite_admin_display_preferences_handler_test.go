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

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type displayPrefsHandlerRepoStub struct {
	service.SubsiteRepository
	subsite    *service.Subsite
	distGroups []service.SubsiteDistributableGroup
	audits     []service.SubsiteAuditLog
}

func (r *displayPrefsHandlerRepoStub) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if r.subsite == nil || r.subsite.ID != id {
		return nil, service.ErrSubsiteNotFound
	}
	cp := *r.subsite
	cp.APIKeyPlatformOrder = append([]string(nil), r.subsite.APIKeyPlatformOrder...)
	cp.ChannelStatusGroupOrder = append([]int64(nil), r.subsite.ChannelStatusGroupOrder...)
	return &cp, nil
}

func (r *displayPrefsHandlerRepoStub) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *displayPrefsHandlerRepoStub) GetUserAllowedGroupIDs(_ context.Context, _ int64) ([]int64, error) {
	return nil, nil
}

func (r *displayPrefsHandlerRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *displayPrefsHandlerRepoStub) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *displayPrefsHandlerRepoStub) UpdateSubsiteDisplayPreferences(_ context.Context, id int64, input service.SubsiteDisplayPreferencesUpdateInput) (*service.Subsite, error) {
	if r.subsite == nil || r.subsite.ID != id {
		return nil, service.ErrSubsiteNotFound
	}
	if input.APIKeyPlatformOrder != nil {
		r.subsite.APIKeyPlatformOrder = append([]string(nil), (*input.APIKeyPlatformOrder)...)
	}
	if input.ChannelStatusGroupOrder != nil {
		r.subsite.ChannelStatusGroupOrder = append([]int64(nil), (*input.ChannelStatusGroupOrder)...)
	}
	if input.DefaultSmartRoutingEnabled != nil {
		r.subsite.DefaultSmartRoutingEnabled = *input.DefaultSmartRoutingEnabled
	}
	return r.GetSubsiteByID(context.Background(), id)
}

func (r *displayPrefsHandlerRepoStub) CreateAuditLog(_ context.Context, log *service.SubsiteAuditLog) error {
	if log != nil {
		r.audits = append(r.audits, *log)
	}
	return nil
}

type displayPrefsSelfGroupRepoStub struct {
	service.GroupRepository
	groups []service.Group
}

func (r *displayPrefsSelfGroupRepoStub) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _ string) ([]service.Group, *pagination.PaginationResult, error) {
	var out []service.Group
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID {
			out = append(out, g)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func (r *displayPrefsSelfGroupRepoStub) ListAllSelfOperated(_ context.Context, _ *int64, _ pagination.PaginationParams, _, _, _ string) ([]service.Group, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *displayPrefsSelfGroupRepoStub) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*service.Group, error) {
	for _, g := range r.groups {
		if g.ID == id && g.SubsiteID != nil && *g.SubsiteID == subsiteID {
			cp := g
			return &cp, nil
		}
	}
	return nil, service.ErrGroupNotFound
}

func (r *displayPrefsSelfGroupRepoStub) ListSelfOperatedActiveBySubsite(_ context.Context, subsiteID int64) ([]service.Group, error) {
	var out []service.Group
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID && g.Status == service.StatusActive {
			out = append(out, g)
		}
	}
	return out, nil
}

func TestSubsiteAdminHandler_DisplayPreferencesEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subID := int64(66)
	sub := &service.Subsite{
		ID:          subID,
		OwnerUserID: 660,
		Status:      service.SubsiteStatusActive,
		SiteName:    "Site66",
	}
	repo := &displayPrefsHandlerRepoStub{
		subsite: sub,
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 11, Name: "Claude", Platform: service.PlatformAnthropic, Status: service.StatusActive, SubsiteDistributable: true},
			{ID: 12, Name: "OpenAI", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubsiteDistributable: true},
		},
	}
	groupRepo := &displayPrefsSelfGroupRepoStub{
		groups: []service.Group{
			{ID: 301, Name: "Self-CN", Platform: service.PlatformDeepseek, Status: service.StatusActive, SubsiteID: &subID},
		},
	}
	subSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(nil, groupRepo, nil)
	h := NewSubsiteAdminHandler(consoleSvc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: sub.OwnerUserID})
		c.Set(middleware.ContextKeySubsiteOwnerSubsite, repo.subsite)
		c.Next()
	})
	r.GET("/api/v1/subsite-admin/display-preferences", h.GetDisplayPreferences)
	r.PUT("/api/v1/subsite-admin/display-preferences", h.UpdateDisplayPreferences)

	// 1. Default GET returns non-nil empty arrays and default_smart_routing_enabled=false.
	wGet := httptest.NewRecorder()
	r.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/display-preferences", nil))
	require.Equal(t, http.StatusOK, wGet.Code, wGet.Body.String())
	require.Contains(t, wGet.Body.String(), `"api_key_platform_order":[]`)
	require.Contains(t, wGet.Body.String(), `"channel_status_group_order":[]`)
	require.Contains(t, wGet.Body.String(), `"default_smart_routing_enabled":false`)

	// 2. Full PUT with hosted + self-operated groups persists and records audit log.
	body := `{"api_key_platform_order":["cn","openai","anthropic","other"],"channel_status_group_order":[301,12,11],"default_smart_routing_enabled":true}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/display-preferences", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	wPut := httptest.NewRecorder()
	r.ServeHTTP(wPut, req)
	require.Equal(t, http.StatusOK, wPut.Code, wPut.Body.String())
	require.Contains(t, wPut.Body.String(), `"api_key_platform_order":["cn","openai","anthropic","other"]`)
	require.Contains(t, wPut.Body.String(), `"channel_status_group_order":[301,12,11]`)
	require.Contains(t, wPut.Body.String(), `"default_smart_routing_enabled":true`)
	require.Len(t, repo.audits, 1)
	require.Equal(t, "subsite.display_preferences.update", repo.audits[0].Action)

	// 3. Partial PUT updates only default_smart_routing_enabled while preserving arrays.
	reqPartial := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/display-preferences", bytes.NewBufferString(`{"default_smart_routing_enabled":false}`))
	reqPartial.Header.Set("Content-Type", "application/json")
	wPartial := httptest.NewRecorder()
	r.ServeHTTP(wPartial, reqPartial)
	require.Equal(t, http.StatusOK, wPartial.Code, wPartial.Body.String())
	require.Contains(t, wPartial.Body.String(), `"api_key_platform_order":["cn","openai","anthropic","other"]`)
	require.Contains(t, wPartial.Body.String(), `"channel_status_group_order":[301,12,11]`)
	require.Contains(t, wPartial.Body.String(), `"default_smart_routing_enabled":false`)

	// 4. Resetting arrays to [] clears custom ordering.
	reqReset := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/display-preferences", bytes.NewBufferString(`{"api_key_platform_order":[],"channel_status_group_order":[]}`))
	reqReset.Header.Set("Content-Type", "application/json")
	wReset := httptest.NewRecorder()
	r.ServeHTTP(wReset, reqReset)
	require.Equal(t, http.StatusOK, wReset.Code, wReset.Body.String())
	require.Contains(t, wReset.Body.String(), `"api_key_platform_order":[]`)
	require.Contains(t, wReset.Body.String(), `"channel_status_group_order":[]`)

	// 5. Invalid platform key rejected with 400 INVALID_API_KEY_PLATFORM_ORDER.
	reqBadPlat := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/display-preferences", bytes.NewBufferString(`{"api_key_platform_order":["openai","bogus"]}`))
	reqBadPlat.Header.Set("Content-Type", "application/json")
	wBadPlat := httptest.NewRecorder()
	r.ServeHTTP(wBadPlat, reqBadPlat)
	require.Equal(t, http.StatusBadRequest, wBadPlat.Code)
	require.Contains(t, wBadPlat.Body.String(), "INVALID_API_KEY_PLATFORM_ORDER")

	// 6. Duplicate/invalid channel_status_group_order rejected with 400 INVALID_CHANNEL_STATUS_GROUP_ORDER.
	reqBadGrp := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/display-preferences", bytes.NewBufferString(`{"channel_status_group_order":[11,11]}`))
	reqBadGrp.Header.Set("Content-Type", "application/json")
	wBadGrp := httptest.NewRecorder()
	r.ServeHTTP(wBadGrp, reqBadGrp)
	require.Equal(t, http.StatusBadRequest, wBadGrp.Code)
	require.Contains(t, wBadGrp.Body.String(), "INVALID_CHANNEL_STATUS_GROUP_ORDER")

	// 7. Unauthorized group_id rejected with 403 SUBSITE_GROUP_NOT_DISTRIBUTABLE.
	reqUnauthGrp := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/display-preferences", bytes.NewBufferString(`{"channel_status_group_order":[9999]}`))
	reqUnauthGrp.Header.Set("Content-Type", "application/json")
	wUnauthGrp := httptest.NewRecorder()
	r.ServeHTTP(wUnauthGrp, reqUnauthGrp)
	require.Equal(t, http.StatusForbidden, wUnauthGrp.Code)
	require.Contains(t, wUnauthGrp.Body.String(), "SUBSITE_GROUP_NOT_DISTRIBUTABLE")
}

type versionedPublicSettingRepoStub struct {
	settingHandlerPublicRepoStub
	version uint64
}

func (s *versionedPublicSettingRepoStub) CacheVersion() uint64 {
	return s.version
}

func TestSettingHandler_GetPublicSettings_DisplayPreferencesZeroTraceAndCacheInvalidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &versionedPublicSettingRepoStub{
		settingHandlerPublicRepoStub: settingHandlerPublicRepoStub{
			values: map[string]string{
				service.SettingKeySiteName: "Main Brand",
			},
		},
		version: 1,
	}
	settingSvc := service.NewSettingService(repo, &config.Config{})
	h := NewSettingHandler(settingSvc, "2.5.59")
	h.publicCacheTTL = time.Minute

	// 1. Main site: default_smart_routing_enabled=false, api_key_platform_order omitted.
	recMain := httptest.NewRecorder()
	cMain, _ := gin.CreateTestContext(recMain)
	cMain.Request = httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	h.GetPublicSettings(cMain)
	require.Equal(t, http.StatusOK, recMain.Code)
	require.Contains(t, recMain.Body.String(), `"default_smart_routing_enabled":false`)
	require.NotContains(t, recMain.Body.String(), `"api_key_platform_order"`)

	// 2. Active subsite v1 snapshot: custom platform order + smart routing OFF, zero subsite_* leaks.
	tenantV1 := &service.SubsiteTenant{
		ID:                         88,
		Status:                     service.SubsiteStatusActive,
		Domain:                     "studio88.example.net",
		DomainStatus:               service.SubsiteDomainStatusActive,
		SiteName:                   "Studio 88",
		APIKeyPlatformOrder:        []string{"openai", "cn", "anthropic", "other"},
		DefaultSmartRoutingEnabled: false,
	}
	recSub1 := httptest.NewRecorder()
	cSub1, _ := gin.CreateTestContext(recSub1)
	reqSub1 := httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	cSub1.Request = reqSub1.WithContext(service.WithSubsiteTenant(reqSub1.Context(), tenantV1))
	h.GetPublicSettings(cSub1)
	require.Equal(t, http.StatusOK, recSub1.Code)
	assertZeroTraceWhiteLabelBody(t, "/api/v1/settings/public (subsite v1)", recSub1.Body.String())
	require.Contains(t, recSub1.Body.String(), `"api_key_platform_order":["openai","cn","anthropic","other"]`)
	require.Contains(t, recSub1.Body.String(), `"default_smart_routing_enabled":false`)

	// 3. Updated display preferences immediately miss old snapshot cache without waiting for TTL.
	tenantV2 := *tenantV1
	tenantV2.APIKeyPlatformOrder = []string{"cn", "anthropic", "openai", "other"}
	tenantV2.DefaultSmartRoutingEnabled = true
	recSub2 := httptest.NewRecorder()
	cSub2, _ := gin.CreateTestContext(recSub2)
	reqSub2 := httptest.NewRequest(http.MethodGet, "/api/v1/settings/public", nil)
	cSub2.Request = reqSub2.WithContext(service.WithSubsiteTenant(reqSub2.Context(), &tenantV2))
	h.GetPublicSettings(cSub2)
	require.Equal(t, http.StatusOK, recSub2.Code)
	assertZeroTraceWhiteLabelBody(t, "/api/v1/settings/public (subsite v2)", recSub2.Body.String())
	require.Contains(t, recSub2.Body.String(), `"api_key_platform_order":["cn","anthropic","openai","other"]`)
	require.Contains(t, recSub2.Body.String(), `"default_smart_routing_enabled":true`)
}

type stubChannelMonitorV2RepoForOrder struct {
	service.ChannelMonitorV2Repository
	cfg   service.ChannelMonitorV2Config
	items []service.ChannelMonitorV2MatrixRow
}

func (r *stubChannelMonitorV2RepoForOrder) GetConfig(_ context.Context) (*service.ChannelMonitorV2Config, error) {
	cp := r.cfg
	return &cp, nil
}

func (r *stubChannelMonitorV2RepoForOrder) GetMatrix(_ context.Context, _ service.ChannelMonitorV2Filter, _ service.ChannelMonitorV2Config, groupBy service.ChannelMonitorV2GroupBy, _ bool) (*service.ChannelMonitorV2Matrix, error) {
	out := make([]service.ChannelMonitorV2MatrixRow, len(r.items))
	copy(out, r.items)
	return &service.ChannelMonitorV2Matrix{
		GroupBy: groupBy,
		Items:   out,
	}, nil
}

type perUserGroupAuthorizerStub struct {
	byUser map[int64][]service.Group
}

func (s *perUserGroupAuthorizerStub) GetAvailableGroups(_ context.Context, userID int64) ([]service.Group, error) {
	return append([]service.Group(nil), s.byUser[userID]...), nil
}

func TestChannelMonitorV2Handler_Matrix_TenantIsolatedDisplayOrderAndZeroTrace(t *testing.T) {
	gin.SetMode(gin.TestMode)

	g10, g20, g30 := int64(10), int64(20), int64(30)
	monitorRepo := &stubChannelMonitorV2RepoForOrder{
		cfg: service.ChannelMonitorV2Config{
			Version:                1,
			Enabled:                true,
			RefreshIntervalSeconds: 60,
			Platforms: []service.ChannelMonitorV2PlatformConfig{
				{Platform: service.PlatformAnthropic, Enabled: true},
				{Platform: service.PlatformOpenAI, Enabled: true},
				{Platform: service.PlatformDeepseek, Enabled: true},
			},
			GroupIDs: []int64{10, 20, 30},
		},
		items: []service.ChannelMonitorV2MatrixRow{
			{Platform: service.PlatformAnthropic, GroupID: &g10, GroupName: "Raw-10"},
			{Platform: service.PlatformOpenAI, GroupID: &g20, GroupName: "Raw-20"},
			{Platform: service.PlatformDeepseek, GroupID: &g30, GroupName: "Raw-30"},
		},
	}
	v2Svc := service.NewChannelMonitorV2Service(monitorRepo)

	authorizer := &perUserGroupAuthorizerStub{
		byUser: map[int64][]service.Group{
			// Main-site user: default group order 10, 20, 30.
			1001: {
				{ID: 10, Name: "Main-10", Platform: service.PlatformAnthropic, SortOrder: 0},
				{ID: 20, Name: "Main-20", Platform: service.PlatformOpenAI, SortOrder: 10},
				{ID: 30, Name: "Main-30", Platform: service.PlatformDeepseek, SortOrder: 20},
			},
			// Subsite A user: available groups sorted by subsite_group_configs.sort_order (10, 20, 30); custom channel order overrides to [30, 10].
			2001: {
				{ID: 10, Name: "Alpha-Claude", Platform: service.PlatformAnthropic, SortOrder: 0},
				{ID: 20, Name: "Alpha-GPT", Platform: service.PlatformOpenAI, SortOrder: 10},
				{ID: 30, Name: "Alpha-CN", Platform: service.PlatformDeepseek, SortOrder: 20},
			},
			// Subsite B user: empty channel_status_group_order -> follows subsite_group_configs.sort_order [20, 30, 10].
			3001: {
				{ID: 20, Name: "Beta-GPT", Platform: service.PlatformOpenAI, SortOrder: 0},
				{ID: 30, Name: "Beta-CN", Platform: service.PlatformDeepseek, SortOrder: 10},
				{ID: 10, Name: "Beta-Claude", Platform: service.PlatformAnthropic, SortOrder: 20},
			},
		},
	}

	h := &ChannelMonitorV2Handler{
		service:       v2Svc,
		apiKeyService: authorizer,
	}

	callMatrix := func(userID int64, tenant *service.SubsiteTenant, admin bool) (*httptest.ResponseRecorder, []service.ChannelMonitorV2MatrixRow) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitor-v2/matrix?range=90m&group_by=platform_group", nil)
		if tenant != nil {
			req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
		}
		c.Request = req
		if admin {
			c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
			h.AdminMatrix(c)
		} else {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
			h.Matrix(c)
		}
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp struct {
			Data service.ChannelMonitorV2Matrix `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		return w, resp.Data.Items
	}

	// 1. Subsite A: custom channel_status_group_order [30, 10] (with unauthorized 999 ignored) -> [30, 10, 20].
	tenantA := &service.SubsiteTenant{
		ID:                      101,
		Status:                  service.SubsiteStatusActive,
		Domain:                  "alpha.example.net",
		DomainStatus:            service.SubsiteDomainStatusActive,
		SiteName:                "Alpha",
		ChannelStatusGroupOrder: []int64{30, 999, 10},
	}
	wA, itemsA := callMatrix(2001, tenantA, false)
	assertZeroTraceWhiteLabelBody(t, "/api/v1/channel-monitor-v2/matrix (subsite A)", wA.Body.String())
	require.Len(t, itemsA, 3)
	require.Equal(t, []int64{30, 10, 20}, []int64{*itemsA[0].GroupID, *itemsA[1].GroupID, *itemsA[2].GroupID})
	require.Equal(t, []string{"Alpha-CN", "Alpha-Claude", "Alpha-GPT"}, []string{itemsA[0].GroupName, itemsA[1].GroupName, itemsA[2].GroupName})
	require.Equal(t, 0, *itemsA[0].DisplayOrder)
	require.Equal(t, 1, *itemsA[1].DisplayOrder)
	require.Equal(t, 2, *itemsA[2].DisplayOrder)

	// 2. Subsite B: empty channel_status_group_order -> follows GetAvailableGroups order [20, 30, 10], zero leak from Subsite A.
	tenantB := &service.SubsiteTenant{
		ID:           102,
		Status:       service.SubsiteStatusActive,
		Domain:       "beta.example.net",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Beta",
	}
	wB, itemsB := callMatrix(3001, tenantB, false)
	assertZeroTraceWhiteLabelBody(t, "/api/v1/channel-monitor-v2/matrix (subsite B)", wB.Body.String())
	require.Len(t, itemsB, 3)
	require.Equal(t, []int64{20, 30, 10}, []int64{*itemsB[0].GroupID, *itemsB[1].GroupID, *itemsB[2].GroupID})
	require.Equal(t, []string{"Beta-GPT", "Beta-CN", "Beta-Claude"}, []string{itemsB[0].GroupName, itemsB[1].GroupName, itemsB[2].GroupName})
	require.Equal(t, 0, *itemsB[0].DisplayOrder)
	require.Equal(t, 1, *itemsB[1].DisplayOrder)
	require.Equal(t, 2, *itemsB[2].DisplayOrder)

	// 3. Main site: follows main-site GetAvailableGroups order [10, 20, 30], zero leak from subsites.
	_, itemsMain := callMatrix(1001, nil, false)
	require.Len(t, itemsMain, 3)
	require.Equal(t, []int64{10, 20, 30}, []int64{*itemsMain[0].GroupID, *itemsMain[1].GroupID, *itemsMain[2].GroupID})
	require.Equal(t, 0, *itemsMain[0].DisplayOrder)
	require.Equal(t, 1, *itemsMain[1].DisplayOrder)
	require.Equal(t, 2, *itemsMain[2].DisplayOrder)

	// 4. Admin matrix remains unoverlaid (DisplayOrder nil, raw names intact).
	_, itemsAdmin := callMatrix(1, nil, true)
	require.Len(t, itemsAdmin, 3)
	for _, row := range itemsAdmin {
		require.Nil(t, row.DisplayOrder)
	}
	// Verify repo's underlying slice was never mutated in place.
	require.Equal(t, "Raw-10", monitorRepo.items[0].GroupName)
	require.Nil(t, monitorRepo.items[0].DisplayOrder)
}
