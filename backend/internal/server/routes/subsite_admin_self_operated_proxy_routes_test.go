package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSubsiteAdminSelfOperatedProxyRoutes_RequireStepUpOnAllCUDAndTest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	v1 := router.Group("/api/v1")

	consoleSvc := service.NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &handler.Handlers{SubsiteAdmin: handler.NewSubsiteAdminHandler(consoleSvc)}

	passAuth := middleware.JWTAuthMiddleware(func(c *gin.Context) { c.Next() })
	passOwner := middleware.SubsiteOwnerAuthMiddleware(func(c *gin.Context) {
		c.Set(middleware.ContextKeySubsiteOwnerSubsite, &service.Subsite{ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 10})
		c.Next()
	})
	denyStepUp := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"reason": "STEP_UP_REQUIRED"})
	})

	RegisterSubsiteAdminRoutes(v1, h, passAuth, nil, passOwner, denyStepUp, nil)

	// Every mutation & live proxy test route MUST be gated behind stepUp.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/proxies", `{}`},
		{http.MethodPut, "/api/v1/subsite-admin/self-operated/proxies/1", `{}`},
		{http.MethodDelete, "/api/v1/subsite-admin/self-operated/proxies/1", ``},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/proxies/1/test", ``},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/proxies/test-preview", `{}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusForbidden, rec.Code, "%s %s must require step-up", tc.method, tc.path)
		require.Contains(t, rec.Body.String(), "STEP_UP_REQUIRED", "%s %s", tc.method, tc.path)
	}

	// Read-only list routes do NOT trigger step-up (reach handler; return 503 because proxyRepo nil).
	for _, path := range []string{
		"/api/v1/subsite-admin/self-operated/proxies",
		"/api/v1/subsite-admin/self-operated/proxies/all",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.NotEqual(t, http.StatusForbidden, rec.Code, "GET %s should not be blocked by step-up", path)
		require.NotEqual(t, http.StatusNotFound, rec.Code, "GET %s must be registered", path)
	}
}
