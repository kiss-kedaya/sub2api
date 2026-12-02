//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestParseCustomEndpointsPreservesMinRecharge(t *testing.T) {
	items := dto.ParseCustomEndpoints(`[
		{"name":"public","endpoint":"https://public.example.com","description":"","min_recharge":0},
		{"name":"legacy","endpoint":"https://legacy.example.com","description":""}
	]`)

	require.Len(t, items, 2)
	require.NotNil(t, items[0].MinRecharge)
	require.Equal(t, 0.0, *items[0].MinRecharge)
	require.Nil(t, items[1].MinRecharge)
}

func TestFilterCustomEndpointsByRecharge(t *testing.T) {
	zero := 0.0
	fiveHundred := 500.0
	twoThousand := 2000.0

	endpoints := []dto.CustomEndpoint{
		{Name: "public", Endpoint: "https://public.example.com", MinRecharge: &zero},
		{Name: "legacy", Endpoint: "https://legacy.example.com"},
		{Name: "mid", Endpoint: "https://mid.example.com", MinRecharge: &fiveHundred},
		{Name: "vip", Endpoint: "https://vip.example.com", MinRecharge: &twoThousand},
	}

	t.Run("zero recharge only sees endpoints open to everyone", func(t *testing.T) {
		got := filterCustomEndpointsByRecharge(endpoints, 0)
		require.Len(t, got, 1)
		require.Equal(t, "public", got[0].Name)
	})

	t.Run("partial recharge unlocks the matching tier", func(t *testing.T) {
		got := filterCustomEndpointsByRecharge(endpoints, 600)
		require.Len(t, got, 2)
		require.Equal(t, []string{"public", "mid"}, []string{got[0].Name, got[1].Name})
	})

	t.Run("legacy endpoint without threshold keeps the historical default", func(t *testing.T) {
		got := filterCustomEndpointsByRecharge(endpoints, service.CustomEndpointRechargeThreshold)
		require.Len(t, got, 3)
		require.Equal(t, []string{"public", "legacy", "mid"}, []string{got[0].Name, got[1].Name, got[2].Name})
	})

	t.Run("high recharge sees every endpoint in configured order", func(t *testing.T) {
		got := filterCustomEndpointsByRecharge(endpoints, 100000)
		require.Len(t, got, 4)
		require.Equal(t, []string{"public", "legacy", "mid", "vip"}, []string{got[0].Name, got[1].Name, got[2].Name, got[3].Name})
	})

	t.Run("empty input returns a non-nil empty slice", func(t *testing.T) {
		got := filterCustomEndpointsByRecharge(nil, 0)
		require.NotNil(t, got)
		require.Empty(t, got)
	})
}

type customEndpointsSettingRepoStub struct {
	service.SettingRepository
	values map[string]string
}

func (r *customEndpointsSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	return r.values[key], nil
}

type customEndpointsUserRepoStub struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *customEndpointsUserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

func (r *customEndpointsUserRepoStub) GetUserAvatar(_ context.Context, _ int64) (*service.UserAvatar, error) {
	return nil, nil
}

func TestSettingHandler_GetCustomEndpoints_SubsiteIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subsiteID := int64(42)
	mainUserID := int64(100)
	subUserID := int64(200)

	settingRepo := &customEndpointsSettingRepoStub{
		values: map[string]string{
			service.SettingKeyCustomEndpoints: `[{"name":"LA Accelerated Node","endpoint":"https://edge.main.example.com","description":"Fast route","min_recharge":0}]`,
		},
	}
	userRepo := &customEndpointsUserRepoStub{
		users: map[int64]*service.User{
			mainUserID: {ID: mainUserID, Email: "main@example.com", Role: service.RoleUser, Status: service.StatusActive, TotalRecharged: 500},
			subUserID:  {ID: subUserID, Email: "sub@partner.example.com", Role: service.RoleUser, Status: service.StatusActive, TotalRecharged: 500, SubsiteID: &subsiteID},
		},
	}

	settingSvc := service.NewSettingService(settingRepo, &config.Config{})
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	h := NewSettingHandler(settingSvc, "test")
	h.SetUserService(userSvc)

	callEndpoint := func(userID int64, tenant *service.SubsiteTenant) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/user/custom-endpoints", nil)
		if tenant != nil {
			req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
		}
		c.Request = req
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		h.GetCustomEndpoints(c)
		return w
	}

	parseItems := func(w *httptest.ResponseRecorder) []dto.CustomEndpoint {
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var envelope struct {
			Data []dto.CustomEndpoint `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
		return envelope.Data
	}

	// 1. Main-site user on main domain sees configured custom endpoints + Vary: Host.
	wMain := callEndpoint(mainUserID, nil)
	require.Contains(t, wMain.Header().Get("Vary"), "Host")
	mainItems := parseItems(wMain)
	require.Len(t, mainItems, 1)
	require.Equal(t, "https://edge.main.example.com", mainItems[0].Endpoint)

	// 2. Active subsite domain MUST return [] (never leak main-site custom endpoints).
	tenant := &service.SubsiteTenant{
		ID:           subsiteID,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.net",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Partner",
	}
	wSubTenant := callEndpoint(mainUserID, tenant)
	require.Contains(t, wSubTenant.Header().Get("Vary"), "Host")
	require.Empty(t, parseItems(wSubTenant))
	require.NotContains(t, wSubTenant.Body.String(), "edge.main.example.com")

	// 3. Subsite-attributed user even without tenant context MUST also return [].
	wSubUser := callEndpoint(subUserID, nil)
	require.Empty(t, parseItems(wSubUser))
	require.NotContains(t, wSubUser.Body.String(), "edge.main.example.com")
}
