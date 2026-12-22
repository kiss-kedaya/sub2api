//go:build unit

package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubSubsiteOwnerRepo struct {
	service.SubsiteRepository
	byOwner map[int64]*service.Subsite
}

func (r *stubSubsiteOwnerRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*service.Subsite, error) {
	if sub, ok := r.byOwner[ownerUserID]; ok && sub != nil {
		cp := *sub
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func newTestSubsiteOwnerEngine(subsiteSvc *service.SubsiteService, userID int64, authMethod string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	authInject := func(c *gin.Context) {
		if userID > 0 {
			c.Set(string(ContextKeyUser), AuthSubject{UserID: userID})
			c.Set(string(ContextKeyUserRole), service.RoleUser)
		}
		if authMethod != "" {
			c.Set("auth_method", authMethod)
		}
		c.Next()
	}
	ownerMW := gin.HandlerFunc(NewSubsiteOwnerAuthMiddleware(subsiteSvc))
	g := r.Group("/api/v1/subsite-admin", authInject, ownerMW)
	okHandler := func(c *gin.Context) {
		sub, ok := GetOwnedSubsiteFromContext(c)
		if !ok {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.JSON(http.StatusOK, gin.H{"subsite_id": sub.ID, "status": sub.Status})
	}
	g.GET("/overview", okHandler)
	g.PUT("/brand", okHandler)
	g.POST("/domains", okHandler)
	g.POST("/domains/:id/verify-dns", okHandler)
	g.POST("/domains/:id/check-cname", okHandler)
	g.POST("/domains/:id/check-https", okHandler)
	g.DELETE("/domains/:id", okHandler)
	g.PUT("/groups/:group_id", okHandler)
	g.POST("/redeem-codes", okHandler)
	g.POST("/balance-transfers", okHandler)
	return r
}

func newEnabledSubsiteServiceForOwnerAuthTest(repo service.SubsiteRepository) *service.SubsiteService {
	settingSvc := service.NewSettingService(&stubSubsiteOwnerSettingRepo{
		values: map[string]string{service.SettingKeySubsiteEnabled: "true"},
	}, nil)
	return service.NewSubsiteService(repo, nil, settingSvc, nil, nil, nil)
}

func TestSubsiteOwnerAuth_RejectsUnauthenticatedAndPersonalAPIKey(t *testing.T) {
	repo := &stubSubsiteOwnerRepo{
		byOwner: map[int64]*service.Subsite{
			10: {ID: 100, OwnerUserID: 10, Status: service.SubsiteStatusActive},
		},
	}
	svc := newEnabledSubsiteServiceForOwnerAuthTest(repo)

	// Unauthenticated -> 401
	rUnauth := newTestSubsiteOwnerEngine(svc, 0, "")
	w := httptest.NewRecorder()
	rUnauth.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// Personal API Key (uak_) -> 403 PERSONAL_API_KEY_FORBIDDEN
	rUAK := newTestSubsiteOwnerEngine(svc, 10, service.AuditAuthMethodUserAPIKey)
	w = httptest.NewRecorder()
	rUAK.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "PERSONAL_API_KEY_FORBIDDEN", body["code"])

	// Defense-in-depth at personal API key auth path matcher (blocked regardless of allowAPIKeyWrite)
	for _, allowWrite := range []bool{false, true} {
		forbidden, _, _ := checkPersonalAPIKeyRouteAccess(http.MethodGet, "/api/v1/subsite-admin/overview", "/api/v1/subsite-admin/overview", allowWrite)
		require.True(t, forbidden)
		forbidden, _, _ = checkPersonalAPIKeyRouteAccess(http.MethodPost, "/api/v1/subsite-admin/users/:id/reset-password", "/api/v1/subsite-admin/users/7/reset-password", allowWrite)
		require.True(t, forbidden)
	}
}

func TestSubsiteOwnerAuth_NonOwnerReturnsSubsiteNotOwner(t *testing.T) {
	repo := &stubSubsiteOwnerRepo{byOwner: map[int64]*service.Subsite{}}
	svc := newEnabledSubsiteServiceForOwnerAuthTest(repo)
	r := newTestSubsiteOwnerEngine(svc, 99, service.AuditAuthMethodJWT)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "SUBSITE_NOT_OWNER", body["code"])
}

func TestSubsiteOwnerAuth_PendingStatusAllowsBrandAndDomainWritesOnly(t *testing.T) {
	repo := &stubSubsiteOwnerRepo{
		byOwner: map[int64]*service.Subsite{
			20: {ID: 200, OwnerUserID: 20, Status: service.SubsiteStatusPending},
		},
	}
	svc := newEnabledSubsiteServiceForOwnerAuthTest(repo)
	r := newTestSubsiteOwnerEngine(svc, 20, service.AuditAuthMethodJWT)

	allowed := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/subsite-admin/overview"},
		{http.MethodPut, "/api/v1/subsite-admin/brand"},
		{http.MethodPost, "/api/v1/subsite-admin/domains"},
		{http.MethodPost, "/api/v1/subsite-admin/domains/1/verify-dns"},
		{http.MethodPost, "/api/v1/subsite-admin/domains/1/check-cname"},
		{http.MethodDelete, "/api/v1/subsite-admin/domains/1"},
	}
	for _, tc := range allowed {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, http.StatusOK, w.Code, "pending should allow %s %s", tc.method, tc.path)
	}

	blocked := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/subsite-admin/domains/1/check-https"},
		{http.MethodPut, "/api/v1/subsite-admin/groups/1"},
		{http.MethodPost, "/api/v1/subsite-admin/redeem-codes"},
		{http.MethodPost, "/api/v1/subsite-admin/balance-transfers"},
	}
	for _, tc := range blocked {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, http.StatusForbidden, w.Code, "pending should block %s %s", tc.method, tc.path)
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, "SUBSITE_PENDING_APPROVAL", body["code"])
	}
}

