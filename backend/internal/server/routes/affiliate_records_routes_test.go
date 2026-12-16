package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type routeTestAffiliateLedgerRepo struct {
	service.AffiliateRepository
	lastUserID    int64
	lastSubsiteID int64
}

func (r *routeTestAffiliateLedgerRepo) ListUserAffiliateRecords(_ context.Context, userID int64, _ service.UserAffiliateRecordFilter) ([]service.UserAffiliateRecord, int64, *service.UserAffiliateRecordSummary, error) {
	r.lastUserID = userID
	return []service.UserAffiliateRecord{}, 0, &service.UserAffiliateRecordSummary{}, nil
}

func (r *routeTestAffiliateLedgerRepo) ListSubsiteAffiliateRecords(_ context.Context, subsiteID int64, _ service.SubsiteAffiliateRecordFilter) ([]service.SubsiteAffiliateRecord, int64, *service.SubsiteAffiliateRecordSummary, error) {
	r.lastSubsiteID = subsiteID
	return []service.SubsiteAffiliateRecord{}, 0, &service.SubsiteAffiliateRecordSummary{}, nil
}

func TestAffiliateRecordsRoutes_AuthTenantAndStepUpParity(t *testing.T) {
	gin.SetMode(gin.TestMode)

	affRepo := &routeTestAffiliateLedgerRepo{}
	affSvc := service.NewAffiliateService(affRepo, nil, nil, nil)
	subSvc := service.NewSubsiteService(nil, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetAffiliateService(affSvc)

	jwtAuth := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			middleware.AbortWithError(c, http.StatusUnauthorized, "UNAUTHORIZED", "User not authenticated")
			return
		}
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 101})
		c.Next()
	})
	noopAudit := middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	subsiteOwnerAuth := middleware.SubsiteOwnerAuthMiddleware(func(c *gin.Context) {
		if c.GetHeader("X-Non-Owner") == "1" {
			middleware.AbortWithError(c, http.StatusForbidden, "SUBSITE_NOT_OWNER", "forbidden")
			return
		}
		c.Set(middleware.ContextKeySubsiteOwnerSubsite, &service.Subsite{
			ID:          77,
			OwnerUserID: 101,
			Status:      service.SubsiteStatusActive,
		})
		c.Next()
	})
	// Fail-closed step-up middleware to prove GET /affiliate-records does NOT invoke stepUp.
	denyStepUp := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) {
		middleware.AbortWithError(c, http.StatusForbidden, "STEP_UP_REQUIRED", "step-up required")
	})

	h := &handler.Handlers{
		User:         handler.NewUserHandler(nil, nil, nil, nil, affSvc, nil),
		SubsiteAdmin: handler.NewSubsiteAdminHandler(consoleSvc),
	}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-Subsite") == "1" {
			tenant := &service.SubsiteTenant{
				ID:           77,
				OwnerUserID:  101,
				Status:       service.SubsiteStatusActive,
				Domain:       "portal.alpha.test",
				DomainStatus: service.SubsiteDomainStatusActive,
			}
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
			c.Set(middleware.SubsiteTenantContextKey, tenant)
		}
		c.Next()
	})
	v1 := router.Group("/api/v1")
	RegisterUserRoutes(v1, h, jwtAuth, noopAudit, nil, nil, nil)
	RegisterSubsiteAdminRoutesWithSettings(v1, h, jwtAuth, noopAudit, subsiteOwnerAuth, denyStepUp, nil, nil)

	// 1. User endpoint: unauthenticated -> 401.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/user/aff/records", nil)
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// 2. User endpoint: authenticated on main site AND subsite host -> 200 scoped to UserID=101.
	for _, subHeader := range []string{"", "1"} {
		affRepo.lastUserID = 0
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/api/v1/user/aff/records", nil)
		req.Header.Set("Authorization", "Bearer test-jwt")
		if subHeader != "" {
			req.Header.Set("X-Test-Subsite", subHeader)
		}
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, int64(101), affRepo.lastUserID)
	}

	// 3. Subsite-admin endpoint: on subsite host -> neutral 404 (MainSiteOnly).
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/affiliate-records", nil)
	req.Header.Set("Authorization", "Bearer test-jwt")
	req.Header.Set("X-Test-Subsite", "1")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)

	// 4. Subsite-admin endpoint: non-owner -> 403 SUBSITE_NOT_OWNER.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/affiliate-records", nil)
	req.Header.Set("Authorization", "Bearer test-jwt")
	req.Header.Set("X-Non-Owner", "1")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_NOT_OWNER")

	// 5. Subsite-admin endpoint: active owner succeeds WITHOUT step-up (read-only GET).
	affRepo.lastSubsiteID = 0
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/affiliate-records", nil)
	req.Header.Set("Authorization", "Bearer test-jwt")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, int64(77), affRepo.lastSubsiteID)
}
