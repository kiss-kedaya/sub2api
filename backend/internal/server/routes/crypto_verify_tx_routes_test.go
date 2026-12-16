//go:build unit

package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type cryptoVerifyTxHeavyRateSettings struct{ service.SettingRepository }

func (*cryptoVerifyTxHeavyRateSettings) GetValue(_ context.Context, key string) (string, error) {
	if key == service.SettingKeyPanelRateLimitSettings {
		return `{"enabled":true,"user_rpm":100,"heavy_rpm":1,"exempt_admin":false}`, nil
	}
	return "", service.ErrSettingNotFound
}

func TestCryptoVerifyDepositTxRouteEnforcesKeyRotationAndHeavyRateLimit(t *testing.T) {
	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		Totp: config.TotpConfig{
			EncryptionKey:           strings.Repeat("a", 64),
			EncryptionKeyConfigured: true,
		},
	}
	validBody := `{"chain":"bsc","tx_hash":"0x` + strings.Repeat("ab", 32) + `"}`

	t.Run("enforces KeyRotationGateMiddleware before reaching handler", func(t *testing.T) {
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

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/crypto/deposits/verify-tx", strings.NewReader(validBody))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "KEY_ROTATION_REQUIRED")
	})

	t.Run("attaches panelRateLimiter.Heavy() and returns 429 once heavy_rpm is exceeded", func(t *testing.T) {
		mr := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })

		settings := service.NewSettingService(&cryptoVerifyTxHeavyRateSettings{}, nil)
		panelRateLimiter := middleware.NewPanelRateLimiter(rdb, settings)

		r := gin.New()
		v1 := r.Group("/api/v1")
		cryptoHandler := handler.NewCryptoHandler(nil, settings, nil, nil, cfg)
		depositHandler := handler.NewCryptoDepositHandler(nil)
		jwtStub := middleware.JWTAuthMiddleware(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 88, Concurrency: 1})
			c.Set(string(middleware.ContextKeyUserRole), service.RoleUser)
			c.Set("auth_method", service.AuditAuthMethodJWT)
			c.Next()
		})
		passGate := middleware.KeyRotationGateMiddleware(func(c *gin.Context) { c.Next() })
		RegisterCryptoRoutes(v1, cryptoHandler, depositHandler, jwtStub, passGate, settings, panelRateLimiter)

		// First request passes Heavy (heavy_rpm=1) and reaches VerifyDepositTx (503 because nil service in stub).
		w1 := httptest.NewRecorder()
		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/crypto/deposits/verify-tx", strings.NewReader(validBody))
		req1.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w1, req1)
		require.Equal(t, http.StatusServiceUnavailable, w1.Code, "first request must pass Heavy limiter and hit handler")

		// Second request inside the same minute must be blocked by Heavy() with 429 + Retry-After.
		w2 := httptest.NewRecorder()
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/crypto/deposits/verify-tx", strings.NewReader(validBody))
		req2.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w2, req2)
		require.Equal(t, http.StatusTooManyRequests, w2.Code, "second request must be blocked by panelRateLimiter.Heavy()")
		require.NotEmpty(t, w2.Header().Get("Retry-After"))

		heavyKeys, err := rdb.Keys(context.Background(), "*heavy*").Result()
		require.NoError(t, err)
		require.NotEmpty(t, heavyKeys, "POST /crypto/deposits/verify-tx must record a heavy rate-limit bucket")
	})
}
