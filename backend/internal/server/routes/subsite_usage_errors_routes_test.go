//go:build unit

package routes

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type routeTestOpsRepo struct {
	service.OpsRepository
}

func (r *routeTestOpsRepo) ListErrorLogs(_ context.Context, f *service.OpsErrorLogFilter) (*service.OpsErrorLogList, error) {
	return &service.OpsErrorLogList{
		Errors:   []*service.OpsErrorLog{},
		Total:    0,
		Page:     f.Page,
		PageSize: f.PageSize,
	}, nil
}

func (r *routeTestOpsRepo) GetErrorLogByID(_ context.Context, _ int64) (*service.OpsErrorLogDetail, error) {
	return nil, sql.ErrNoRows
}

func TestSubsiteUsageErrorsRoutes_AuthMainSiteOnlyAndHeavyRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mr, err := miniredis.Run()
	require.NoError(t, err)
	t.Cleanup(mr.Close)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	owner := &service.User{
		ID:          101,
		Email:       "owner@example.test",
		Role:        service.RoleUser,
		Status:      service.StatusActive,
		TotpEnabled: true,
		Concurrency: 5,
	}
	nonOwner := &service.User{
		ID:          202,
		Email:       "other@example.test",
		Role:        service.RoleUser,
		Status:      service.StatusActive,
		Concurrency: 5,
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-jwt-secret-32bytes-long!!!",
			AccessTokenExpireMinutes: 60,
		},
	}
	userRepo := &routeTestUserRepo{users: map[int64]*service.User{
		owner.ID:    owner,
		nonOwner.ID: nonOwner,
	}}
	authSvc := service.NewAuthService(nil, userRepo, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	jwtMW := middleware.NewJWTAuthMiddleware(authSvc, userSvc, nil, nil)

	subRepo := &routeTestSubsiteRepo{
		subsite: &service.Subsite{
			ID:          77,
			OwnerUserID: owner.ID,
			Status:      service.SubsiteStatusActive,
			SiteName:    "Errors Route Sub",
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, newRouteTestSubsiteEnabledSettingService(cfg), nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)
	opsSvc := service.NewOpsService(&routeTestOpsRepo{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	subsiteHandler := handler.NewSubsiteAdminHandler(consoleSvc)
	subsiteHandler.SetOpsService(opsSvc)

	stepUpMW := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) {
		middleware.AbortWithError(c, http.StatusForbidden, "STEP_UP_REQUIRED", "Step-up verification required")
	})
	ownerAuthMW := middleware.NewSubsiteOwnerAuthMiddleware(subSvc)
	rateLimitSettings := service.NewSettingService(&scopedPaymentRateSettings{}, nil)
	panelRateLimiter := middleware.NewPanelRateLimiter(rdb, rateLimitSettings)

	var injectSubsiteTenant bool
	var injectPersonalAPIKey bool

	wrappedJWT := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		if injectPersonalAPIKey {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: owner.ID})
			c.Set("auth_method", service.AuditAuthMethodUserAPIKey)
			c.Next()
			return
		}
		gin.HandlerFunc(jwtMW)(c)
	})

	r := gin.New()
	r.Use(func(c *gin.Context) {
		if injectSubsiteTenant {
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), &service.SubsiteTenant{
				ID:     77,
				Status: service.SubsiteStatusActive,
			}))
		}
		c.Next()
	})

	v1 := r.Group("/api/v1")
	RegisterSubsiteAdminRoutes(v1, &handler.Handlers{SubsiteAdmin: subsiteHandler}, wrappedJWT, nil, ownerAuthMW, stepUpMW, panelRateLimiter)

	ownerToken, err := authSvc.GenerateToken(context.Background(), owner)
	require.NoError(t, err)
	nonOwnerToken, err := authSvc.GenerateToken(context.Background(), nonOwner)
	require.NoError(t, err)

	doGet := func(path, token string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Subsite custom domain host -> 404 (NewMainSiteOnlyMiddleware)
	injectSubsiteTenant = true
	require.Equal(t, http.StatusNotFound, doGet("/api/v1/subsite-admin/usage/errors", ownerToken).Code)
	require.Equal(t, http.StatusNotFound, doGet("/api/v1/subsite-admin/usage/errors/1", ownerToken).Code)
	injectSubsiteTenant = false

	// 2. Non-owner user -> 403 (SubsiteOwnerAuth)
	require.Equal(t, http.StatusForbidden, doGet("/api/v1/subsite-admin/usage/errors", nonOwnerToken).Code)
	require.Equal(t, http.StatusForbidden, doGet("/api/v1/subsite-admin/usage/errors/1", nonOwnerToken).Code)

	// 3. uak_ personal API key -> 403 (SubsiteOwnerAuth rejects uak_)
	injectPersonalAPIKey = true
	wUak := doGet("/api/v1/subsite-admin/usage/errors", ownerToken)
	require.Equal(t, http.StatusForbidden, wUak.Code, wUak.Body.String())
	wUakDetail := doGet("/api/v1/subsite-admin/usage/errors/1", ownerToken)
	require.Equal(t, http.StatusForbidden, wUakDetail.Code, wUakDetail.Body.String())
	injectPersonalAPIKey = false

	// 4. Legitimate owner on main site succeeds WITHOUT step-up (read-only)
	mr.FlushAll()
	wList := doGet("/api/v1/subsite-admin/usage/errors", ownerToken)
	require.Equal(t, http.StatusOK, wList.Code, wList.Body.String())
	mr.FlushAll()
	wDetail := doGet("/api/v1/subsite-admin/usage/errors/999", ownerToken)
	require.Equal(t, http.StatusNotFound, wDetail.Code, wDetail.Body.String())

	// 5. Heavy() rate limiter active on /usage/errors
	mr.FlushAll()
	hit429 := false
	for i := 0; i < 80; i++ {
		w := doGet("/api/v1/subsite-admin/usage/errors", ownerToken)
		if w.Code == http.StatusTooManyRequests {
			hit429 = true
			break
		}
	}
	require.True(t, hit429, "expected Heavy() panel rate limiter to trigger 429 on /usage/errors")
}
