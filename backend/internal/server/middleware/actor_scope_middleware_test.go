//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestActorScopeMiddleware_PopulatesSubsiteOwnerScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &stubSubsiteOwnerRepo{
		byOwner: map[int64]*service.Subsite{
			42: {ID: 707, OwnerUserID: 42, Status: service.SubsiteStatusActive},
		},
	}
	svc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)

	r := gin.New()
	var captured service.ActorScope
	var capturedOK bool
	r.GET("/api/v1/subsite-admin/overview", func(c *gin.Context) {
		c.Set(string(ContextKeyUser), AuthSubject{UserID: 42})
		c.Set(string(ContextKeyUserRole), service.RoleUser)
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Next()
	}, gin.HandlerFunc(NewSubsiteOwnerAuthMiddleware(svc)), func(c *gin.Context) {
		captured, capturedOK = service.ActorScopeFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, capturedOK)
	require.True(t, captured.IsSubsiteOwner())
	require.Equal(t, int64(42), captured.ActorUserID)
	enforcedID, ok := captured.EnforcedSubsiteID()
	require.True(t, ok)
	require.Equal(t, int64(707), enforcedID)
	require.False(t, captured.CanReadGlobal())
	require.False(t, captured.CanViewOpsCost())
	require.False(t, captured.CanAccessPlatformInfra())
	require.False(t, captured.CanForceRefund())
}

func TestActorScopeMiddleware_PopulatesAdminRoles(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("primary admin JWT gets super_admin scope", func(t *testing.T) {
		cfg := &config.Config{JWT: config.JWTConfig{Secret: "actor-scope-test-signing-key", ExpireHour: 1}}
		u := &service.User{ID: PrimaryAdminUserID, Email: "root@example.test", Role: service.RoleAdmin, Status: service.StatusActive}
		repo := &stubUserRepo{getByID: func(context.Context, int64) (*service.User, error) { return u, nil }}
		auth := service.NewAuthService(nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
		users := service.NewUserService(repo, nil, nil, nil)
		token, err := auth.GenerateToken(context.Background(), u)
		require.NoError(t, err)

		r := gin.New()
		var got service.ActorScope
		var ok bool
		r.GET("/api/v1/admin/dashboard/stats", gin.HandlerFunc(NewAdminAuthMiddleware(auth, users, nil, nil, cfg)), func(c *gin.Context) {
			got, ok = service.ActorScopeFromContext(c.Request.Context())
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/dashboard/stats", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.True(t, ok)
		require.True(t, got.IsSuperAdmin())
		require.True(t, got.CanReadGlobal())
		require.True(t, got.CanViewOpsCost())
		require.True(t, got.CanAccessPlatformInfra())
		require.True(t, got.CanForceRefund())
	})

	t.Run("secondary observer admin JWT gets account_owner fail-closed scope", func(t *testing.T) {
		cfg := &config.Config{JWT: config.JWTConfig{Secret: "actor-scope-test-signing-key", ExpireHour: 1}}
		u := &service.User{ID: 7, Email: "observer@example.test", Role: service.RoleAdmin, Status: service.StatusActive}
		repo := &stubUserRepo{getByID: func(context.Context, int64) (*service.User, error) { return u, nil }}
		auth := service.NewAuthService(nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
		users := service.NewUserService(repo, nil, nil, nil)
		token, err := auth.GenerateToken(context.Background(), u)
		require.NoError(t, err)

		r := gin.New()
		var got service.ActorScope
		var ok bool
		r.GET("/api/v1/admin/dashboard/stats", gin.HandlerFunc(NewAdminAuthMiddleware(auth, users, nil, nil, cfg)), func(c *gin.Context) {
			got, ok = service.ActorScopeFromContext(c.Request.Context())
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/dashboard/stats", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.True(t, ok)
		require.True(t, got.IsAccountOwner())
		require.Equal(t, int64(7), got.ActorUserID)
		require.False(t, got.CanReadGlobal())
		require.False(t, got.CanViewOpsCost())
		require.False(t, got.CanAccessPlatformInfra())
		require.False(t, got.CanForceRefund())
	})

	t.Run("setAdminActorScope maps scoped_admin_key and legacy admin key conservatively", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage", nil)
		c.Set("auth_method", service.AuditAuthMethodScopedAdminAPIKey)
		setAdminActorScope(c, PrimaryAdminUserID)
		got, ok := service.ActorScopeFromContext(c.Request.Context())
		require.True(t, ok)
		require.True(t, got.IsScopedAdminKey())
		require.True(t, got.CanReadGlobal())
		require.False(t, got.CanViewOpsCost())
		require.False(t, got.CanAccessPlatformInfra())
		require.False(t, got.CanForceRefund())

		c2, _ := gin.CreateTestContext(httptest.NewRecorder())
		c2.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/dashboard/stats", nil)
		c2.Set("auth_method", service.AuditAuthMethodAdminAPIKey)
		setAdminActorScope(c2, PrimaryAdminUserID)
		got2, ok2 := service.ActorScopeFromContext(c2.Request.Context())
		require.True(t, ok2)
		require.True(t, got2.IsSuperAdmin())
		require.False(t, got2.CanForceRefund(), "legacy admin API key must never hold force-refund capability")
	})
}
