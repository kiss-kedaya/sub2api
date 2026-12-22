//go:build unit

package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type routeTestSubsiteRepo struct {
	service.SubsiteRepository
	subsite *service.Subsite
}

func (r *routeTestSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*service.Subsite, error) {
	if r.subsite != nil && r.subsite.OwnerUserID == ownerUserID {
		cp := *r.subsite
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *routeTestSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if r.subsite != nil && r.subsite.ID == id {
		cp := *r.subsite
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *routeTestSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	if r.subsite != nil && r.subsite.ID == subsiteID {
		return "sub77.example.test", nil
	}
	return "", service.ErrSubsiteDomainNotFound
}

func (r *routeTestSubsiteRepo) AppendAuditLog(_ context.Context, _ *service.SubsiteAuditLog) error {
	return nil
}

func (r *routeTestSubsiteRepo) CreateAuditLog(_ context.Context, _ *service.SubsiteAuditLog) error {
	return nil
}

func (r *routeTestSubsiteRepo) ListAuditLogs(_ context.Context, _ int64, _ service.SubsiteAuditFilter) ([]service.SubsiteAuditLog, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *routeTestSubsiteRepo) GetDomainByID(_ context.Context, _ int64) (*service.SubsiteDomain, error) {
	return nil, service.ErrSubsiteDomainNotFound
}

func (r *routeTestSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *routeTestSubsiteRepo) ListSubsiteGroupToggleHistory(_ context.Context, _ int64, _ service.SubsiteGroupToggleHistoryFilter) ([]service.SubsiteGroupToggleHistoryEntry, *pagination.PaginationResult, error) {
	return []service.SubsiteGroupToggleHistoryEntry{}, &pagination.PaginationResult{}, nil
}

func (r *routeTestSubsiteRepo) ListCommissionLedger(_ context.Context, _ int64, _ service.SubsiteLedgerFilter) ([]service.SubsiteCommissionLedgerEntry, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *routeTestSubsiteRepo) ListSubsiteUsers(_ context.Context, _ int64, _ service.SubsiteUserFilter) ([]service.SubsiteUserSummary, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *routeTestSubsiteRepo) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *routeTestSubsiteRepo) ListSubsitePaymentOrders(_ context.Context, _ int64, _ service.SubsiteOrderFilter) ([]service.SubsitePaymentOrderSummary, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *routeTestSubsiteRepo) UpdateSubsiteGroupAutoSyncRule(_ context.Context, subsiteID int64, rule service.SubsiteGroupAutoSyncRule) (*service.Subsite, error) {
	if r.subsite == nil || r.subsite.ID != subsiteID {
		return nil, service.ErrSubsiteNotFound
	}
	r.subsite.GroupAutoSyncRule = service.NormalizeSubsiteGroupAutoSyncRule(rule)
	cp := *r.subsite
	return &cp, nil
}

func (r *routeTestSubsiteRepo) ListActiveAutoSyncSubsites(_ context.Context) ([]service.Subsite, error) {
	if r.subsite != nil && r.subsite.Status == service.SubsiteStatusActive && r.subsite.GroupAutoSyncRule.Enabled {
		return []service.Subsite{*r.subsite}, nil
	}
	return nil, nil
}

func (r *routeTestSubsiteRepo) InsertGroupConfigsIfAbsent(_ context.Context, _ []*service.SubsiteGroupConfig) (int, error) {
	return 0, nil
}

type routeTestSecurityRepo struct {
	mu  sync.Mutex
	cfg *service.SubsiteSecurityConfig
}

func (r *routeTestSecurityRepo) GetBySubsiteID(_ context.Context, subsiteID int64) (*service.SubsiteSecurityConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg == nil || r.cfg.SubsiteID != subsiteID {
		return nil, service.ErrSubsiteSecurityNotFound
	}
	return service.CloneSubsiteSecurityConfig(r.cfg), nil
}

func (r *routeTestSecurityRepo) Upsert(_ context.Context, cfg *service.SubsiteSecurityConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = service.CloneSubsiteSecurityConfig(cfg)
	return nil
}

func (r *routeTestSecurityRepo) AdminResetOrDisable(_ context.Context, subsiteID, adminUserID int64, scope, mode, reason string) (*service.SubsiteSecurityConfig, error) {
	return &service.SubsiteSecurityConfig{SubsiteID: subsiteID}, nil
}

type routeTestUserRepo struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *routeTestUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *routeTestUserRepo) UpdateUserLastActiveAt(_ context.Context, _ int64, _ time.Time) error {
	return nil
}

