//go:build unit

package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAdminAndPluginUIRoutesBlockActiveSubsiteBeforeAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var adminAuthCalls int
	countingAdminAuth := middleware.AdminAuthMiddleware(func(c *gin.Context) {
		adminAuthCalls++
		c.AbortWithStatus(http.StatusUnauthorized)
	})
	noopAudit := middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	noopJWT := middleware.JWTAuthMiddleware(func(c *gin.Context) { c.Next() })
	noopStepUp := middleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() })

	var tenant *service.SubsiteTenant
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if tenant != nil {
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
		}
		c.Next()
	})
	v1 := r.Group("/api/v1")
	h := &handler.Handlers{
		Admin: &handler.AdminHandlers{
			Plugin: &adminhandler.PluginHandler{},
		},
	}
	RegisterAdminRoutes(v1, h, countingAdminAuth, noopAudit, noopStepUp, stepUpRouteSettings(map[string]string{}), nil)
	RegisterPaymentRoutes(
		v1,
		&handler.PaymentHandler{}, &handler.PaymentWebhookHandler{}, &adminhandler.PaymentHandler{},
		noopJWT, countingAdminAuth, noopAudit, noopStepUp, nil, stepUpRouteSettings(map[string]string{}), nil,
	)

	// Active subsite must get neutral 404 before adminAuth is invoked.
	tenant = &service.SubsiteTenant{
		ID:           77,
		Status:       service.SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: service.SubsiteDomainStatusActive,
	}
	for _, target := range []string{
		"/api/v1/admin/users",
		"/api/v1/admin/plugins/1/config",
		"/api/v1/admin/payment/providers",
		"/api/v1/plugin-ui/tok/index.html",
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		require.Equal(t, http.StatusNotFound, w.Code, "target=%s must return neutral 404 on active subsite", target)
		require.NotContains(t, w.Body.String(), "admin")
	}
	require.Zero(t, adminAuthCalls, "MainSiteOnlyMiddleware must abort before adminAuth / probe monitor")

	// Main-site request reaches adminAuth normally (returning 401 from stub).
	tenant = nil
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/users", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Equal(t, 1, adminAuthCalls)
}

func TestPluginConfigReadEnforcesStepUp(t *testing.T) {
	var gated []string
	router := buildFullAdminRouteTree(t, stepUpRecordingProbe(&gated))

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/plugins/1/config", nil))
	require.Contains(t, gated, "/api/v1/admin/plugins/1/config",
		"GET /api/v1/admin/plugins/:id/config returns decrypted secrets and must enforce step-up")
}
