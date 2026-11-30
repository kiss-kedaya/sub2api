//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubUAKAuthenticator struct {
	key *service.UserPersonalAPIKey
}

func (s *stubUAKAuthenticator) Authenticate(_ context.Context, _, _ string) (*service.UserPersonalAPIKey, error) {
	return s.key, nil
}

func TestJWTAuthAndPersonalAPIKey_ForbidAdminLoginOnActiveSubsite(t *testing.T) {
	gin.SetMode(gin.TestMode)

	adminUser := &service.User{
		ID:          1,
		Email:       "admin@example.com",
		Role:        service.RoleAdmin,
		Status:      service.StatusActive,
		Concurrency: 5,
	}
	regularUser := &service.User{
		ID:          2,
		Email:       "user@example.com",
		Role:        service.RoleUser,
		Status:      service.StatusActive,
		Concurrency: 5,
	}
	subsiteID := int64(42)
	regularUser.SubsiteID = &subsiteID
	mainSiteUser := &service.User{
		ID:          3,
		Email:       "main@example.com",
		Role:        service.RoleUser,
		Status:      service.StatusActive,
		Concurrency: 5,
	}
	otherSubsiteID := int64(99)
	otherSubsiteUser := &service.User{
		ID:          4,
		Email:       "other@example.com",
		Role:        service.RoleUser,
		Status:      service.StatusActive,
		Concurrency: 5,
		SubsiteID:   &otherSubsiteID,
	}

	subsiteCtxMiddleware := func(active bool) gin.HandlerFunc {
		return func(c *gin.Context) {
			if active {
				ctx := service.WithSubsiteTenant(c.Request.Context(), &service.SubsiteTenant{
					ID:           42,
					OwnerUserID:  999,
					Status:       service.SubsiteStatusActive,
					Domain:       "sub42.example.test",
					DomainStatus: service.SubsiteDomainStatusActive,
				})
				c.Request = c.Request.WithContext(ctx)
			}
			c.Next()
		}
	}

	cfg := &config.Config{}
	cfg.JWT.Secret = "test-jwt-secret-32bytes-long!!!"
	cfg.JWT.AccessTokenExpireMinutes = 60

	userRepo := &stubJWTUserRepo{users: map[int64]*service.User{
		adminUser.ID:        adminUser,
		regularUser.ID:      regularUser,
		mainSiteUser.ID:     mainSiteUser,
		otherSubsiteUser.ID: otherSubsiteUser,
	}}
	authSvc := service.NewAuthService(nil, userRepo, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	jwtMW := NewJWTAuthMiddleware(authSvc, userSvc, nil, nil)

	adminToken, err := authSvc.GenerateToken(context.Background(), adminUser)
	require.NoError(t, err)
	userToken, err := authSvc.GenerateToken(context.Background(), regularUser)
	require.NoError(t, err)
	mainUserToken, err := authSvc.GenerateToken(context.Background(), mainSiteUser)
	require.NoError(t, err)
	otherSubToken, err := authSvc.GenerateToken(context.Background(), otherSubsiteUser)
	require.NoError(t, err)

	// 1. JWT: admin rejected on active subsite with 403 ADMIN_SUBSITE_LOGIN_FORBIDDEN
	rSub := gin.New()
	rSub.Use(subsiteCtxMiddleware(true), gin.HandlerFunc(jwtMW))
	rSub.GET("/api/v1/user/profile", func(c *gin.Context) { c.Status(http.StatusOK) })

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/user/profile", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rSub.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), `"code":"ADMIN_SUBSITE_LOGIN_FORBIDDEN"`)

	// 1b. JWT: main-site user rejected on active subsite with 403 SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/user/profile", nil)
	req.Header.Set("Authorization", "Bearer "+mainUserToken)
	rSub.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), `"code":"SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN"`)

	// 1c. JWT: cross-subsite user rejected on active subsite with 403 SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/user/profile", nil)
	req.Header.Set("Authorization", "Bearer "+otherSubToken)
	rSub.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), `"code":"SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN"`)

	// 2. JWT: matching subsite user allowed on active subsite
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/user/profile", nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	rSub.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// 3. JWT: admin and main-site user still allowed on main platform
	rMain := gin.New()
	rMain.Use(subsiteCtxMiddleware(false), gin.HandlerFunc(jwtMW))
	rMain.GET("/api/v1/user/profile", func(c *gin.Context) { c.Status(http.StatusOK) })

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/user/profile", nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rMain.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/user/profile", nil)
	req.Header.Set("Authorization", "Bearer "+mainUserToken)
	rMain.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// 4. Personal API key (uak_): admin and main-site user rejected on active subsite with exact codes
	uakSvc := &stubUAKAuthenticator{
		key: &service.UserPersonalAPIKey{
			UserID:    adminUser.ID,
			KeyPrefix: "uak_test",
		},
	}
	uakMW := jwtAuthWithPersonalKey(authSvc, userSvc, nil, nil, nil, uakSvc, nil)
	rUAK := gin.New()
	rUAK.Use(subsiteCtxMiddleware(true), uakMW)
	rUAK.GET("/api/v1/keys", func(c *gin.Context) { c.Status(http.StatusOK) })

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/keys", nil)
	req.Header.Set("Authorization", "Bearer uak_"+strings.Repeat("a", 64))
	rUAK.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), `"code":"ADMIN_SUBSITE_LOGIN_FORBIDDEN"`)

	uakSvc.key.UserID = mainSiteUser.ID
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/keys", nil)
	req.Header.Set("Authorization", "Bearer uak_"+strings.Repeat("a", 64))
	rUAK.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), `"code":"SUBSITE_MAIN_ACCOUNT_LOGIN_FORBIDDEN"`)

	uakSvc.key.UserID = otherSubsiteUser.ID
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/keys", nil)
	req.Header.Set("Authorization", "Bearer uak_"+strings.Repeat("a", 64))
	rUAK.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), `"code":"SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN"`)

	uakSvc.key.UserID = regularUser.ID
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/keys", nil)
	req.Header.Set("Authorization", "Bearer uak_"+strings.Repeat("a", 64))
	rUAK.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
}