func (r *routeTestUserRepo) GetUserAvatar(_ context.Context, _ int64) (*service.UserAvatar, error) {
	return nil, nil
}

func TestSubsiteAdminSecurityRoutes_StepUpRateLimitAndRedaction(t *testing.T) {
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
	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-jwt-secret-32bytes-long!!!",
			AccessTokenExpireMinutes: 60,
		},
		Totp: config.TotpConfig{
			EncryptionKey:           "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			EncryptionKeyConfigured: true,
		},
	}
	userRepo := &routeTestUserRepo{users: map[int64]*service.User{owner.ID: owner}}
	authSvc := service.NewAuthService(nil, userRepo, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	jwtMW := middleware.NewJWTAuthMiddleware(authSvc, userSvc, nil, nil)

	subRepo := &routeTestSubsiteRepo{
		subsite: &service.Subsite{
			ID:          77,
			OwnerUserID: owner.ID,
			Status:      service.SubsiteStatusActive,
			SiteName:    "Route Sub",
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, newRouteTestSubsiteEnabledSettingService(cfg), nil, nil, nil)
	secRepo := &routeTestSecurityRepo{}
	secSvc := service.NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSecurityService(secSvc)

	var allowStepUp bool
	stepUpMW := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) {
		if !allowStepUp {
			middleware.AbortWithError(c, http.StatusForbidden, "STEP_UP_REQUIRED", "Step-up verification required")
			return
		}
		c.Next()
	})
	ownerAuthMW := middleware.NewSubsiteOwnerAuthMiddleware(subSvc)
	rateLimitSettings := service.NewSettingService(&scopedPaymentRateSettings{}, nil)
	panelRateLimiter := middleware.NewPanelRateLimiter(rdb, rateLimitSettings)

	h := &handler.Handlers{
		SubsiteAdmin: handler.NewSubsiteAdminHandler(consoleSvc),
	}
	r := gin.New()
	v1 := r.Group("/api/v1")
	RegisterSubsiteAdminRoutes(v1, h, jwtMW, nil, ownerAuthMW, stepUpMW, panelRateLimiter)

	token, err := authSvc.GenerateToken(context.Background(), owner)
	require.NoError(t, err)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}

	// 1. All 4 security mutations and auto-sync rule update enforce step-up!
	allowStepUp = false
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPut, "/api/v1/subsite-admin/security/captcha", map[string]any{"captcha_provider": "disabled"}},
		{http.MethodPut, "/api/v1/subsite-admin/security/oauth", map[string]any{"oauth_providers": map[string]any{"github": map[string]any{"mode": "disabled"}}}},
		{http.MethodPut, "/api/v1/subsite-admin/security/smtp", map[string]any{"smtp_mode": "disabled"}},
		{http.MethodPost, "/api/v1/subsite-admin/security/smtp/test", map[string]any{}},
		{http.MethodPut, "/api/v1/subsite-admin/groups/auto-sync-rule", map[string]any{"enabled": true, "visibility": "show", "pricing_mode": "percent", "pricing_value": 15}},
	} {
		w := doReq(tc.method, tc.path, tc.body)
		require.Equal(t, http.StatusForbidden, w.Code, tc.path)
		require.Contains(t, w.Body.String(), "STEP_UP_REQUIRED")
	}

	// GET /groups/auto-sync-rule works without step-up.
	wAutoGet := doReq(http.MethodGet, "/api/v1/subsite-admin/groups/auto-sync-rule", nil)
	require.Equal(t, http.StatusOK, wAutoGet.Code)
	require.Contains(t, wAutoGet.Body.String(), `"enabled":false`)

	// 2. With step-up granted, updates succeed via both `oauth_providers` and `providers`, and GET redacts all secrets!
	allowStepUp = true
	wAutoPut := doReq(http.MethodPut, "/api/v1/subsite-admin/groups/auto-sync-rule", map[string]any{
		"enabled":        true,
		"visibility":     "show",
		"pricing_mode":   "percent",
		"pricing_value":  20,
		"apply_existing": false,
	})
	require.Equal(t, http.StatusOK, wAutoPut.Code)
	require.Contains(t, wAutoPut.Body.String(), `"pricing_value":20`)
	w := doReq(http.MethodPut, "/api/v1/subsite-admin/security/captcha", map[string]any{
		"captcha_provider":     "turnstile",
		"turnstile_site_key":   "pub-turnstile-site",
		"turnstile_secret_key": "secret-turnstile-do-not-leak",
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "secret-turnstile-do-not-leak")
	require.Contains(t, w.Body.String(), `"turnstile_secret_key_configured":true`)

	w = doReq(http.MethodPut, "/api/v1/subsite-admin/security/oauth", map[string]any{
		"providers": map[string]any{
			"github": map[string]any{
				"mode":          "custom",
				"client_id":     "gh-cid",
				"client_secret": "secret-gh-do-not-leak",
			},
		},
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "secret-gh-do-not-leak")
	require.Contains(t, w.Body.String(), `"client_secret_configured":true`)

	w = doReq(http.MethodPut, "/api/v1/subsite-admin/security/smtp", map[string]any{
		"smtp_mode":       "custom",
		"smtp_host":       "smtp.example.org",
		"smtp_port":       587,
		"smtp_username":   "mailer",
		"smtp_from_email": "noreply@example.org",
		"smtp_password":   "secret-smtp-do-not-leak",
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "secret-smtp-do-not-leak")
	require.Contains(t, w.Body.String(), `"smtp_password_configured":true`)

	w = doReq(http.MethodGet, "/api/v1/subsite-admin/security", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), "secret-turnstile-do-not-leak")
	require.NotContains(t, w.Body.String(), "secret-gh-do-not-leak")
	require.NotContains(t, w.Body.String(), "secret-smtp-do-not-leak")

	// 3. POST /security/smtp/test is rate-limited to 5 req/min per user/subsite (6th -> 429)
	for i := 0; i < 5; i++ {
		w = doReq(http.MethodPost, "/api/v1/subsite-admin/security/smtp/test", map[string]any{
			"smtp_host": "127.0.0.1",
			"smtp_port": 587,
		})
		// Not 429 on first 5 calls (blocked SSRF / unavailable email returns 400 or 503, rate limiter passes)
		require.NotEqual(t, http.StatusTooManyRequests, w.Code)
	}
	w = doReq(http.MethodPost, "/api/v1/subsite-admin/security/smtp/test", map[string]any{
		"smtp_host": "127.0.0.1",
		"smtp_port": 587,
	})
	require.Equal(t, http.StatusTooManyRequests, w.Code)

	// 4. NEW-A1: All 8 self-operated group write mutations enforce step-up!
	allowStepUp = false
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/groups"},
		{http.MethodPut, "/api/v1/subsite-admin/self-operated/groups/1"},
		{http.MethodPatch, "/api/v1/subsite-admin/self-operated/groups/1/status"},
		{http.MethodPut, "/api/v1/subsite-admin/self-operated/groups/1/status"},
		{http.MethodPatch, "/api/v1/subsite-admin/self-operated/groups/1/funding-mode"},
		{http.MethodPut, "/api/v1/subsite-admin/self-operated/groups/1/funding-mode"},
		{http.MethodPut, "/api/v1/subsite-admin/self-operated/groups/1/accounts"},
		{http.MethodDelete, "/api/v1/subsite-admin/self-operated/groups/1"},
	} {
		w = doReq(tc.method, tc.path, map[string]any{})
		require.Equal(t, http.StatusForbidden, w.Code, "%s %s should require step-up", tc.method, tc.path)
		require.Contains(t, w.Body.String(), "STEP_UP_REQUIRED")
	}

	// 5. Self-operated outbound probe routes attach Heavy() rate limiter (static + runtime bucket check)
	routeSrcBytes, readErr := os.ReadFile("subsite_admin.go")
	require.NoError(t, readErr)
	routeSrc := string(routeSrcBytes)
	for _, needle := range []string{
		`selfAccounts.POST("/models/sync-upstream-preview", stepUp, heavy,`,
		`selfAccounts.POST("/upstream-billing-probe/batch", heavy,`,
		`selfAccounts.POST("/:id/test", heavy,`,
		`selfAccounts.POST("/:id/models/sync-upstream", heavy, stepUp,`,
		`selfAccounts.POST("/:id/upstream-request-id-header/detect", stepUp, heavy,`,
		`selfAccounts.POST("/:id/upstream-billing-probe", heavy,`,
	} {
		require.Contains(t, routeSrc, needle)
	}
	allowStepUp = true
	wProbe := doReq(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/models/sync-upstream-preview", map[string]any{})
	require.NotEqual(t, http.StatusTooManyRequests, wProbe.Code)
	wProbeLimit := doReq(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/1/test", map[string]any{})
	require.Equal(t, http.StatusTooManyRequests, wProbeLimit.Code, "second Heavy() probe should hit heavy_rpm=1 rate limit")
	wSyncLimit := doReq(http.MethodPost, "/api/v1/subsite-admin/self-operated/accounts/1/models/sync-upstream", map[string]any{})
	require.Equal(t, http.StatusTooManyRequests, wSyncLimit.Code, "sync-upstream must share Heavy() rate limit bucket")
	heavyKeys, keyErr := rdb.Keys(context.Background(), "*heavy*").Result()
	require.NoError(t, keyErr)
	require.NotEmpty(t, heavyKeys, "self-operated outbound probes must hit panelRateLimiter.Heavy()")

	// 6. Removed Channel C direct gateway refund routes MUST return 404 Not Found
	for _, removedPath := range []string{
		"/api/v1/subsite-admin/orders/801/refund",
		"/api/v1/subsite-admin/orders/801/refund/query",
	} {
		wRemoved := doReq(http.MethodPost, removedPath, map[string]any{"amount": 10})
		require.Equal(t, http.StatusNotFound, wRemoved.Code, "removed route %s MUST return 404", removedPath)
	}
}

func TestSubsiteAdminRoutes_NilStepUpFailsClosed503(t *testing.T) {
	gin.SetMode(gin.TestMode)

	sub := &service.Subsite{
		ID:          77,
		OwnerUserID: 101,
		Status:      service.SubsiteStatusActive,
		SiteName:    "FailClosed Sub",
	}
	subRepo := &routeTestSubsiteRepo{subsite: sub}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &handler.Handlers{SubsiteAdmin: handler.NewSubsiteAdminHandler(consoleSvc)}

	passthroughJWT := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: sub.OwnerUserID, Concurrency: 1})
		c.Next()
	})
	passthroughOwner := middleware.SubsiteOwnerAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeySubsiteOwnerSubsite), sub)
		c.Next()
	})

	r := gin.New()
	v1 := r.Group("/api/v1")
	// Passing nil subsiteOwnerStepUp must fail closed (503), never silently pass through.
	RegisterSubsiteAdminRoutes(v1, h, passthroughJWT, nil, passthroughOwner, nil, nil)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/subsite-admin/users/batch"},
		{http.MethodPut, "/api/v1/subsite-admin/security/smtp"},
		{http.MethodGet, "/api/v1/subsite-admin/usage/export"},
		{http.MethodPost, "/api/v1/subsite-admin/balance-transfers"},
		{http.MethodPost, "/api/v1/subsite-admin/self-operated/groups"},
		{http.MethodPut, "/api/v1/subsite-admin/groups/auto-sync-rule"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code, "%s %s must fail closed with 503 when stepUp is nil", tc.method, tc.path)
		require.Contains(t, w.Body.String(), "STEP_UP_UNAVAILABLE", tc.path)
	}

	// Non-step-up route remains reachable and does not return STEP_UP_UNAVAILABLE.
	wRead := httptest.NewRecorder()
	r.ServeHTTP(wRead, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/brand", nil))
	require.NotContains(t, wRead.Body.String(), "STEP_UP_UNAVAILABLE")
}

