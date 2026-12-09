//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// 1. H-1: Channel Monitor V1 DisplayName spoofing IDOR blocked & legitimate DisplayName overlaid.
func TestSubsiteSecurity_H1_ChannelMonitorV1BlocksDisplayNameSpoofingIDOR(t *testing.T) {
	gin.SetMode(gin.TestMode)
	monitors := []*service.ChannelMonitor{
		{ID: 1, Name: "public-monitor", Provider: service.MonitorProviderOpenAI, PrimaryModel: "gpt-5", GroupName: "public-group", Enabled: true},
		{ID: 2, Name: "vip-monitor", Provider: service.MonitorProviderOpenAI, PrimaryModel: "gpt-5", GroupName: "vip-exclusive", Enabled: true},
	}

	// Attacker subsite owner renamed allowed "public-group" with DisplayName="vip-exclusive"!
	// OverlaySubsiteGroupForUser sets Name="vip-exclusive", OriginalName="public-group".
	authorizer := &channelMonitorV2GroupAuthorizerStub{
		groups: []service.Group{
			{ID: 10, Name: "vip-exclusive", OriginalName: "public-group"},
		},
	}
	h := newTestChannelMonitorUserHandler(monitors, authorizer)

	// List MUST return ONLY monitor 1 (authorized by OriginalName="public-group"),
	// overlaid with DisplayName="vip-exclusive", and MUST NOT include monitor 2!
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitors", nil)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
	c.Set(string(middleware.ContextKeyUserRole), "user")
	h.List(c)
	require.Equal(t, http.StatusOK, rec.Code)

	var listResp struct {
		Data struct {
			Items []struct {
				ID        int64  `json:"id"`
				GroupName string `json:"group_name"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data.Items, 1)
	require.Equal(t, int64(1), listResp.Data.Items[0].ID)
	require.Equal(t, "vip-exclusive", listResp.Data.Items[0].GroupName)

	// Direct GetStatus on monitor 2 ("vip-exclusive") MUST be denied (404)!
	recDeny := httptest.NewRecorder()
	cDeny, _ := gin.CreateTestContext(recDeny)
	cDeny.Request = httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitors/2/status", nil)
	cDeny.Params = gin.Params{{Key: "id", Value: "2"}}
	cDeny.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
	cDeny.Set(string(middleware.ContextKeyUserRole), "user")
	h.GetStatus(cDeny)
	require.Equal(t, http.StatusNotFound, recDeny.Code)

	// GetStatus on monitor 1 succeeds and overlays DisplayName.
	recAllow := httptest.NewRecorder()
	cAllow, _ := gin.CreateTestContext(recAllow)
	cAllow.Request = httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitors/1/status", nil)
	cAllow.Params = gin.Params{{Key: "id", Value: "1"}}
	cAllow.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
	cAllow.Set(string(middleware.ContextKeyUserRole), "user")
	h.GetStatus(cAllow)
	require.Equal(t, http.StatusOK, recAllow.Code)
	require.Contains(t, recAllow.Body.String(), `"group_name":"vip-exclusive"`)
}

// 2. N-13: Channel Monitor V2 Dimensions & Matrix overlay subsite DisplayName.
func TestSubsiteSecurity_N13_ChannelMonitorV2OverlaysSubsiteDisplayName(t *testing.T) {
	gid := int64(10)
	dims := &service.ChannelMonitorV2Dimensions{
		Groups: []service.ChannelMonitorV2GroupDimension{
			{ID: gid, Name: "Platform Raw Name", Platform: "anthropic"},
		},
	}
	overlayChannelMonitorV2DimensionNames(dims, map[int64]string{gid: "Subsite Brand Group"})
	require.Equal(t, "Subsite Brand Group", dims.Groups[0].Name)

	matrix := &service.ChannelMonitorV2Matrix{
		Items: []service.ChannelMonitorV2MatrixRow{
			{Platform: "anthropic", GroupID: &gid, GroupName: "Platform Raw Name"},
		},
	}
	overlayChannelMonitorV2MatrixNames(matrix, map[int64]string{gid: "Subsite Brand Group"})
	require.Equal(t, "Subsite Brand Group", matrix.Items[0].GroupName)
}

// 3. H-4 + N-9: Model Plaza, Available Channels, KeyBillingInfo, KeyGroups, Usage, and Payment Plans
// overlay subsite DisplayName & retail L1 rate without leaking wholesale floor rate.
type h4SubsiteRepoStub struct {
	service.SubsiteRepository
	subsites     map[int64]*service.Subsite
	distGroups   []service.SubsiteDistributableGroup
	groupConfigs map[int64][]service.SubsiteGroupConfig
	userRates    map[int64][]service.SubsiteUserGroupRate
	userSubsite  map[int64]*int64
}

func (r *h4SubsiteRepoStub) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *h4SubsiteRepoStub) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *h4SubsiteRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteGroupConfig, error) {
	return append([]service.SubsiteGroupConfig(nil), r.groupConfigs[subsiteID]...), nil
}

func (r *h4SubsiteRepoStub) ListUserGroupRatesBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteUserGroupRate, error) {
	return append([]service.SubsiteUserGroupRate(nil), r.userRates[subsiteID]...), nil
}

func (r *h4SubsiteRepoStub) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if sid, ok := r.userSubsite[userID]; ok && sid != nil {
		v := *sid
		return &v, nil
	}
	return nil, nil
}

type h4UserRepoStub struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *h4UserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

type h4UserSubRepoStub struct {
	service.UserSubscriptionRepository
}

func (r *h4UserSubRepoStub) ListActiveByUserID(_ context.Context, _ int64) ([]service.UserSubscription, error) {
	return nil, nil
}

func TestSubsiteSecurity_H4_N9_NoWholesaleFloorOrRawNameLeak(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	subID := int64(55)
	userID := int64(501)
	gidAllowed := int64(10)
	gidHidden := int64(11)

	subRepo := &h4SubsiteRepoStub{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: gidAllowed, Name: "Wholesale Raw", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			subID: {
				{SubsiteID: subID, GroupID: gidAllowed, Enabled: true, DisplayName: "Subsite Retail", Description: "Retail Desc", RateMultiplier: 1.8},
			},
		},
		userSubsite: map[int64]*int64{userID: &subID},
	}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	userRepo := &h4UserRepoStub{
		users: map[int64]*service.User{
			userID: {ID: userID, Email: "u@sub.test", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &subID},
		},
	}
	apiKeySvc := service.NewAPIKeyService(nil, userRepo, nil, &h4UserSubRepoStub{}, nil, nil, &config.Config{})
	apiKeySvc.SetSubsiteService(subSvc)

	// A. Model Plaza: authenticated subsite user sees ONLY allowed group with retail rate 1.8 (NOT wholesale 1.0)
	plazaIn := []service.PlazaGroup{
		{ID: gidAllowed, Name: "Wholesale Raw", Description: "Raw Desc", SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0},
		{ID: gidHidden, Name: "Hidden Main Group", SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 0.9},
		{ID: 12, Name: "Main Sub Plan", SubscriptionType: service.SubscriptionTypeSubscription, RateMultiplier: 1.0},
	}
	plazaOut, plazaRates := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, userID, nil, plazaIn, map[int64]struct{}{}, map[int64]float64{gidAllowed: 1.8})
	require.Len(t, plazaOut, 1)
	require.Equal(t, "Subsite Retail", plazaOut[0].Name)
	require.Equal(t, "Retail Desc", plazaOut[0].Description)
	require.InDelta(t, 1.8, plazaOut[0].RateMultiplier, 1e-9, "Model Plaza MUST show retail L1 rate, NOT wholesale 1.0")
	require.Empty(t, plazaRates, "no bogus user_rate_multiplier when L2 == L1")

	// A2. Model Plaza: anonymous visitor on active subsite domain gets tenant-filtered & overlaid groups!
	tenant := &service.SubsiteTenant{ID: subID, Status: service.SubsiteStatusActive, Domain: "sub.example.com", DomainStatus: service.SubsiteDomainStatusActive}
	anonOut, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 0, tenant, plazaIn, nil, nil)
	require.Len(t, anonOut, 1)
	require.Equal(t, "Subsite Retail", anonOut[0].Name)
	require.InDelta(t, 1.8, anonOut[0].RateMultiplier, 1e-9)

	// B. Available Channels overlay helper replaces raw group name & wholesale rate
	visibleAvail := filterUserVisibleGroupsOverlay(
		[]service.AvailableGroupRef{{ID: gidAllowed, Name: "Wholesale Raw", Platform: "anthropic", RateMultiplier: 1.0}},
		map[int64]service.Group{gidAllowed: {ID: gidAllowed, Name: "Subsite Retail", RateMultiplier: 1.8}},
	)
	require.Len(t, visibleAvail, 1)
	require.Equal(t, "Subsite Retail", visibleAvail[0].Name)
	require.InDelta(t, 1.8, visibleAvail[0].RateMultiplier, 1e-9)

	// C. GatewayHandler KeyBillingInfo & buildKeyInfoGroup never leak wholesale 1.0
	gwHandler := &GatewayHandler{apiKeyService: apiKeySvc}
	subAPIKey := &service.APIKey{
		ID:      1,
		UserID:  userID,
		GroupID: &gidAllowed,
		User:    userRepo.users[userID],
		Group:   &service.Group{ID: gidAllowed, Name: "Wholesale Raw", Description: "Raw Desc", Platform: service.PlatformAnthropic, Status: service.StatusActive, RateMultiplier: 1.0},
	}
	infoGroups := gwHandler.keyInfoGroups(ctx, subAPIKey)
	require.Len(t, infoGroups, 1)
	require.Equal(t, "Subsite Retail", infoGroups[0].Name)

	keyInfoItem := gwHandler.buildKeyInfoGroup(ctx, subAPIKey, subAPIKey.Group, true, true, time.Now())
	require.Equal(t, "Subsite Retail", keyInfoItem.Name)
	require.InDelta(t, 1.8, keyInfoItem.RateMultiplier, 1e-9)
	require.InDelta(t, 1.8, keyInfoItem.ResolvedRateMultiplier, 1e-9)
	require.Nil(t, keyInfoItem.UserRateMultiplier)

	billingResp := buildKeyBillingInfoWithBaseRate(subAPIKey, 1.8, 1.8, time.Now())
	require.InDelta(t, 1.8, billingResp.GroupRateMultiplier, 1e-9)
	require.Nil(t, billingResp.UserRateMultiplier)

	// C2. KeyBillingInfo handler path aligns both group_rate_multiplier and resolved_rate_multiplier
	// even when apiKey.User is nil (falls back to cached userID -> subsiteID lookup).
	gwHandlerWithSvc := &GatewayHandler{apiKeyService: apiKeySvc, gatewayService: &service.GatewayService{}}
	wBilling := httptest.NewRecorder()
	cBilling, _ := gin.CreateTestContext(wBilling)
	cBilling.Request = httptest.NewRequest(http.MethodGet, "/v1/sub2api/billing", nil)
	subAPIKeyNoUser := *subAPIKey
	subAPIKeyNoUser.User = nil
	cBilling.Set(string(middleware.ContextKeyAPIKey), &subAPIKeyNoUser)
	gwHandlerWithSvc.KeyBillingInfo(cBilling)
	require.Equal(t, http.StatusOK, wBilling.Code)
	var billingHTTPResp keyBillingInfoResponse
	require.NoError(t, json.Unmarshal(wBilling.Body.Bytes(), &billingHTTPResp))
	require.InDelta(t, 1.8, billingHTTPResp.GroupRateMultiplier, 1e-9)
	require.InDelta(t, 1.8, billingHTTPResp.ResolvedRateMultiplier, 1e-9)
	require.Nil(t, billingHTTPResp.UserRateMultiplier)

	// D. UsageHandler overlays UsageLog DTO (group, group_summary, api_key.group) & group_stats
	usageH := &UsageHandler{apiKeyService: apiKeySvc}
	usageDTOs := []dto.UsageLog{{
		ID:           1,
		Group:        &dto.Group{ID: gidAllowed, Name: "Wholesale Raw", RateMultiplier: 1.0},
		GroupSummary: &dto.UsageGroupSummary{ID: gidAllowed, Name: "Wholesale Raw"},
		APIKey:       &dto.APIKey{ID: 1, Group: &dto.Group{ID: gidAllowed, Name: "Wholesale Raw", RateMultiplier: 1.0}},
	}}
	usageH.overlaySubsiteUsageLogs(ctx, userID, usageDTOs)
	require.Equal(t, "Subsite Retail", usageDTOs[0].Group.Name)
	require.InDelta(t, 1.8, usageDTOs[0].Group.RateMultiplier, 1e-9)
	require.Equal(t, "Subsite Retail", usageDTOs[0].GroupSummary.Name)
	require.Equal(t, "Subsite Retail", usageDTOs[0].APIKey.Group.Name)
	require.InDelta(t, 1.8, usageDTOs[0].APIKey.Group.RateMultiplier, 1e-9)

	groupStats := []userGroupStat{{GroupID: gidAllowed, GroupName: "Wholesale Raw"}}
	usageH.overlaySubsiteGroupStats(ctx, userID, groupStats)
	require.Equal(t, "Subsite Retail", groupStats[0].GroupName)

	// D2. GET /api/v1/usage?cursor_mode=true applies subsite display-name & rate overlay on cursor responses.
	cursorUsageRepo := &liveCursorUsageRepoStub{
		rows: []service.UsageLog{{
			ID:        11,
			UserID:    userID,
			Model:     "gpt-5.4",
			CreatedAt: time.Date(2026, 12, 1, 11, 5, 27, 0, time.UTC),
			Group:     &service.Group{ID: gidAllowed, Name: "Wholesale Raw", RateMultiplier: 1.0},
			APIKey:    &service.APIKey{ID: 1, Name: "sub-key", Group: &service.Group{ID: gidAllowed, Name: "Wholesale Raw", RateMultiplier: 1.0}},
		}},
	}
	cursorUsageHandler := NewUsageHandler(service.NewUsageService(cursorUsageRepo, nil, nil, nil), apiKeySvc, nil, nil)
	cursorRouter := gin.New()
	cursorRouter.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		c.Next()
	})
	cursorRouter.GET("/api/v1/usage", cursorUsageHandler.List)
	wUsageCursor := httptest.NewRecorder()
	cursorRouter.ServeHTTP(wUsageCursor, httptest.NewRequest(http.MethodGet, "/api/v1/usage?cursor_mode=true&page_size=10", nil))
	require.Equal(t, http.StatusOK, wUsageCursor.Code, wUsageCursor.Body.String())
	var cursorOverlayEnv struct {
		Data struct {
			Items   []dto.UsageLog `json:"items"`
			HasMore bool           `json:"has_more"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wUsageCursor.Body.Bytes(), &cursorOverlayEnv))
	require.False(t, cursorOverlayEnv.Data.HasMore)
	require.Len(t, cursorOverlayEnv.Data.Items, 1)
	require.NotNil(t, cursorOverlayEnv.Data.Items[0].Group)
	require.Equal(t, "Subsite Retail", cursorOverlayEnv.Data.Items[0].Group.Name)
	require.InDelta(t, 1.8, cursorOverlayEnv.Data.Items[0].Group.RateMultiplier, 1e-9)
	require.NotNil(t, cursorOverlayEnv.Data.Items[0].APIKey)
	require.NotNil(t, cursorOverlayEnv.Data.Items[0].APIKey.Group)
	require.Equal(t, "Subsite Retail", cursorOverlayEnv.Data.Items[0].APIKey.Group.Name)
	require.InDelta(t, 1.8, cursorOverlayEnv.Data.Items[0].APIKey.Group.RateMultiplier, 1e-9)

	// E. PaymentHandler overlaySubsitePlanGroupInfo overlays for subsite user & anonymous subsite tenant
	paySvc := &service.PaymentService{}
	paySvc.SetSubsiteService(subSvc)
	payH := &PaymentHandler{paymentService: paySvc}

	wPay := httptest.NewRecorder()
	cPay, _ := gin.CreateTestContext(wPay)
	reqPay := httptest.NewRequest(http.MethodGet, "/api/v1/payment/plans", nil)
	cPay.Request = reqPay.WithContext(service.WithSubsiteTenant(reqPay.Context(), tenant))
	giOverlaid := payH.overlaySubsitePlanGroupInfo(cPay, gidAllowed, service.PlanGroupInfo{Name: "Wholesale Raw", RateMultiplier: 1.0})
	require.Equal(t, "Subsite Retail", giOverlaid.Name)
	require.InDelta(t, 1.8, giOverlaid.RateMultiplier, 1e-9)
}

// 4. H-6: OpenAI WS multi-turn refresh rejects turn 2 when subsite revokes group authorization.
type h6WSLookupStub struct {
	key        *service.APIKey
	subsiteSvc *service.SubsiteService
}

func (l *h6WSLookupStub) GetByKey(ctx context.Context, key string) (*service.APIKey, error) {
	return l.GetByKeyUncached(ctx, key)
}

func (l *h6WSLookupStub) GetByKeyUncached(_ context.Context, _ string) (*service.APIKey, error) {
	cp := *l.key
	return &cp, nil
}

func (l *h6WSLookupStub) IsGroupAllowedForSubsiteAPIKey(ctx context.Context, apiKey *service.APIKey, group *service.Group) bool {
	if l.subsiteSvc == nil || apiKey == nil || apiKey.User == nil || group == nil {
		return true
	}
	return l.subsiteSvc.IsGroupAllowedForSubsiteUser(ctx, apiKey.User, group)
}

func TestSubsiteSecurity_H6_OpenAIWSTurnRefreshRejectsRevokedSubsiteGroup(t *testing.T) {
	ctx := context.Background()
	subID := int64(77)
	gid := int64(20)
	subRepo := &h4SubsiteRepoStub{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: gid, Name: "G20", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			// Revoked mid-connection!
			subID: {{SubsiteID: subID, GroupID: gid, Enabled: false, RateMultiplier: 1.5}},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	connKey := &service.APIKey{
		ID:      101,
		UserID:  500,
		Key:     "test-key-ws-h6-101",
		Status:  service.StatusAPIKeyActive,
		GroupID: &gid,
		User:    &service.User{ID: 500, Status: service.StatusActive, SubsiteID: &subID},
		Group:   &service.Group{ID: gid, Name: "G20", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, SubsiteDistributable: true},
	}
	lookup := &h6WSLookupStub{key: connKey, subsiteSvc: subSvc}

	_, err := refreshOpenAIWSTurnBillingAPIKey(ctx, lookup, connKey)
	require.ErrorIs(t, err, errOpenAIWSGroupUnauthorized)
}

// 5. Shared JSON Contract + H-5 + H-3 + B-1 on SubsiteAdminHandler.
type errRoundTripper struct {
	err error
}

func (rt errRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, rt.err
}

func TestSubsiteSecurity_SharedContract_H5_B1_InvalidRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(10)
	ownerID := int64(100)
	otherOwnerID := int64(102)
	verifiedAt := time.Now().UTC()
	origStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	origEnd := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	sub := &service.Subsite{
		ID:                 subID,
		OwnerUserID:        ownerID,
		Status:             service.SubsiteStatusActive,
		SiteName:           "Alpha",
		SiteSubtitle:       "Fast Relay",
		MaxMarkupRatio:     3.0,
		DailyTransferLimit: 500,
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			subID: sub,
			20:    {ID: 20, OwnerUserID: otherOwnerID, Status: service.SubsiteStatusActive, SiteName: "OtherOwnerSite"},
		},
		domains: map[int64]*service.SubsiteDomain{
			1: {ID: 1, SubsiteID: subID, Domain: "banned.example.com", Status: service.SubsiteDomainStatusDisabled, CertStatus: service.SubsiteCertStatusError, CertLastError: "Domain resolved to a disallowed address or unsafe redirect"},
			2: {ID: 2, SubsiteID: subID, Domain: "nx.example.com", Status: service.SubsiteDomainStatusActive, DNSVerifiedAt: &verifiedAt, CertStatus: service.SubsiteCertStatusPendingCert},
		},
		wallets: map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
		subUsers: map[int64]*service.SubsiteUserSummary{
			otherOwnerID: {ID: otherOwnerID, Email: "other-owner@example.test", SubsiteID: subID, Status: service.StatusActive},
		},
	}
	userRepo := &fakeConsoleUserRepo{
		users: map[int64]*service.User{
			ownerID:      {ID: ownerID, Email: "owner@example.test", Role: service.RoleUser, Status: service.StatusActive},
			otherOwnerID: {ID: otherOwnerID, Email: "other-owner@example.test", SubsiteID: &subID, Role: service.RoleUser, Status: service.StatusActive},
		},
	}
	annRepo := &fakeConsoleAnnouncementRepo{
		items: map[int64]*service.Announcement{
			5: {ID: 5, SubsiteID: &subID, Title: "Old Title", Content: "Old Content", Status: service.AnnouncementStatusActive, StartsAt: &origStart, EndsAt: &origEnd},
		},
	}
	annSvc := service.NewAnnouncementService(annRepo, nil, nil, nil)
	subSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	// Simulate DNS unresolved probe error -> MUST produce reason_code="dns_not_resolved"!
	subSvc.SetHTTPSProbeClient(&http.Client{
		Transport: errRoundTripper{err: errors.Join(urlvalidator.ErrOutboundTargetNotAllowed, urlvalidator.ErrOutboundDNSLookupFailed)},
	})
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, annSvc, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)

	r := gin.New()
	g := r.Group("/api/v1/subsite-admin", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: ownerID})
		c.Set(middleware.ContextKeySubsiteOwnerSubsite, sub)
		c.Next()
	})
	g.GET("/brand", h.GetBrand)
	g.GET("/domains", h.ListDomains)
	g.DELETE("/domains/:id", h.DeleteDomain)
	g.POST("/domains/:id/check-cname", h.CheckDomainCNAME)
	g.POST("/domains/:id/check-https", h.CheckDomainHTTPS)
	g.PUT("/announcements/:id", h.UpdateAnnouncement)
	g.POST("/users/:id/reset-password", h.ResetUserPassword)

	// 1. Brand DTO exposes site_subtitle
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/brand", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"site_subtitle":"Fast Relay"`)

	// 2. ListDomains classifies legacy cert_last_error into cert_error_code="disallowed_address"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/domains", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"cert_error_code":"disallowed_address"`)

	// 3. CheckDomainCNAME with unconfigured target returns reason_code="target_not_configured"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/2/check-cname", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"reason_code":"target_not_configured"`)

	// 4. CheckDomainHTTPS with ErrOutboundDNSLookupFailed returns reason_code="dns_not_resolved"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/2/check-https", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"reason_code":"dns_not_resolved"`)
	require.Contains(t, w.Body.String(), `"cert_error_code":"dns_not_resolved"`)

	// 5. H-5: DeleteDomain rejects disabled domain with SUBSITE_DOMAIN_DISABLED_CANNOT_DELETE
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/subsite-admin/domains/1", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_DOMAIN_DISABLED_CANNOT_DELETE")

	// 6. B-1: UpdateAnnouncement omitting starts_at/ends_at preserves existing timestamps
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/announcements/5", bytes.NewBufferString(`{"title":"New Title"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, annRepo.items[5].StartsAt)
	require.True(t, annRepo.items[5].StartsAt.Equal(origStart))
	require.NotNil(t, annRepo.items[5].EndsAt)
	require.True(t, annRepo.items[5].EndsAt.Equal(origEnd))

	// 7. H-3: ResetUserPassword targeting another subsite's owner (102) MUST be denied,
	// and plaintext temp_password mode MUST be rejected with 400 INVALID_RESET_MODE.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/102/reset-password", bytes.NewBufferString(`{"mode":"temp_password","reason":"support"}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_RESET_MODE")

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/102/reset-password", bytes.NewBufferString(`{"mode":"reset_link","reason":"support"}`)))
	require.Equal(t, http.StatusNotFound, w.Code)

	// 8. Structured INVALID_REQUEST without raw Go validator leak
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/102/reset-password", bytes.NewBufferString(`{}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), `"reason":"INVALID_REQUEST"`)
	require.NotContains(t, w.Body.String(), "Key:")
}

