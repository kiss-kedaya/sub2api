//go:build unit

package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAdminAuthMiddlewareBlocksActiveSubsiteWithNeutral404(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), &service.SubsiteTenant{
			ID:           55,
			Status:       service.SubsiteStatusActive,
			Domain:       "partner.example.org",
			DomainStatus: service.SubsiteDomainStatusActive,
		}))
		c.Next()
	})
	r.Use(gin.HandlerFunc(NewAdminAuthMiddleware(nil, nil, nil, nil, nil)))
	r.GET("/api/v1/admin/ping", func(c *gin.Context) {
		c.String(http.StatusOK, "pong")
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/ping", nil)
	req.Header.Set("x-api-key", "test-key-must-not-work")
	req.Header.Set("Authorization", "Bearer test-admin-tok")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.NotContains(t, w.Body.String(), "pong")
	require.NotContains(t, w.Body.String(), "admin")
}