func TestSubsiteAdminRoutes_HeavyRateLimiterCoversAggregationAndDomainProbes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mr, err := miniredis.Run()
	require.NoError(t, err)
	t.Cleanup(mr.Close)

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	sub := &service.Subsite{
		ID:          77,
		OwnerUserID: 202,
		Status:      service.SubsiteStatusActive,
		SiteName:    "HeavyLimit Sub",
	}
	subRepo := &routeTestSubsiteRepo{subsite: sub}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &handler.Handlers{SubsiteAdmin: handler.NewSubsiteAdminHandler(consoleSvc)}

	passthroughJWT := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: sub.OwnerUserID, Concurrency: 1})
		c.Next()
	})
	passthroughOwner := middleware.SubsiteOwnerAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeySubsiteOwnerSubsite), sub)
		c.Next()
	})
	allowStepUp := middleware.SubsiteOwnerStepUpMiddleware(func(c *gin.Context) { c.Next() })

	rateLimitSettings := service.NewSettingService(&scopedPaymentRateSettings{}, nil)
	panelRateLimiter := middleware.NewPanelRateLimiter(rdb, rateLimitSettings)

	r := gin.New()
	v1 := r.Group("/api/v1")
	RegisterSubsiteAdminRoutes(v1, h, passthroughJWT, nil, passthroughOwner, allowStepUp, panelRateLimiter)

	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/subsite-admin/usage"},
		{http.MethodGet, "/api/v1/subsite-admin/usage/stats"},
		{http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/trend"},
		{http.MethodGet, "/api/v1/subsite-admin/usage/dashboard/models"},
		{http.MethodGet, "/api/v1/subsite-admin/usage/export"},
		{http.MethodGet, "/api/v1/subsite-admin/usage/users"},
		{http.MethodGet, "/api/v1/subsite-admin/usage/api-keys"},
		{http.MethodGet, "/api/v1/subsite-admin/usage/groups"},
		{http.MethodGet, "/api/v1/subsite-admin/orders"},
		{http.MethodGet, "/api/v1/subsite-admin/commission-ledger"},
		{http.MethodGet, "/api/v1/subsite-admin/audit-logs"},
		{http.MethodGet, "/api/v1/subsite-admin/groups/toggle-history"},
		{http.MethodPost, "/api/v1/subsite-admin/domains/wildcard"},
		{http.MethodPost, "/api/v1/subsite-admin/domains/1/verify-dns"},
		{http.MethodPost, "/api/v1/subsite-admin/domains/1/check-cname"},
		{http.MethodPost, "/api/v1/subsite-admin/domains/1/check-https"},
		{http.MethodDelete, "/api/v1/subsite-admin/domains/1"},
	}

	for _, tc := range cases {
		mr.FlushAll()

		// First call consumes heavy_rpm=1 bucket (not rate-limited).
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, httptest.NewRequest(tc.method, tc.path, nil))
		require.NotEqual(t, http.StatusTooManyRequests, w1.Code, "first call to %s %s should pass heavy limiter", tc.method, tc.path)

		// Second call in the same window must hit panelRateLimiter.Heavy() -> 429.
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, http.StatusTooManyRequests, w2.Code, "second call to %s %s must be rate-limited by Heavy()", tc.method, tc.path)

		heavyKeys, keyErr := rdb.Keys(context.Background(), "*heavy*").Result()
		require.NoError(t, keyErr)
		require.NotEmpty(t, heavyKeys, "%s %s must record a heavy rate-limit bucket", tc.method, tc.path)
	}
}