// 6. N-7: WeChatPaymentOAuthStart validates subsite_domain via captureOAuthSubsiteOrigin
// and hops from a subsite domain to the broker start URL BEFORE setting cookies.
func TestSubsiteSecurity_N7_WeChatPaymentOAuthSubsiteOriginValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	authH, client := newWeChatOAuthTestHandlerWithSettings(t, false, map[string]string{
		service.SettingKeyFrontendURL:              "https://main.example.com",
		service.SettingKeyWeChatConnectEnabled:     "true",
		service.SettingKeyWeChatConnectMPEnabled:   "true",
		service.SettingKeyWeChatConnectAppID:       "wx-mp-app",
		service.SettingKeyWeChatConnectAppSecret:   "wx-mp-secret",
		service.SettingKeyWeChatConnectMode:        "mp",
		service.SettingKeyWeChatConnectRedirectURL: "https://main.example.com/api/v1/auth/oauth/wechat/callback",
	})
	defer client.Close()

	repo := &stubHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "PaySub"},
			2: {ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusActive, SiteName: "OtherSub"},
		},
		domains: map[string]*service.SubsiteDomain{
			"pay.sub.example.com":   {ID: 1, SubsiteID: 1, Domain: "pay.sub.example.com", Status: service.SubsiteDomainStatusActive},
			"other.sub.example.com": {ID: 2, SubsiteID: 2, Domain: "other.sub.example.com", Status: service.SubsiteDomainStatusActive},
		},
	}
	subSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	secSvc := service.NewSubsiteSecurityService(newHandlerStubSubsiteSecurityRepo(), nil, nil, nil, nil)
	_, secErr := secSvc.UpdateOAuthConfig(context.Background(), 2, 20, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderWeChat: {Mode: service.SubsiteOAuthModeInheritPlatform},
	}, "127.0.0.1")
	require.NoError(t, secErr)
	authH.settingSvc.SetSubsiteSecurityReader(secSvc)
	broker := service.NewSubsiteOAuthBrokerService(&stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}, subSvc)
	authH.SetSubsiteServices(subSvc, broker)

	// Untrusted subsite_domain -> 400
	wBad := httptest.NewRecorder()
	cBad, _ := gin.CreateTestContext(wBad)
	cBad.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/start?payment_type=wxpay&subsite_domain=evil.example.com", nil)
	authH.WeChatPaymentOAuthStart(cBad)
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	// Zero-trace white-label isolation: active subsite hosts MUST return neutral 404
	// with no Location header and zero cookies (never 302-redirecting to main.example.com).
	subTenant := &service.SubsiteTenant{
		ID:           1,
		Status:       service.SubsiteStatusActive,
		Domain:       "pay.sub.example.com",
		DomainStatus: service.SubsiteDomainStatusActive,
	}
	wSubBad := httptest.NewRecorder()
	cSubBad, _ := gin.CreateTestContext(wSubBad)
	reqSubBad := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/start?payment_type=wxpay&subsite_domain=evil.example.com", nil)
	cSubBad.Request = reqSubBad.WithContext(service.WithSubsiteTenant(reqSubBad.Context(), subTenant))
	authH.WeChatPaymentOAuthStart(cSubBad)
	require.Equal(t, http.StatusNotFound, wSubBad.Code)
	require.Empty(t, wSubBad.Header().Get("Location"))
	require.Empty(t, wSubBad.Result().Cookies())

	wSubHop := httptest.NewRecorder()
	cSubHop, _ := gin.CreateTestContext(wSubHop)
	reqSubHop := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/start?payment_type=wxpay&amount=25&order_type=balance&redirect=/purchase", nil)
	cSubHop.Request = reqSubHop.WithContext(service.WithSubsiteTenant(reqSubHop.Context(), subTenant))
	authH.WeChatPaymentOAuthStart(cSubHop)
	require.Equal(t, http.StatusNotFound, wSubHop.Code)
	require.Empty(t, wSubHop.Header().Get("Location"))
	require.Empty(t, wSubHop.Result().Cookies(), "must not strand OAuth cookies on subsite host")

	// Broker host receives explicit subsite payment start URL -> 302 redirect to WeChat + payment-specific subsite origin & state cookies set on broker host
	hopLocation := "https://main.example.com/api/v1/auth/oauth/wechat/payment/start?subsite_domain=pay.sub.example.com&payment_type=wxpay&amount=25&order_type=balance&redirect=/purchase"
	wOK := httptest.NewRecorder()
	cOK, _ := gin.CreateTestContext(wOK)
	cOK.Request = httptest.NewRequest(http.MethodGet, hopLocation, nil)
	authH.WeChatPaymentOAuthStart(cOK)
	require.Equal(t, http.StatusFound, wOK.Code)
	require.Contains(t, wOK.Header().Get("Location"), "https://open.weixin.qq.com/connect/oauth2/authorize?")
	originCookie := findCookie(wOK.Result().Cookies(), wechatPaymentOAuthSubsiteOrigin)
	require.NotNil(t, originCookie)
	require.Nil(t, findCookie(wOK.Result().Cookies(), oauthSubsiteOriginCookieName), "payment start must not write shared login origin cookie")
	stateCookie := findCookie(wOK.Result().Cookies(), wechatPaymentOAuthStateName)
	require.NotNil(t, stateCookie)

	// Simulate another subsite's login OAuth start running while subsite A's payment is pending:
	// it overwrites the shared oauth_subsite_origin cookie with other.sub.example.com.
	wLoginOther := httptest.NewRecorder()
	cLoginOther, _ := gin.CreateTestContext(wLoginOther)
	cLoginOther.Request = httptest.NewRequest(http.MethodGet, "https://main.example.com/api/v1/auth/oauth/wechat/start?subsite_domain=other.sub.example.com", nil)
	require.True(t, authH.captureOAuthSubsiteOriginForProvider(cLoginOther, "wechat", true))
	otherLoginCookie := findCookie(wLoginOther.Result().Cookies(), oauthSubsiteOriginCookieName)
	require.NotNil(t, otherLoginCookie)

	// Callback on broker host carrying BOTH subsite A's payment origin cookie AND subsite B's login origin cookie
	// MUST redirect ONLY to subsite A (pay.sub.example.com), never to subsite B (other.sub.example.com).
	wCB := httptest.NewRecorder()
	cCB, _ := gin.CreateTestContext(wCB)
	reqCB := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/callback?error=access_denied", nil)
	reqCB.AddCookie(originCookie)
	reqCB.AddCookie(otherLoginCookie)
	cCB.Request = reqCB
	authH.WeChatPaymentOAuthCallback(cCB)
	require.Equal(t, http.StatusFound, wCB.Code)
	require.Contains(t, wCB.Header().Get("Location"), "https://pay.sub.example.com"+wechatPaymentOAuthFrontendCB)
	require.NotContains(t, wCB.Header().Get("Location"), "other.sub.example.com")

	// Incomplete callback (missing code/state) MUST NOT clear the payment-specific origin cookie.
	wIncomplete := httptest.NewRecorder()
	cIncomplete, _ := gin.CreateTestContext(wIncomplete)
	reqIncomplete := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/callback", nil)
	reqIncomplete.AddCookie(originCookie)
	cIncomplete.Request = reqIncomplete
	authH.WeChatPaymentOAuthCallback(cIncomplete)
	require.Equal(t, http.StatusFound, wIncomplete.Code)
	require.Nil(t, findCookie(wIncomplete.Result().Cookies(), wechatPaymentOAuthSubsiteOrigin), "incomplete callback must preserve payment origin cookie")

	// Main-site payment (no payment origin cookie) MUST ignore subsite B's shared oauth_subsite_origin cookie.
	wCBMain := httptest.NewRecorder()
	cCBMain, _ := gin.CreateTestContext(wCBMain)
	reqCBMain := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/callback?error=access_denied", nil)
	reqCBMain.AddCookie(otherLoginCookie)
	cCBMain.Request = reqCBMain
	authH.WeChatPaymentOAuthCallback(cCBMain)
	require.Equal(t, http.StatusFound, wCBMain.Code)
	require.True(t, strings.HasPrefix(wCBMain.Header().Get("Location"), wechatPaymentOAuthFrontendCB+"#"), "main-site payment callback must stay on main site")
	require.NotContains(t, wCBMain.Header().Get("Location"), "other.sub.example.com")
}

