//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type subsiteOnlyHandlerGroupRepo struct {
	service.GroupRepository
	byID   map[int64]*service.Group
	active []service.Group
}

func (r *subsiteOnlyHandlerGroupRepo) GetByID(_ context.Context, id int64) (*service.Group, error) {
	if g, ok := r.byID[id]; ok && g != nil {
		cp := *g
		return &cp, nil
	}
	return nil, service.ErrGroupNotFound
}

func (r *subsiteOnlyHandlerGroupRepo) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	return r.GetByID(ctx, id)
}

func (r *subsiteOnlyHandlerGroupRepo) ListActive(_ context.Context) ([]service.Group, error) {
	return append([]service.Group(nil), r.active...), nil
}

type subsiteOnlyHandlerChannelRepo struct {
	service.ChannelRepository
	channels []service.Channel
}

func (r *subsiteOnlyHandlerChannelRepo) ListAll(_ context.Context) ([]service.Channel, error) {
	return append([]service.Channel(nil), r.channels...), nil
}

type subsiteOnlyHandlerSubsiteRepo struct {
	service.SubsiteRepository
	subsites      map[int64]*service.Subsite
	groupConfigs  map[int64][]service.SubsiteGroupConfig
	distGroups    []service.SubsiteDistributableGroup
	userSubsiteID map[int64]*int64
}

func (r *subsiteOnlyHandlerSubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if id, ok := r.userSubsiteID[userID]; ok && id != nil {
		cp := *id
		return &cp, nil
	}
	return nil, nil
}

func (r *subsiteOnlyHandlerSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if s, ok := r.subsites[id]; ok && s != nil {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *subsiteOnlyHandlerSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, id int64) ([]service.SubsiteGroupConfig, error) {
	return append([]service.SubsiteGroupConfig(nil), r.groupConfigs[id]...), nil
}

func (r *subsiteOnlyHandlerSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *subsiteOnlyHandlerSubsiteRepo) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func TestGroupSubsiteOnlyZeroTraceDTOs(t *testing.T) {
	gid := int64(116)
	g := &service.Group{
		ID: gid, Name: "DS-116", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteOnly: true,
	}

	// Admin DTO DOES expose subsite_only.
	adminBytes, err := json.Marshal(dto.GroupFromServiceAdmin(g))
	require.NoError(t, err)
	require.Contains(t, string(adminBytes), `"subsite_only":true`)

	// End-user Group DTO MUST NEVER expose subsite_only.
	userGroupBytes, err := json.Marshal(dto.GroupFromServiceForUser(g))
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(userGroupBytes)), "subsite_only")
	require.NotContains(t, strings.ToLower(string(userGroupBytes)), "subsite")

	// End-user APIKey DTO MUST NEVER expose subsite_only.
	apiKeyBytes, err := json.Marshal(dto.APIKeyFromService(&service.APIKey{
		ID: 1, UserID: 1, Name: "k", GroupID: &gid, Group: g, Status: service.StatusActive,
	}))
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(apiKeyBytes)), "subsite_only")

	// Model Plaza DTO MUST NEVER expose subsite_only.
	plazaBytes, err := json.Marshal(toModelPlazaGroupDTO(&service.PlazaGroup{
		ID: gid, Name: "DS-116", Platform: service.PlatformDeepseek, RateMultiplier: 1.0, SubsiteOnly: true,
	}, nil, nil))
	require.NoError(t, err)
	require.NotContains(t, strings.ToLower(string(plazaBytes)), "subsite_only")
	require.NotContains(t, strings.ToLower(string(plazaBytes)), "subsite")
}

