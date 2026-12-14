//go:build unit

package routes

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSubsiteAdminScheduledTestRoutes_StepUpAndFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subsite := &service.Subsite{ID: 77, OwnerUserID: 707, Status: service.SubsiteStatusActive}
	subHandler := handler.NewSubsiteAdminHandler(nil)

	r := gin.New()
	v1 := r.Group("/api/v1")
	passJWT := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 707})
		c.Next()
	})
	passOwner := middleware.SubsiteOwnerAuthMiddleware(func(c *gin.Context) {
		c.Set(middleware.ContextKeySubsiteOwnerSubsite, subsite)
		c.Next()
	})
	// Passing nil stepUp must fail closed with 503 STEP_UP_UNAVAILABLE on all CUD + quality-check PUT routes.
	RegisterSubsiteAdminRoutes(v1, &handler.Handlers{SubsiteAdmin: subHandler}, passJWT, nil, passOwner, nil, nil)

	stepUpRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/scheduled-test-plans"},
		{http.MethodPut, "/api/v1/subsite-admin/self-operated/scheduled-test-plans/1"},
		{http.MethodDelete, "/api/v1/subsite-admin/self-operated/scheduled-test-plans/1"},
		{http.MethodPut, "/api/v1/subsite-admin/self-operated/groups/1/quality-check"},
	}
	for _, tc := range stepUpRoutes {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code, "%s %s must fail closed behind stepUp", tc.method, tc.path)
		require.Contains(t, w.Body.String(), "STEP_UP_UNAVAILABLE")
	}
}