func TestSubsite_ModelPlazaDescriptionResolutionAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	subA := int64(51)
	subB := int64(52)
	subEmpty := int64(53)
	userSubA := int64(601)
	userSubEmpty := int64(602)
	ownerUser := int64(603) // subsite owner has SubsiteID == nil

	subRepo := &h4SubsiteRepoStub{
		subsites: map[int64]*service.Subsite{
			subA: {
				ID:                    subA,
				OwnerUserID:           ownerUser,
				Status:                service.SubsiteStatusActive,
				SiteName:              "Sub A",
				ModelPlazaDescription: "### Sub A 价格说明\n- **1R=1USD**",
			},
			subB: {
				ID:                    subB,
				OwnerUserID:           604,
				Status:                service.SubsiteStatusActive,
				SiteName:              "Sub B",
				ModelPlazaDescription: "### Sub B 专属说明",
			},
			subEmpty: {
				ID:                    subEmpty,
				OwnerUserID:           605,
				Status:                service.SubsiteStatusActive,
				SiteName:              "Sub Empty",
				ModelPlazaDescription: "",
			},
		},
		userSubsite: map[int64]*int64{
			userSubA:     &subA,
			userSubEmpty: &subEmpty,
		},
	}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	userRepo := &h4UserRepoStub{
		users: map[int64]*service.User{
			userSubA:     {ID: userSubA, Email: "a@sub.test", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &subA},
			userSubEmpty: {ID: userSubEmpty, Email: "e@sub.test", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &subEmpty},
			ownerUser:    {ID: ownerUser, Email: "owner@sub.test", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: nil},
		},
	}
	apiKeySvc := service.NewAPIKeyService(nil, userRepo, nil, &h4UserSubRepoStub{}, nil, nil, &config.Config{})
	apiKeySvc.SetSubsiteService(subSvc)

	tenantA := &service.SubsiteTenant{
		ID:                    subA,
		Status:                service.SubsiteStatusActive,
		Domain:                "a.example.test",
		DomainStatus:          service.SubsiteDomainStatusActive,
		ModelPlazaDescription: "### Sub A 价格说明\n- **1R=1USD**",
	}
	tenantB := &service.SubsiteTenant{
		ID:                    subB,
		Status:                service.SubsiteStatusActive,
		Domain:                "b.example.test",
		DomainStatus:          service.SubsiteDomainStatusActive,
		ModelPlazaDescription: "### Sub B 专属说明",
	}
	tenantSuspended := &service.SubsiteTenant{
		ID:                    subA,
		Status:                service.SubsiteStatusSuspended,
		Domain:                "a.example.test",
		DomainStatus:          service.SubsiteDomainStatusActive,
		ModelPlazaDescription: "### Sub A 价格说明\n- **1R=1USD**",
	}

	// 1. Authenticated subsite A user visiting main site (nil tenant) still gets Sub A custom description
	desc, ok := apiKeySvc.ResolveSubsitePlazaDescription(ctx, userSubA, nil)
	require.True(t, ok)
	require.Equal(t, "### Sub A 价格说明\n- **1R=1USD**", desc)

	// 2. Authenticated subsite A user visiting Sub B domain MUST NOT see Sub B's copy
	desc, ok = apiKeySvc.ResolveSubsitePlazaDescription(ctx, userSubA, tenantB)
	require.True(t, ok)
	require.Equal(t, "### Sub A 价格说明\n- **1R=1USD**", desc)

	// 3. Authenticated subsite user whose subsite left description empty falls back to main (never leaks tenantB)
	desc, ok = apiKeySvc.ResolveSubsitePlazaDescription(ctx, userSubEmpty, tenantB)
	require.False(t, ok)
	require.Empty(t, desc)

	// 4. Anonymous visitor on active Sub A domain gets Sub A custom description
	desc, ok = apiKeySvc.ResolveSubsitePlazaDescription(ctx, 0, tenantA)
	require.True(t, ok)
	require.Equal(t, "### Sub A 价格说明\n- **1R=1USD**", desc)

	// 5. Subsite owner (SubsiteID == nil) previewing active Sub A domain sees Sub A custom description
	desc, ok = apiKeySvc.ResolveSubsitePlazaDescription(ctx, ownerUser, tenantA)
	require.True(t, ok)
	require.Equal(t, "### Sub A 价格说明\n- **1R=1USD**", desc)

	// 6. Main-site user / anonymous visitor on main domain gets fallback (ok=false)
	desc, ok = apiKeySvc.ResolveSubsitePlazaDescription(ctx, ownerUser, nil)
	require.False(t, ok)
	require.Empty(t, desc)

	// 7. Suspended tenant falls back cleanly
	desc, ok = apiKeySvc.ResolveSubsitePlazaDescription(ctx, 0, tenantSuspended)
	require.False(t, ok)
	require.Empty(t, desc)
}

