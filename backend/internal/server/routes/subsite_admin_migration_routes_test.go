//go:build unit

package routes

import (
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminroutepolicy"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAdminSubsiteUserMigrationRoutes_PolicyAndRegistration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := &handler.Handlers{
		Admin: &handler.AdminHandlers{
			Subsite: adminhandler.NewSubsiteHandler(nil),
		},
	}
	registerAdminSubsiteRoutes(r.Group("/api/v1/admin"), h)

	registered := make(map[string]bool)
	for _, rt := range r.Routes() {
		registered[rt.Method+" "+rt.Path] = true
	}

	cases := []struct {
		method      string
		ginPath     string
		samplePath  string
		expectClass adminroutepolicy.Class
		expectRule  string
	}{
		{
			method:      http.MethodPost,
			ginPath:     "/api/v1/admin/subsites/:id/user-migrations/preview",
			samplePath:  "/api/v1/admin/subsites/7/user-migrations/preview",
			expectClass: adminroutepolicy.ClassStepUpRequired,
			expectRule:  "mutating:subsites",
		},
		{
			method:      http.MethodPost,
			ginPath:     "/api/v1/admin/subsites/:id/user-migrations",
			samplePath:  "/api/v1/admin/subsites/7/user-migrations",
			expectClass: adminroutepolicy.ClassStepUpRequired,
			expectRule:  "mutating:subsites",
		},
		{
			method:      http.MethodGet,
			ginPath:     "/api/v1/admin/subsites/:id/user-migrations",
			samplePath:  "/api/v1/admin/subsites/7/user-migrations",
			expectClass: adminroutepolicy.ClassSecretFree,
			expectRule:  "free:subsites",
		},
		{
			method:      http.MethodGet,
			ginPath:     "/api/v1/admin/subsites/:id/user-migrations/:batch_id",
			samplePath:  "/api/v1/admin/subsites/7/user-migrations/42",
			expectClass: adminroutepolicy.ClassSecretFree,
			expectRule:  "free:subsites",
		},
		{
			method:      http.MethodPost,
			ginPath:     "/api/v1/admin/subsites/:id/user-migrations/:batch_id/rollback",
			samplePath:  "/api/v1/admin/subsites/7/user-migrations/42/rollback",
			expectClass: adminroutepolicy.ClassStepUpRequired,
			expectRule:  "mutating:subsites",
		},
	}

	for _, tc := range cases {
		require.True(t, registered[tc.method+" "+tc.ginPath], "route %s %s must be registered", tc.method, tc.ginPath)
		resolved, ok := adminroutepolicy.Resolve(tc.method, tc.samplePath)
		require.True(t, ok, "%s %s must be classified by adminroutepolicy", tc.method, tc.samplePath)
		require.Equal(t, tc.expectClass, resolved.Class, "%s %s class mismatch", tc.method, tc.samplePath)
		require.Equal(t, tc.expectRule, resolved.Rule, "%s %s rule mismatch", tc.method, tc.samplePath)
	}
}
