//go:build unit

package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type m1RouteTestSubsiteRepo struct {
	*routeTestSubsiteRepo
}

func (r *m1RouteTestSubsiteRepo) UpdateSubsiteTicketStatus(_ context.Context, subsiteID, _ int64, ticketID int64, status string) (*ticket.Ticket, error) {
	return &ticket.Ticket{ID: ticketID, SubsiteID: &subsiteID, Status: status}, nil
}

func TestSubsiteAdminM1Routes_RegistrationAndStepUpEnforcement(t *testing.T) {
	gin.SetMode(gin.TestMode)

	owner := &service.User{
		ID:          101,
		Email:       "owner@example.test",
		Role:        service.RoleUser,
		Status:      service.StatusActive,
		TotpEnabled: true,
		Concurrency: 5,
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-jwt-secret-32bytes-long!!!",
			AccessTokenExpireMinutes: 60,
		},
	}
	userRepo := &routeTestUserRepo{users: map[int64]*service.User{owner.ID: owner}}
	authSvc := service.NewAuthService(nil, userRepo, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	jwtMW := middleware.NewJWTAuthMiddleware(authSvc, userSvc, nil, nil)

	subRepo := &m1RouteTestSubsiteRepo{
		routeTestSubsiteRepo: &routeTestSubsiteRepo{
			subsite: &service.Subsite{
				ID:          77,
				OwnerUserID: owner.ID,
				Status:      service.SubsiteStatusActive,
				SiteName:    "M1 Route Sub",
			},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, newRouteTestSubsiteEnabledSettingService(cfg), nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)

	allowStepUp := false
	stepUpMW := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) {
		if !allowStepUp {
			middleware.AbortWithError(c, http.StatusForbidden, "STEP_UP_REQUIRED", "Step-up verification required")
			return
		}
		c.Next()
	})
	ownerAuthMW := middleware.NewSubsiteOwnerAuthMiddleware(subSvc)

	h := &handler.Handlers{
		SubsiteAdmin: handler.ProvideSubsiteAdminHandler(consoleSvc, nil),
	}
	r := gin.New()
	v1 := r.Group("/api/v1")
	RegisterSubsiteAdminRoutes(v1, h, jwtMW, nil, ownerAuthMW, stepUpMW, nil)

	token, err := authSvc.GenerateToken(context.Background(), owner)
	require.NoError(t, err)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		r.ServeHTTP(w, req)
		return w
	}

	stepUpCases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/subsite-admin/usage/export", nil},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/1/duplicate", map[string]any{}},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/batch", map[string]any{"ids": []int64{1}, "action": "enable"}},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/groups/1/duplicate", map[string]any{}},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/groups/batch", map[string]any{"ids": []int64{1}, "action": "enable"}},
		{http.MethodPost, "/api/v1/subsite-admin/users/batch", map[string]any{"ids": []int64{1}, "action": "enable"}},
		{http.MethodPost, "/api/v1/subsite-admin/redeem-codes/batch-revoke", map[string]any{"ids": []int64{1}}},
		{http.MethodPost, "/api/v1/subsite-admin/bonus-redeem-codes/batch-revoke", map[string]any{"ids": []int64{1}}},
		{http.MethodPost, "/api/v1/subsite-admin/affiliate-user-rates/batch", map[string]any{"user_ids": []int64{1}, "action": "clear"}},
	}
	for _, tc := range stepUpCases {
		w := doReq(tc.method, tc.path, tc.body)
		require.Equal(t, http.StatusForbidden, w.Code, "expected stepUp 403 on %s %s", tc.method, tc.path)
		require.Contains(t, w.Body.String(), "STEP_UP_REQUIRED", tc.path)
	}

	// Non-step-up routes (tickets/batch, announcements/batch, usage/users, usage/groups) must not be blocked by stepUp.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/subsite-admin/tickets/batch", map[string]any{"ids": []int64{1}, "action": "resolve"}},
		{http.MethodPost, "/api/v1/subsite-admin/announcements/batch", map[string]any{"ids": []int64{1}, "action": "enable"}},
	} {
		w := doReq(tc.method, tc.path, tc.body)
		require.NotEqual(t, http.StatusForbidden, w.Code, "non-stepUp route %s must not return 403 STEP_UP_REQUIRED", tc.path)
	}
}
