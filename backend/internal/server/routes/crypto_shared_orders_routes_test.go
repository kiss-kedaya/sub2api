package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSharedOrderUserRoutesEnforceKeyRotationGateOnlyOnCreate(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		Totp: config.TotpConfig{
			EncryptionKey:           strings.Repeat("a", 64),
			EncryptionKeyConfigured: true,
		},
	}
	r := gin.New()
	v1 := r.Group("/api/v1")
	cryptoHandler := handler.NewCryptoHandler(nil, nil, nil, nil, cfg)
	depositHandler := handler.NewCryptoDepositHandler(nil)

	jwtStub := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
		c.Next()
	})
	blockGate := middleware.KeyRotationGateMiddleware(func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "KEY_ROTATION_REQUIRED"})
	})
	RegisterCryptoRoutes(v1, cryptoHandler, depositHandler, jwtStub, blockGate, nil, nil)

	// POST /shared-orders MUST be blocked by KeyRotationGateMiddleware.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/crypto/shared-orders", strings.NewReader(`{"chain":"bsc","token":"USDT","amount":"50"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "KEY_ROTATION_REQUIRED")

	// Read-only GET /shared-orders/active and GET /shared-orders must bypass KeyRotationGateMiddleware.
	for _, path := range []string{"/api/v1/crypto/shared-orders/active", "/api/v1/crypto/shared-orders", "/api/v1/crypto/shared-orders/12"} {
		w2 := httptest.NewRecorder()
		req2 := httptest.NewRequest(http.MethodGet, path, nil)
		r.ServeHTTP(w2, req2)
		require.NotEqual(t, http.StatusForbidden, w2.Code, "read-only route %s must not be gated by key rotation", path)
	}
}

func TestSharedOrderAdminRoutesEnforce2FAOnWrites(t *testing.T) {
	t.Setenv("CRYPTO_INSTANCE_ENABLED", "true")
	t.Setenv("CRYPTO_ADMIN_USER_IDS", "1")
	t.Setenv("CRYPTO_ADMIN_ALLOW_HTTP", "true")
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		Totp: config.TotpConfig{
			EncryptionKey:           strings.Repeat("a", 64),
			EncryptionKeyConfigured: true,
		},
	}
	adminUser := &service.User{ID: 1, Role: service.RoleAdmin, Status: service.StatusActive, TotpEnabled: true}
	userRepo := &cryptoRouteUserRepo{user: adminUser}
	settingsRepo := &cryptoRouteSettingsRepo{values: map[string]string{service.SettingKeyTotpEnabled: "true"}}
	settingSvc := service.NewSettingService(settingsRepo, cfg)
	totpSvc := service.NewTotpService(userRepo, cryptoRouteEncryptor{}, &cryptoRouteTotpCache{}, settingSvc, nil, nil)

	cryptoHandler := handler.NewCryptoHandler(nil, settingSvc, nil, totpSvc, cfg)
	r := gin.New()
	admin := r.Group("/api/v1/admin")
	admin.Use(func(c *gin.Context) {
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(middleware.ContextKeySessionID, "sess-admin-1")
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
		c.Next()
	})
	RegisterCryptoAdminRoutes(admin, cryptoHandler)

	// POST /confirm without X-Crypto-TOTP / X-Crypto-Grant MUST be rejected by CryptoAdminSecurity.
	for _, path := range []string{
		"/api/v1/admin/crypto/shared-orders/10/confirm",
		"/api/v1/admin/crypto/shared-orders/10/cancel",
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer fake-admin-jwt")
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusOK, w.Code)
		require.True(t, w.Code == http.StatusForbidden || w.Code == http.StatusUnauthorized || w.Code == http.StatusBadRequest,
			"expected 2FA refusal on %s, got %d (%s)", path, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "CRYPTO_TOTP")
	}

	// GET /shared-orders does NOT require 2FA (reaches handler, returns 503 because nil service in this stub).
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/crypto/shared-orders", nil)
	req.Header.Set("Authorization", "Bearer fake-admin-jwt")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}
