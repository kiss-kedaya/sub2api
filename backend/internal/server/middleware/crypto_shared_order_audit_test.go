package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCryptoSharedOrderAdminAuditActionsAndReadOnlyGuard(t *testing.T) {
	const (
		confirmRoute = "POST /api/v1/admin/crypto/shared-orders/:id/confirm"
		cancelRoute  = "POST /api/v1/admin/crypto/shared-orders/:id/cancel"
	)
	require.Equal(t, "admin.crypto.shared_order.manual_confirm", auditActionOverrides[confirmRoute])
	require.Equal(t, "admin.crypto.shared_order.cancel", auditActionOverrides[cancelRoute])
	require.NotContains(t, auditBodyOmittedRoutes, confirmRoute)
	require.NotContains(t, auditBodyOmittedRoutes, cancelRoute)

	gin.SetMode(gin.TestMode)
	capture := &auditCaptureRepository{}
	audit := service.NewAuditLogService(capture, nil)
	audit.Start()
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(string(ContextKeyUser), AuthSubject{UserID: 41})
		c.Set(string(ContextKeyUserRole), service.RoleAdmin)
		c.Next()
	})
	router.Use(gin.HandlerFunc(NewAuditLogMiddleware(audit)))
	router.POST("/api/v1/admin/crypto/shared-orders/:id/confirm", func(c *gin.Context) { c.Status(http.StatusOK) })
	router.POST("/api/v1/admin/crypto/shared-orders/:id/cancel", func(c *gin.Context) { c.Status(http.StatusOK) })

	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/admin/crypto/shared-orders/99/confirm",
		bytes.NewBufferString(`{"tx_hash":"0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","note":"manual verify"}`))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("X-Crypto-TOTP", "654321")
	router.ServeHTTP(httptest.NewRecorder(), req1)

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/admin/crypto/shared-orders/99/cancel",
		bytes.NewBufferString(`{"note":"admin cancelled"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Crypto-TOTP", "654321")
	router.ServeHTTP(httptest.NewRecorder(), req2)
	audit.Stop()

	require.Len(t, capture.logs, 2)
	require.Equal(t, "admin.crypto.shared_order.manual_confirm", capture.logs[0].Action)
	require.NotContains(t, capture.logs[0].RequestBody, "654321")
	require.Equal(t, "admin.crypto.shared_order.cancel", capture.logs[1].Action)

	t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
	t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", "")
	require.True(t, cryptoTestModeRouteAllowed(http.MethodGet, "/api/v1/admin/crypto/shared-orders"))
	require.False(t, cryptoTestModeRouteAllowed(http.MethodPost, "/api/v1/admin/crypto/shared-orders/99/confirm"))
	require.False(t, cryptoTestModeRouteAllowed(http.MethodPost, "/api/v1/admin/crypto/shared-orders/99/cancel"))
}
