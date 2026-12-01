//go:build unit

package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRegisterSubsiteAdminRoutes_MountsTicketAttachmentEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	sub := &service.Subsite{ID: 77, OwnerUserID: 101, Status: service.SubsiteStatusActive, SiteName: "RouteSub"}
	subRepo := &routeTestSubsiteRepo{subsite: sub}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &handler.Handlers{SubsiteAdmin: handler.NewSubsiteAdminHandler(consoleSvc)}

	router := gin.New()
	v1 := router.Group("/api/v1")
	passthroughJWT := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: sub.OwnerUserID, Concurrency: 1})
		c.Next()
	})
	passthroughOwner := middleware.SubsiteOwnerAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeySubsiteOwnerSubsite), sub)
		c.Next()
	})
	RegisterSubsiteAdminRoutes(v1, h, passthroughJWT, nil, passthroughOwner, nil, nil)

	routesByMethodPath := make(map[string]bool)
	for _, ri := range router.Routes() {
		routesByMethodPath[ri.Method+" "+ri.Path] = true
	}
	require.True(t, routesByMethodPath["POST /api/v1/subsite-admin/tickets/attachments"])
	require.True(t, routesByMethodPath["DELETE /api/v1/subsite-admin/tickets/attachments/:attachmentId"])
	require.True(t, routesByMethodPath["GET /api/v1/subsite-admin/tickets/:id/attachments/:attachmentId"])

	// Verify invalid attachmentId hits the mounted handler (400) rather than 404 route-not-found.
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/tickets/1/attachments/notanumber", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
}
