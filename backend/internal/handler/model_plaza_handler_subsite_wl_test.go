//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type wlPlazaSettingRepoStub struct {
	service.SettingRepository
	values map[string]string
}

func (r *wlPlazaSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

type wlPlazaChannelRepoStub struct {
	service.ChannelRepository
}

func (r *wlPlazaChannelRepoStub) ListAll(_ context.Context) ([]service.Channel, error) {
	return nil, nil
}

type wlPlazaGroupRepoStub struct {
	service.GroupRepository
}

func (r *wlPlazaGroupRepoStub) ListActive(_ context.Context) ([]service.Group, error) {
	return nil, nil
}

type wlPlazaUserRepoStub struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *wlPlazaUserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.users[id]; ok && u != nil {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

type wlPlazaSubsiteRepoStub struct {
	service.SubsiteRepository
	subsites map[int64]*service.Subsite
}

func (r *wlPlazaSubsiteRepoStub) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if s, ok := r.subsites[id]; ok && s != nil {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *wlPlazaSubsiteRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *wlPlazaSubsiteRepoStub) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteUserGroupRate, error) {
	return nil, nil
}

type wlPlazaUserSubRepoStub struct {
	service.UserSubscriptionRepository
}

func (r *wlPlazaUserSubRepoStub) ListActiveByUserID(_ context.Context, _ int64) ([]service.UserSubscription, error) {
	return nil, nil
}

type wlPlazaUserGroupRateRepoStub struct {
	service.UserGroupRateRepository
}

func (r *wlPlazaUserGroupRateRepoStub) GetByUserID(_ context.Context, _ int64) (map[int64]float64, error) {
	return map[int64]float64{}, nil
}

func TestModelPlazaHandler_Get_SubsiteNeverLeaksMainDescription(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subWithCopyID := int64(81)
	subEmptyCopyID := int64(82)
	subEmptyUserID := int64(820)
	mainUserID := int64(800)

	settingRepo := &wlPlazaSettingRepoStub{
		values: map[string]string{
			service.SettingKeyModelPlazaEnabled:     "true",
			service.SettingKeyModelPlazaRequireAuth: "false",
			service.SettingKeyModelPlazaDescription: "Main Secret Brand Plaza — https://main.example.test",
		},
	}
	settingSvc := service.NewSettingService(settingRepo, &config.Config{})
	plazaSvc := service.NewModelPlazaService(&wlPlazaChannelRepoStub{}, &wlPlazaGroupRepoStub{}, nil, nil, nil)

	userRepo := &wlPlazaUserRepoStub{
		users: map[int64]*service.User{
			subEmptyUserID: {ID: subEmptyUserID, Email: "sub82@example.test", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &subEmptyCopyID},
			mainUserID:     {ID: mainUserID, Email: "main@example.test", Role: service.RoleUser, Status: service.StatusActive},
		},
	}
	subSvc := service.NewSubsiteService(&wlPlazaSubsiteRepoStub{
		subsites: map[int64]*service.Subsite{
			subWithCopyID:  {ID: subWithCopyID, OwnerUserID: 981, Status: service.SubsiteStatusActive, ModelPlazaDescription: "Sub81 Exclusive Copy"},
			subEmptyCopyID: {ID: subEmptyCopyID, OwnerUserID: 982, Status: service.SubsiteStatusActive, ModelPlazaDescription: ""},
		},
	}, &config.Config{}, nil, nil, nil, nil)

	apiKeySvc := service.NewAPIKeyService(nil, userRepo, nil, &wlPlazaUserSubRepoStub{}, &wlPlazaUserGroupRateRepoStub{}, nil, &config.Config{})
	apiKeySvc.SetSubsiteService(subSvc)

	h := NewModelPlazaHandler(plazaSvc, apiKeySvc, settingSvc, nil)

	call := func(userID int64, tenant *service.SubsiteTenant) modelPlazaResponse {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
		if tenant != nil {
			req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
		}
		c.Request = req
		if userID > 0 {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		}
		h.Get(c)
		require.Equal(t, http.StatusOK, w.Code)
		var env struct {
			Data modelPlazaResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		return env.Data
	}

	// 1. Main site anonymous & main user receive main-site description.
	mainResp := call(0, nil)
	require.Equal(t, "Main Secret Brand Plaza — https://main.example.test", mainResp.Description)
	require.False(t, mainResp.DescriptionIsSubsite)

	mainUserResp := call(mainUserID, nil)
	require.Equal(t, "Main Secret Brand Plaza — https://main.example.test", mainUserResp.Description)
	require.False(t, mainUserResp.DescriptionIsSubsite)

	// 2. Active subsite with custom description receives its own copy.
	tenantWithCopy := &service.SubsiteTenant{
		ID: subWithCopyID, Status: service.SubsiteStatusActive, Domain: "sub81.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		ModelPlazaDescription: "Sub81 Exclusive Copy",
	}
	subCopyResp := call(0, tenantWithCopy)
	require.Equal(t, "Sub81 Exclusive Copy", subCopyResp.Description)
	require.True(t, subCopyResp.DescriptionIsSubsite)

	// 3. Active subsite with EMPTY description MUST return "" (never leak main-site description).
	tenantEmpty := &service.SubsiteTenant{
		ID: subEmptyCopyID, Status: service.SubsiteStatusActive, Domain: "sub82.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		ModelPlazaDescription: "",
	}
	subEmptyResp := call(0, tenantEmpty)
	require.Empty(t, subEmptyResp.Description)
	require.False(t, subEmptyResp.DescriptionIsSubsite)

	// 4. Authenticated subsite user (even with nil tenant) whose subsite has empty description MUST return "".
	subUserResp := call(subEmptyUserID, nil)
	require.Empty(t, subUserResp.Description)
	require.False(t, subUserResp.DescriptionIsSubsite)

	// 5. Nil apiKeyService on active subsite with empty description ALSO returns "" (never leaks main description).
	hNoAPIKey := NewModelPlazaHandler(plazaSvc, nil, settingSvc, nil)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), tenantEmpty))
	hNoAPIKey.Get(c)
	require.Equal(t, http.StatusOK, w.Code)
	var env struct {
		Data modelPlazaResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Empty(t, env.Data.Description)
}