func TestModelPlazaHandlerSubsiteOnlyVisibilityAndCacheIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(11)
	gid116 := int64(116)
	gid200 := int64(200)

	g116 := service.Group{
		ID: gid116, Name: "DS-116", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true,
	}
	g200 := service.Group{
		ID: gid200, Name: "DS-200", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: false, Hydrated: true,
	}
	price := 1e-6
	chRepo := &subsiteOnlyHandlerChannelRepo{channels: []service.Channel{
		{
			ID: 1, Name: "ds-ch", Status: service.StatusActive, GroupIDs: []int64{gid116, gid200},
			ModelPricing: []service.ChannelModelPricing{{
				Platform: service.PlatformDeepseek, Models: []string{"deepseek-chat"},
				BillingMode: service.BillingModeToken, InputPrice: &price, OutputPrice: &price,
			}},
		},
	}}
	groupRepo := &subsiteOnlyHandlerGroupRepo{
		byID:   map[int64]*service.Group{gid116: &g116, gid200: &g200},
		active: []service.Group{g116, g200},
	}
	settingRepo := &wlPlazaSettingRepoStub{values: map[string]string{
		service.SettingKeyModelPlazaEnabled:     "true",
		service.SettingKeyModelPlazaRequireAuth: "false",
	}}
	settingSvc := service.NewSettingService(settingRepo, &config.Config{})
	plazaSvc := service.NewModelPlazaService(chRepo, groupRepo, nil, nil, nil)
	userRepo := &wlPlazaUserRepoStub{users: map[int64]*service.User{
		1: {ID: 1, Role: service.RoleUser, Status: service.StatusActive, AllowedGroups: []int64{gid116, gid200}},
		2: {ID: 2, Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &subID},
	}}
	subSvc := service.NewSubsiteService(&subsiteOnlyHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 9001, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		userSubsiteID: map[int64]*int64{
			2: &subID,
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: gid116, Name: "DS-116", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: gid200, Name: "DS-200", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			subID: {
				{SubsiteID: subID, GroupID: gid116, Enabled: true, RateMultiplier: 1.3, DisplayName: "Partner DS"},
				{SubsiteID: subID, GroupID: gid200, Enabled: true, RateMultiplier: 1.1},
			},
		},
	}, &config.Config{}, nil, nil, nil, nil)
	apiKeySvc := service.NewAPIKeyService(nil, userRepo, groupRepo, &wlPlazaUserSubRepoStub{}, &wlPlazaUserGroupRateRepoStub{}, nil, &config.Config{})
	apiKeySvc.SetSubsiteService(subSvc)

	h := NewModelPlazaHandler(plazaSvc, apiKeySvc, settingSvc, nil)

	callPlaza := func(tenant *service.SubsiteTenant, userID int64) (int, []int64, string) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
		if tenant != nil {
			req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
		}
		c.Request = req
		if userID > 0 {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		}
		h.Get(c)
		var resp struct {
			Data struct {
				Groups []struct {
					ID int64 `json:"id"`
				} `json:"groups"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		ids := make([]int64, 0, len(resp.Data.Groups))
		for _, g := range resp.Data.Groups {
			ids = append(ids, g.ID)
		}
		return rec.Code, ids, rec.Body.String()
	}

	// Hit subsite anonymous FIRST to ensure subsite cache does NOT pollute main-site cache.
	activeTenant := &service.SubsiteTenant{ID: subID, Status: service.SubsiteStatusActive}
	code, subAnonIDs, subAnonRaw := callPlaza(activeTenant, 0)
	require.Equal(t, http.StatusOK, code)
	require.ElementsMatch(t, []int64{gid116, gid200}, subAnonIDs)
	require.NotContains(t, strings.ToLower(subAnonRaw), "subsite_only")

	// Main-site anonymous MUST NOT see 116.
	code, mainAnonIDs, mainAnonRaw := callPlaza(nil, 0)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, []int64{gid200}, mainAnonIDs)
	require.NotContains(t, strings.ToLower(mainAnonRaw), "subsite_only")

	// Main-site logged-in user (even with allowed_groups=[116, 200]) MUST NOT see 116.
	code, mainUserIDs, _ := callPlaza(nil, 1)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, []int64{gid200}, mainUserIDs)

	// Subsite logged-in user DOES see 116.
	code, subUserIDs, _ := callPlaza(activeTenant, 2)
	require.Equal(t, http.StatusOK, code)
	require.ElementsMatch(t, []int64{gid116, gid200}, subUserIDs)
}

func TestGatewayModelsBillingKeyInfoAndWSTurnSubsiteOnlyEnforcement(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(11)
	gid116 := int64(116)
	gid200 := int64(200)

	g116 := &service.Group{
		ID: gid116, Name: "DS-116", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true,
	}
	g200 := &service.Group{
		ID: gid200, Name: "DS-200", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 0.8,
		SubsiteDistributable: true, SubsiteOnly: false, Hydrated: true,
	}

	t.Run("/v1/models hides subsite_only group models from main-site keys and shows for subsite keys", func(t *testing.T) {
		accRepo := &gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{
			gid116: {{
				ID: 1, Platform: service.PlatformDeepseek, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
				Credentials: map[string]any{"model_mapping": map[string]any{"deepseek-special-116": "deepseek-special-116"}},
			}},
			gid200: {{
				ID: 2, Platform: service.PlatformDeepseek, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true,
				Credentials: map[string]any{"model_mapping": map[string]any{"deepseek-public-200": "deepseek-public-200"}},
			}},
		}}
		groupRepo := &subsiteOnlyHandlerGroupRepo{byID: map[int64]*service.Group{gid116: g116, gid200: g200}}
		gwSvc := service.NewGatewayService(
			accRepo, groupRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
			nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		)
		h := &GatewayHandler{gatewayService: gwSvc}

		callModels := func(key *service.APIKey) []string {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
			c.Set(string(middleware.ContextKeyAPIKey), key)
			h.Models(c)
			require.Equal(t, http.StatusOK, rec.Code)
			var resp gatewayModelsResponseForTest
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			out := make([]string, 0, len(resp.Data))
			for _, m := range resp.Data {
				out = append(out, m.ID)
			}
			return out
		}

		// Main-site single-group key bound to 116 -> empty models.
		mainSingle := &service.APIKey{
			ID: 1, UserID: 1, GroupID: &gid116, Group: g116,
			User: &service.User{ID: 1, Status: service.StatusActive},
		}
		require.Empty(t, callModels(mainSingle))

		// Main-site multi-group key [200, 116] -> only 200's models.
		mainMulti := &service.APIKey{
			ID: 2, UserID: 1, GroupID: &gid200, Group: g200, RouteGroupIDs: []int64{gid200, gid116},
			User: &service.User{ID: 1, Status: service.StatusActive},
		}
		require.Equal(t, []string{"deepseek-public-200"}, callModels(mainMulti))

		// Subsite single-group key bound to 116 -> sees 116's models.
		subSingle := &service.APIKey{
			ID: 3, UserID: 2, GroupID: &gid116, Group: g116,
			User: &service.User{ID: 2, Status: service.StatusActive, SubsiteID: &subID},
		}
		require.Equal(t, []string{"deepseek-special-116"}, callModels(subSingle))

		// Subsite multi-group key [200(allowed), 116(distribution disabled)] -> skips 116's models.
		subSvcNoDist116 := service.NewSubsiteService(&subsiteOnlyHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				subID: {ID: subID, OwnerUserID: 9001, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
			},
			distGroups: []service.SubsiteDistributableGroup{
				{ID: gid200, Name: "DS-200", RateMultiplier: 1.0, SubsiteDistributable: true},
			},
			groupConfigs: map[int64][]service.SubsiteGroupConfig{
				subID: {{SubsiteID: subID, GroupID: gid200, Enabled: true, RateMultiplier: 1.1}},
			},
		}, &config.Config{}, nil, nil, nil, nil)
		apiKeySvcWithSubsite := service.NewAPIKeyService(nil, nil, groupRepo, nil, nil, nil, &config.Config{})
		apiKeySvcWithSubsite.SetSubsiteService(subSvcNoDist116)
		hWithSubsite := &GatewayHandler{gatewayService: gwSvc, apiKeyService: apiKeySvcWithSubsite}
		recSubMulti := httptest.NewRecorder()
		cSubMulti, _ := gin.CreateTestContext(recSubMulti)
		cSubMulti.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		g116NoDist := *g116
		g116NoDist.SubsiteDistributable = false
		groupRepo.byID[gid116] = &g116NoDist
		cSubMulti.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID: 4, UserID: 2, GroupID: &gid200, Group: g200, RouteGroupIDs: []int64{gid200, gid116},
			User: &service.User{ID: 2, Status: service.StatusActive, SubsiteID: &subID},
		})
		hWithSubsite.Models(cSubMulti)
		require.Equal(t, http.StatusOK, recSubMulti.Code)
		var subMultiResp gatewayModelsResponseForTest
		require.NoError(t, json.Unmarshal(recSubMulti.Body.Bytes(), &subMultiResp))
		require.Len(t, subMultiResp.Data, 1)
		require.Equal(t, "deepseek-public-200", subMultiResp.Data[0].ID)

		// Unresolved secondary group policy (nil) when a policy source is wired must fail closed.
		groupRepo.byID[gid116] = g116
		require.False(t, h.isCandidateGroupAuthorizedForListing(context.Background(), mainMulti, gid116, nil))
	})

	t.Run("/v1beta/models hides subsite_only group for main-site key", func(t *testing.T) {
		gGem116 := &service.Group{
			ID: gid116, Name: "Gem-116", Platform: service.PlatformGemini, Status: service.StatusActive,
			SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1beta/models", nil)
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
			ID: 10, UserID: 1, GroupID: &gid116, Group: gGem116,
			User: &service.User{ID: 1, Status: service.StatusActive},
		})
		(&GatewayHandler{
			geminiCompatService: service.NewGeminiMessagesCompatService(&geminiAllowlistAccountRepoStub{}, nil, nil, nil, nil, nil, nil, nil, nil),
		}).GeminiV1BetaListModels(c)
		require.Equal(t, http.StatusOK, rec.Code)
		var got antigravity.GeminiModelsListResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.Empty(t, got.Models)
	})

	t.Run("/v1/sub2api/billing rejects main-site subsite_only key and allows subsite key", func(t *testing.T) {
		h := newKeyBillingHandler(nil)

		mainKey := &service.APIKey{
			ID: 1, UserID: 1, GroupID: &gid116, Group: g116,
			User: &service.User{ID: 1, Status: service.StatusActive},
		}
		cMain, wMain := newKeyBillingContext(mainKey)
		h.KeyBillingInfo(cMain)
		require.Equal(t, http.StatusForbidden, wMain.Code)
		require.NotContains(t, strings.ToLower(wMain.Body.String()), "subsite")

		subKey := &service.APIKey{
			ID: 2, UserID: 2, GroupID: &gid116, Group: g116,
			User: &service.User{ID: 2, Status: service.StatusActive, SubsiteID: &subID},
		}
		cSub, wSub := newKeyBillingContext(subKey)
		h.KeyBillingInfo(cSub)
		require.Equal(t, http.StatusOK, wSub.Code)
	})

	t.Run("/v1/sub2api/key and /v1/sub2api/groups hide subsite_only from main-site keys", func(t *testing.T) {
		f := newKeyInfoFixture(t)
		f.groups.active = []service.Group{*g116, *g200}

		// Main-site single-group key bound to 116: /key reports status=inactive, is_usable=false; /groups omits 116.
		code, body, raw := f.call(t, "/v1/sub2api/key", f.handler.KeyInfo, func(k *service.APIKey) {
			k.GroupID = &gid116
			k.Group = g116
			k.RouteGroupIDs = nil
			k.User = &service.User{ID: 7, Role: service.RoleUser, Status: service.StatusActive, AllowedGroups: []int64{gid116, gid200}}
		})
		require.Equal(t, http.StatusOK, code)
		require.NotContains(t, strings.ToLower(raw), "subsite_only")
		groupsField := keyInfoList(t, body["groups"])
		require.Len(t, groupsField, 1)
		gObj := keyInfoObj(t, groupsField[0])
		require.Equal(t, service.StatusGroupInactive, gObj["status"])
		require.Equal(t, false, body["is_usable"])

		code, grpBody, grpRaw := f.call(t, "/v1/sub2api/groups", f.handler.KeyGroups, func(k *service.APIKey) {
			k.GroupID = &gid116
			k.Group = g116
			k.RouteGroupIDs = nil
			k.User = &service.User{ID: 7, Role: service.RoleUser, Status: service.StatusActive, AllowedGroups: []int64{gid116, gid200}}
		})
		require.Equal(t, http.StatusOK, code)
		require.NotContains(t, grpRaw, "DS-116")
		dataList := keyInfoList(t, grpBody["groups"])
		require.Len(t, dataList, 1)
		require.Equal(t, float64(gid200), keyInfoObj(t, dataList[0])["id"])

		// Main-site multi-group [200, 116]: /key omits 116 from route list.
		code, multiBody, multiRaw := f.call(t, "/v1/sub2api/key", f.handler.KeyInfo, func(k *service.APIKey) {
			k.GroupID = &gid200
			k.Group = g200
			k.RouteGroupIDs = []int64{gid200, gid116}
			k.User = &service.User{ID: 7, Role: service.RoleUser, Status: service.StatusActive, AllowedGroups: []int64{gid116, gid200}}
		})
		require.Equal(t, http.StatusOK, code)
		require.NotContains(t, multiRaw, "DS-116")
		multiGroups := keyInfoList(t, multiBody["groups"])
		require.Len(t, multiGroups, 1)
		require.Equal(t, float64(gid200), keyInfoObj(t, multiGroups[0])["id"])
	})

	t.Run("OpenAI WS turn refresh rejects main-site key bound to subsite_only group and allows subsite key", func(t *testing.T) {
		ctx := context.Background()
		gWS116 := &service.Group{
			ID: gid116, Name: "WS-116", Platform: service.PlatformOpenAI, Status: service.StatusActive,
			SubscriptionType: service.SubscriptionTypeStandard, SubsiteDistributable: true, SubsiteOnly: true,
		}
		mainWSKey := &service.APIKey{
			ID: 101, UserID: 1, Key: "ws-main-116", Status: service.StatusAPIKeyActive,
			GroupID: &gid116, Group: gWS116,
			User: &service.User{ID: 1, Status: service.StatusActive},
		}
		_, err := refreshOpenAIWSTurnBillingAPIKey(ctx, &h6WSLookupStub{key: mainWSKey}, mainWSKey)
		require.ErrorIs(t, err, errOpenAIWSGroupDisabled)

		subWSKey := &service.APIKey{
			ID: 102, UserID: 2, Key: "ws-sub-116", Status: service.StatusAPIKeyActive,
			GroupID: &gid116, Group: gWS116,
			User: &service.User{ID: 2, Status: service.StatusActive, SubsiteID: &subID},
		}
		refreshed, err := refreshOpenAIWSTurnBillingAPIKey(ctx, &h6WSLookupStub{key: subWSKey}, subWSKey)
		require.NoError(t, err)
		require.NotNil(t, refreshed)
	})
}

func TestChannelMonitorV1AndV2HideSubsiteOnlyFromMainSiteUsers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(11)
	gid116 := int64(116)
	gid200 := int64(200)

	g116 := service.Group{
		ID: gid116, Name: "DS-116", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true,
	}
	g200 := service.Group{
		ID: gid200, Name: "DS-200", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: false, Hydrated: true,
	}
	groupRepo := &subsiteOnlyHandlerGroupRepo{
		byID:   map[int64]*service.Group{gid116: &g116, gid200: &g200},
		active: []service.Group{g116, g200},
	}
	userRepo := &wlPlazaUserRepoStub{users: map[int64]*service.User{
		1: {ID: 1, Role: service.RoleUser, Status: service.StatusActive, AllowedGroups: []int64{gid116, gid200}},
		2: {ID: 2, Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &subID},
	}}
	subSvc := service.NewSubsiteService(&subsiteOnlyHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 9001, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		userSubsiteID: map[int64]*int64{
			2: &subID,
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: gid116, Name: "DS-116", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: gid200, Name: "DS-200", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			subID: {
				{SubsiteID: subID, GroupID: gid116, Enabled: true, RateMultiplier: 1.2, DisplayName: "Partner DS"},
				{SubsiteID: subID, GroupID: gid200, Enabled: true, RateMultiplier: 1.1},
			},
		},
	}, &config.Config{}, nil, nil, nil, nil)
	apiKeySvc := service.NewAPIKeyService(nil, userRepo, groupRepo, &wlPlazaUserSubRepoStub{}, &wlPlazaUserGroupRateRepoStub{}, nil, &config.Config{})
	apiKeySvc.SetSubsiteService(subSvc)

	// V1 Channel Monitor: main-site user only sees DS-200; subsite user sees DS-116 and DS-200.
	monitors := []*service.ChannelMonitor{
		{ID: 1, Name: "mon-116", Provider: service.MonitorProviderOpenAI, PrimaryModel: "deepseek-chat", GroupName: "DS-116", Enabled: true},
		{ID: 2, Name: "mon-200", Provider: service.MonitorProviderOpenAI, PrimaryModel: "deepseek-chat", GroupName: "DS-200", Enabled: true},
	}
	v1 := newTestChannelMonitorUserHandler(monitors, apiKeySvc)

	recMain := httptest.NewRecorder()
	cMain, _ := gin.CreateTestContext(recMain)
	cMain.Request = httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitors", nil)
	cMain.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
	cMain.Set(string(middleware.ContextKeyUserRole), service.RoleUser)
	v1.List(cMain)
	require.Equal(t, http.StatusOK, recMain.Code)
	require.NotContains(t, recMain.Body.String(), "DS-116")
	require.Contains(t, recMain.Body.String(), "DS-200")

	// V2 Channel Monitor scopeFilter: main-site user AllowedGroupIDs excludes 116; subsite user includes 116.
	v2 := &ChannelMonitorV2Handler{apiKeyService: apiKeySvc}
	filterMain := service.ChannelMonitorV2Filter{GroupIDs: []int64{gid116, gid200}}
	require.True(t, v2.scopeFilter(cMain, &filterMain, false))
	require.True(t, filterMain.RestrictGroups)
	require.Equal(t, []int64{gid200}, filterMain.AllowedGroupIDs)

	cSub, _ := gin.CreateTestContext(httptest.NewRecorder())
	cSub.Request = httptest.NewRequest(http.MethodGet, "/api/v1/channel-monitor-v2/snapshot", nil)
	cSub.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 2})
	cSub.Set(string(middleware.ContextKeyUserRole), service.RoleUser)
	filterSub := service.ChannelMonitorV2Filter{}
	require.True(t, v2.scopeFilter(cSub, &filterSub, false))
	require.True(t, filterSub.RestrictGroups)
	require.ElementsMatch(t, []int64{gid116, gid200}, filterSub.AllowedGroupIDs)
}
