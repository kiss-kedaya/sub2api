//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type subsiteOnlyMWGroupRepo struct {
	service.GroupRepository
	byID map[int64]*service.Group
}

func (r *subsiteOnlyMWGroupRepo) GetByID(_ context.Context, id int64) (*service.Group, error) {
	if g, ok := r.byID[id]; ok && g != nil {
		cp := *g
		return &cp, nil
	}
	return nil, service.ErrGroupNotFound
}

func (r *subsiteOnlyMWGroupRepo) GetByIDLite(ctx context.Context, id int64) (*service.Group, error) {
	return r.GetByID(ctx, id)
}

type subsiteOnlyMWSubsiteRepo struct {
	service.SubsiteRepository
	subsites     map[int64]*service.Subsite
	groupConfigs map[int64][]service.SubsiteGroupConfig
	distGroups   []service.SubsiteDistributableGroup
}

func (r *subsiteOnlyMWSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if s, ok := r.subsites[id]; ok && s != nil {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *subsiteOnlyMWSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, id int64) ([]service.SubsiteGroupConfig, error) {
	return append([]service.SubsiteGroupConfig(nil), r.groupConfigs[id]...), nil
}

func (r *subsiteOnlyMWSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *subsiteOnlyMWSubsiteRepo) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func TestAPIKeyAuthSubsiteOnlySingleAndMultiGroupEnforcement(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subID := int64(11)
	gid116 := int64(116)
	gid117 := int64(117)
	gid200 := int64(200)
	teamMainID := int64(80)

	g116 := &service.Group{
		ID: gid116, Name: "DS-116", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true,
	}
	g117 := &service.Group{
		ID: gid117, Name: "DS-117", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: true, Hydrated: true,
	}
	g200 := &service.Group{
		ID: gid200, Name: "DS-200", Platform: service.PlatformDeepseek, Status: service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0,
		SubsiteDistributable: true, SubsiteOnly: false, Hydrated: true,
	}

	keys := map[string]*service.APIKey{
		"main-single-116": {
			ID: 1, UserID: 10, Key: "main-single-116", Status: service.StatusActive,
			GroupID: &gid116, Group: g116,
			User: &service.User{ID: 10, Role: service.RoleUser, Status: service.StatusActive, Balance: 50},
		},
		"main-multi-promote": {
			ID: 2, UserID: 10, Key: "main-multi-promote", Status: service.StatusActive,
			GroupID: &gid116, Group: g116, RouteGroupIDs: []int64{gid116, gid200},
			User: &service.User{ID: 10, Role: service.RoleUser, Status: service.StatusActive, Balance: 50},
		},
		"main-multi-all-subsite-only": {
			ID: 3, UserID: 10, Key: "main-multi-all-subsite-only", Status: service.StatusActive,
			GroupID: &gid116, Group: g116, RouteGroupIDs: []int64{gid116, gid117},
			User: &service.User{ID: 10, Role: service.RoleUser, Status: service.StatusActive, Balance: 50},
		},
		"main-team-116": {
			ID: 4, UserID: 10, TeamID: &teamMainID, Key: "main-team-116", Status: service.StatusActive,
			GroupID: &gid116, Group: g116,
			User:       &service.User{ID: 10, Role: service.RoleUser, Status: service.StatusActive, Balance: 50},
			Team:       &service.APIKeyTeamContext{ID: teamMainID, Status: service.TeamStatusActive, Balance: 100},
			TeamMember: &service.APIKeyTeamMemberContext{ID: 1, Status: service.TeamMemberStatusActive},
		},
		"subsite-single-116": {
			ID: 5, UserID: 20, Key: "subsite-single-116", Status: service.StatusActive,
			GroupID: &gid116, Group: g116,
			User: &service.User{ID: 20, Role: service.RoleUser, Status: service.StatusActive, Balance: 50, SubsiteID: &subID},
		},
	}

	apiKeyRepo := &stubApiKeyRepo{
		getByKey: func(_ context.Context, raw string) (*service.APIKey, error) {
			k, ok := keys[raw]
			if !ok {
				return nil, service.ErrAPIKeyNotFound
			}
			cp := *k
			if k.Group != nil {
				g := *k.Group
				cp.Group = &g
			}
			if k.User != nil {
				u := *k.User
				cp.User = &u
			}
			if k.Team != nil {
				tm := *k.Team
				cp.Team = &tm
			}
			if len(k.RouteGroupIDs) > 0 {
				cp.RouteGroupIDs = append([]int64(nil), k.RouteGroupIDs...)
			}
			return &cp, nil
		},
	}
	groupRepo := &subsiteOnlyMWGroupRepo{byID: map[int64]*service.Group{
		gid116: g116, gid117: g117, gid200: g200,
	}}
	subSvc := service.NewSubsiteService(&subsiteOnlyMWSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 9001, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: gid116, Name: "DS-116", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			subID: {{SubsiteID: subID, GroupID: gid116, Enabled: true, RateMultiplier: 1.2}},
		},
	}, &config.Config{}, nil, nil, nil, nil)

	cfg := &config.Config{RunMode: config.RunModeStandard}
	apiKeySvc := service.NewAPIKeyService(apiKeyRepo, nil, groupRepo, nil, nil, nil, cfg)
	apiKeySvc.SetSubsiteService(subSvc)

	middlewares := []struct {
		name string
		mw   gin.HandlerFunc
	}{
		{name: "standard", mw: gin.HandlerFunc(NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg))},
		{name: "google", mw: APIKeyAuthWithSubscriptionGoogle(apiKeySvc, nil, cfg)},
	}

	for _, m := range middlewares {
		t.Run(m.name, func(t *testing.T) {
			var captured *service.APIKey
			r := gin.New()
			r.Use(m.mw)
			r.POST("/v1/messages", func(c *gin.Context) {
				captured, _ = GetAPIKeyFromContext(c)
				c.Status(http.StatusOK)
			})

			call := func(key string) *httptest.ResponseRecorder {
				captured = nil
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				req.Header.Set("x-api-key", key)
				req.Header.Set("x-goog-api-key", key)
				r.ServeHTTP(w, req)
				return w
			}

			// 1. Main-site single-group key -> 403 GROUP_DISABLED, zero "subsite" leak.
			w1 := call("main-single-116")
			require.Equal(t, http.StatusForbidden, w1.Code)
			require.NotContains(t, strings.ToLower(w1.Body.String()), "subsite")

			// 2. Main-site multi-group [116(subsite_only), 200(active)] -> 200 OK promoted to 200, 116 pruned.
			w2 := call("main-multi-promote")
			require.Equal(t, http.StatusOK, w2.Code)
			require.NotNil(t, captured)
			require.NotNil(t, captured.GroupID)
			require.Equal(t, gid200, *captured.GroupID)
			require.Equal(t, []int64{gid200}, captured.CandidateGroupIDs())

			// 3. Main-site multi-group [116, 117] (all subsite_only) -> 403 GROUP_DISABLED.
			w3 := call("main-multi-all-subsite-only")
			require.Equal(t, http.StatusForbidden, w3.Code)
			require.NotContains(t, strings.ToLower(w3.Body.String()), "subsite")

			// 4. Main-site team key bound to 116 -> 403 GROUP_DISABLED.
			w4 := call("main-team-116")
			require.Equal(t, http.StatusForbidden, w4.Code)
			require.NotContains(t, strings.ToLower(w4.Body.String()), "subsite")

			// 5. Subsite user key bound to 116 -> 200 OK!
			w5 := call("subsite-single-116")
			require.Equal(t, http.StatusOK, w5.Code)
			require.NotNil(t, captured)
			require.NotNil(t, captured.GroupID)
			require.Equal(t, gid116, *captured.GroupID)
		})
	}
}

