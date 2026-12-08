//go:build unit

package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminroutepolicy"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSubsiteAdminWithdrawalRoutes_StepUpBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()

	stepUpHits := 0
	passAuth := func(c *gin.Context) { c.Next() }
	stepUpProbe := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) {
		stepUpHits++
		c.AbortWithStatus(http.StatusForbidden)
	})

	h := &handler.Handlers{
		SubsiteAdmin: handler.NewSubsiteAdminHandler(nil),
	}
	RegisterSubsiteAdminRoutes(
		r.Group("/api/v1"),
		h,
		middleware.JWTAuthMiddleware(passAuth),
		middleware.AuditLogMiddleware(passAuth),
		middleware.SubsiteOwnerAuthMiddleware(passAuth),
		stepUpProbe,
		nil,
	)

	// Payout-account routes MUST NOT invoke SubsiteOwnerStepUpMiddleware (owners without 2FA use Email Code).
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/subsite-admin/payout-account"},
		{http.MethodGet, "/api/v1/subsite-admin/payout-account/alipay-qr"},
		{http.MethodPost, "/api/v1/subsite-admin/payout-account/send-verify-code"},
		{http.MethodPut, "/api/v1/subsite-admin/payout-account"},
		{http.MethodPost, "/api/v1/subsite-admin/payout-account/alipay-qr"},
		{http.MethodPost, "/api/v1/subsite-admin/withdrawals/1/cancel"},
		{http.MethodGet, "/api/v1/subsite-admin/withdrawals/1/alipay-qr"},
	} {
		stepUpHits = 0
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, 0, stepUpHits, "%s %s must NOT run SubsiteOwnerStepUpMiddleware", tc.method, tc.path)
		require.NotEqual(t, http.StatusNotFound, w.Code, "%s %s must be registered", tc.method, tc.path)
	}

	// POST /api/v1/subsite-admin/withdrawals MUST invoke SubsiteOwnerStepUpMiddleware.
	stepUpHits = 0
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/withdrawals", nil))
	require.Equal(t, 1, stepUpHits, "POST /api/v1/subsite-admin/withdrawals must require step-up")
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestAdminSubsiteWithdrawalRoutes_PolicyClassification(t *testing.T) {
	for _, tc := range []struct {
		method string
		path   string
		class  adminroutepolicy.Class
		rule   string
	}{
		{http.MethodGet, "/api/v1/admin/subsites/withdrawals", adminroutepolicy.ClassSecretFree, "free:subsites"},
		{http.MethodGet, "/api/v1/admin/subsites/withdrawals/1/alipay-qr", adminroutepolicy.ClassSecretFree, "free:subsites"},
		{http.MethodPost, "/api/v1/admin/subsites/withdrawals/1/approve", adminroutepolicy.ClassStepUpRequired, "mutating:subsites"},
		{http.MethodPost, "/api/v1/admin/subsites/withdrawals/1/mark-paid", adminroutepolicy.ClassStepUpRequired, "mutating:subsites"},
		{http.MethodPost, "/api/v1/admin/subsites/withdrawals/1/reject", adminroutepolicy.ClassStepUpRequired, "mutating:subsites"},
	} {
		resolved, ok := adminroutepolicy.Resolve(tc.method, tc.path)
		require.True(t, ok, "%s %s must be classified", tc.method, tc.path)
		require.Equal(t, tc.class, resolved.Class, "%s %s class mismatch", tc.method, tc.path)
		require.Equal(t, tc.rule, resolved.Rule, "%s %s rule mismatch", tc.method, tc.path)
	}
}