func TestSubsiteSecurity_OpenAIWSTurnRefreshEnforcesActiveSubsiteHostIsolation(t *testing.T) {
	subA := int64(77)
	subB := int64(88)
	gid := int64(20)
	tenantA := &service.SubsiteTenant{
		ID:           subA,
		OwnerUserID:  1,
		Status:       service.SubsiteStatusActive,
		Domain:       "a.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
	}
	subACtx := service.WithSubsiteTenant(context.Background(), tenantA)

	subRepo := &h4SubsiteRepoStub{
		subsites: map[int64]*service.Subsite{
			subA: {ID: subA, OwnerUserID: 1, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
			subB: {ID: subB, OwnerUserID: 2, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: gid, Name: "G20", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			subA: {{SubsiteID: subA, GroupID: gid, Enabled: true, RateMultiplier: 1.5}},
			subB: {{SubsiteID: subB, GroupID: gid, Enabled: true, RateMultiplier: 1.6}},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

	makeConnKey := func(role string, userSubID *int64) *service.APIKey {
		return &service.APIKey{
			ID:      101,
			UserID:  500,
			Key:     "test-key-ws-subsite-host-iso",
			Status:  service.StatusAPIKeyActive,
			GroupID: &gid,
			User:    &service.User{ID: 500, Role: role, Status: service.StatusActive, SubsiteID: userSubID},
			Group:   &service.Group{ID: gid, Name: "G20", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, SubsiteDistributable: true},
		}
	}

	// Foreign users (main-site, admin, Subsite B) rejected on active Subsite A ctx with neutral ErrAPIKeyNotFound.
	for name, key := range map[string]*service.APIKey{
		"main_site_user": makeConnKey(service.RoleUser, nil),
		"admin_user":     makeConnKey(service.RoleAdmin, nil),
		"subsite_B_user": makeConnKey(service.RoleUser, &subB),
	} {
		lookup := &h6WSLookupStub{key: key, subsiteSvc: subSvc}
		_, err := refreshOpenAIWSTurnBillingAPIKey(subACtx, lookup, key)
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound, name)
		_, reason := openAIWSAPIKeyCloseStatusAndReason(err)
		require.Equal(t, "api key is no longer valid", reason, name)

		// Unqueryable / nil lookup path also enforces active subsite host isolation.
		_, nilLookupErr := refreshOpenAIWSTurnBillingAPIKey(subACtx, nil, key)
		require.ErrorIs(t, nilLookupErr, service.ErrAPIKeyNotFound, name)
	}

	// Subsite A user passes on active Subsite A ctx.
	subAKey := makeConnKey(service.RoleUser, &subA)
	lookupA := &h6WSLookupStub{key: subAKey, subsiteSvc: subSvc}
	refreshed, err := refreshOpenAIWSTurnBillingAPIKey(subACtx, lookupA, subAKey)
	require.NoError(t, err)
	require.NotNil(t, refreshed)

	// Main-site host (nil tenant) preserves compatibility for Subsite A user and main-site user.
	_, err = refreshOpenAIWSTurnBillingAPIKey(context.Background(), lookupA, subAKey)
	require.NoError(t, err)
	mainKey := makeConnKey(service.RoleUser, nil)
	_, err = refreshOpenAIWSTurnBillingAPIKey(context.Background(), &h6WSLookupStub{key: mainKey, subsiteSvc: subSvc}, mainKey)
	require.NoError(t, err)
}