func TestSubsiteOwnerAuth_SuspendedAndClosedBlockAllWrites(t *testing.T) {
	for _, status := range []string{service.SubsiteStatusSuspended, service.SubsiteStatusClosed} {
		repo := &stubSubsiteOwnerRepo{
			byOwner: map[int64]*service.Subsite{
				30: {ID: 300, OwnerUserID: 30, Status: status},
			},
		}
		svc := newEnabledSubsiteServiceForOwnerAuthTest(repo)
		r := newTestSubsiteOwnerEngine(svc, 30, service.AuditAuthMethodJWT)

		// GET remains allowed for ledger/banner visibility
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
		require.Equal(t, http.StatusOK, w.Code, "%s should allow GET", status)

		// All writes blocked
		for _, tc := range []struct{ method, path string }{
			{http.MethodPut, "/api/v1/subsite-admin/brand"},
			{http.MethodPost, "/api/v1/subsite-admin/domains"},
			{http.MethodPut, "/api/v1/subsite-admin/groups/1"},
		} {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			require.Equal(t, http.StatusForbidden, w.Code, "%s should block %s %s", status, tc.method, tc.path)
			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, "SUBSITE_INACTIVE", body["code"])
		}
	}
}

type stubSubsiteOwnerSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *stubSubsiteOwnerSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func TestSubsiteOwnerAuth_BlocksWhenSubsiteFeatureDisabled(t *testing.T) {
	repo := &stubSubsiteOwnerRepo{
		byOwner: map[int64]*service.Subsite{
			40: {ID: 400, OwnerUserID: 40, Status: service.SubsiteStatusActive},
		},
	}
	// 1. Unset default must block with 403 SUBSITE_DISABLED (opt-in default false).
	settingRepo := &stubSubsiteOwnerSettingRepo{
		values: map[string]string{},
	}
	settingSvc := service.NewSettingService(settingRepo, nil)
	svc := service.NewSubsiteService(repo, nil, settingSvc, nil, nil, nil)
	r := newTestSubsiteOwnerEngine(svc, 40, service.AuditAuthMethodJWT)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "SUBSITE_DISABLED", body["code"])

	// 2. Explicit false also blocks.
	settingRepo.values[service.SettingKeySubsiteEnabled] = "false"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "SUBSITE_DISABLED", body["code"])

	// 3. Enabling immediately restores owner console access.
	settingRepo.values[service.SettingKeySubsiteEnabled] = "true"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusOK, w.Code)
}