func TestAPIKeyAuthRevalidatorRejectsMidFlightSubsiteOnlyFlip(t *testing.T) {
	gid := int64(116)
	var subsiteOnlyFlag atomic.Bool

	buildKey := func() *service.APIKey {
		return &service.APIKey{
			ID: 42, UserID: 10, Key: "reval-key-116", Status: service.StatusActive,
			GroupID: &gid,
			Group: &service.Group{
				ID: gid, Name: "DS-116", Platform: service.PlatformDeepseek,
				Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard,
				SubsiteOnly: subsiteOnlyFlag.Load(), Hydrated: true,
			},
			User: &service.User{ID: 10, Role: service.RoleUser, Status: service.StatusActive, Balance: 50},
		}
	}

	initial := buildKey()
	reval := newAPIKeyAuthRevalidatorWithOptions(
		func(_ context.Context, _ string) (*service.APIKey, error) {
			return buildKey(), nil
		},
		nil,
		initial.Key,
		"127.0.0.1",
		initial,
		false,
	)

	// Before flip: allowed.
	_, err := reval(context.Background())
	require.NoError(t, err)

	// Admin flips group #116 to subsite_only=true mid-flight: revalidator rejects identically to inactive.
	subsiteOnlyFlag.Store(true)
	_, err = reval(context.Background())
	require.Error(t, err)
	require.Contains(t, err.Error(), "已停用")
	require.NotContains(t, strings.ToLower(err.Error()), "subsite")
}
