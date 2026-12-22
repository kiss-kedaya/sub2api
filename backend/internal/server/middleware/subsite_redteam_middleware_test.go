//go:build unit

package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// --- Red-Team middleware stubs ---

type rtMWSubsiteRepo struct {
	service.SubsiteRepository
	subsites map[int64]*service.Subsite
	domains  map[string]*service.SubsiteDomain
}

func (r *rtMWSubsiteRepo) GetTenantByDomain(_ context.Context, domain string) (*service.SubsiteTenant, error) {
	d, ok := r.domains[domain]
	if !ok {
		return nil, service.ErrSubsiteDomainNotFound
	}
	s, ok := r.subsites[d.SubsiteID]
	if !ok {
		return nil, service.ErrSubsiteNotFound
	}
	return s.ToTenant(d.Domain, d.Status), nil
}

func (r *rtMWSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*service.Subsite, error) {
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteNotFound
}

type rtMWUserRepo struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *rtMWUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

func (r *rtMWUserRepo) GetUserAvatar(_ context.Context, _ int64) (*service.UserAvatar, error) {
	return nil, nil
}

type rtMWPersonalKeyAuth struct {
	userID int64
	prefix string
}

func (a *rtMWPersonalKeyAuth) Authenticate(_ context.Context, _ string, _ string) (*service.UserPersonalAPIKey, error) {
	return &service.UserPersonalAPIKey{
		UserID:    a.userID,
		KeyPrefix: a.prefix,
	}, nil
}

type rtMWStepUpGrantCache struct {
	service.TotpCache
	grants map[string]time.Duration
}

func rtGrantKey(userID int64, session string, factor service.Factor) string {
	return fmt.Sprintf("%d|%s|%s", userID, session, factor)
}

func (c *rtMWStepUpGrantCache) HasStepUpGrant(_ context.Context, userID int64, session string, factor service.Factor) (bool, error) {
	rem, ok := c.grants[rtGrantKey(userID, session, factor)]
	return ok && rem > 0, nil
}

func (c *rtMWStepUpGrantCache) StepUpGrantRemaining(_ context.Context, userID int64, session string, factor service.Factor) (time.Duration, bool, error) {
	rem, ok := c.grants[rtGrantKey(userID, session, factor)]
	if !ok || rem <= 0 {
		return 0, false, nil
	}
	return rem, true, nil
}

type rtMWSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *rtMWSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func newRedTeamMWSubsiteService() *service.SubsiteService {
	repo := &rtMWSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubA"},
			2: {ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusPending, SiteName: "SubPending"},
			3: {ID: 3, OwnerUserID: 30, Status: service.SubsiteStatusSuspended, SiteName: "SubSuspended"},
			4: {ID: 4, OwnerUserID: 40, Status: service.SubsiteStatusClosed, SiteName: "SubClosed"},
		},
		domains: map[string]*service.SubsiteDomain{
			"sub-a.example.test":      {ID: 1, SubsiteID: 1, Domain: "sub-a.example.test", Status: service.SubsiteDomainStatusActive},
			"unverified.example.test": {ID: 2, SubsiteID: 1, Domain: "unverified.example.test", Status: service.SubsiteDomainStatusPendingDNS},
			"dns-only.example.test":   {ID: 3, SubsiteID: 1, Domain: "dns-only.example.test", Status: service.SubsiteDomainStatusDNSVerified},
			"revoked.example.test":    {ID: 4, SubsiteID: 1, Domain: "revoked.example.test", Status: service.SubsiteDomainStatusRevoked},
			"disabled.example.test":   {ID: 5, SubsiteID: 1, Domain: "disabled.example.test", Status: service.SubsiteDomainStatusDisabled},
			"pending.example.test":    {ID: 6, SubsiteID: 2, Domain: "pending.example.test", Status: service.SubsiteDomainStatusActive},
			"suspended.example.test":  {ID: 7, SubsiteID: 3, Domain: "suspended.example.test", Status: service.SubsiteDomainStatusActive},
			"closed.example.test":     {ID: 8, SubsiteID: 4, Domain: "closed.example.test", Status: service.SubsiteDomainStatusActive},
		},
	}
	settingSvc := service.NewSettingService(&stubSubsiteOwnerSettingRepo{
		values: map[string]string{service.SettingKeySubsiteEnabled: "true"},
	}, &config.Config{})
	return service.NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
}

// 1. Host / X-Forwarded-Host Spoofing
func TestRedTeamMiddleware_HostAndXForwardedHostSpoofing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subSvc := newRedTeamMWSubsiteService()
	secret := "redteam-edge-secret-998877"
	cfg := &config.Config{
		Subsite: config.SubsiteConfig{EdgeSecret: secret},
	}

	r := gin.New()
	r.Use(SubsiteTenant(subSvc, cfg))
	r.GET("/api/v1/whoami", func(c *gin.Context) {
		tenant, ok := GetSubsiteTenantFromContext(c)
		if !ok {
			c.JSON(http.StatusOK, gin.H{"tenant": "main"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"tenant": tenant.Domain, "subsite_id": tenant.ID})
	})
	r.GET("/", func(c *gin.Context) {
		c.String(http.StatusOK, "main-home")
	})

	// 1. External attacker spoofs X-Forwarded-Host, X-Subsite-Host, AND Host without X-Subsite-Edge-Secret -> MUST ignore
	req := httptest.NewRequest(http.MethodGet, "/api/v1/whoami", nil)
	req.Host = "sub-a.example.test"
	req.Header.Set("X-Forwarded-Host", "sub-a.example.test")
	req.Header.Set(SubsiteHostHeader, "sub-a.example.test")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"tenant":"main"`)
	require.Contains(t, w.Header().Get("Vary"), "Host")

	// 2. Non-empty mismatched X-Subsite-Edge-Secret -> MUST fail closed with neutral 503
	// (never leak main-site HTML/API on edge secret rotation mismatch or spoofed header)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/whoami", nil)
	req.Host = "sub-a.example.test"
	req.Header.Set(SubsiteEdgeSecretHeader, "wrong-edge-secret")
	req.Header.Set("X-Forwarded-Host", "sub-a.example.test")
	req.Header.Set(SubsiteHostHeader, "sub-a.example.test")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Contains(t, w.Body.String(), "SERVICE_UNAVAILABLE")
	require.NotContains(t, strings.ToLower(w.Body.String()), "main")
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")

	// 3. Even WITH valid secret, X-Forwarded-Host MUST NEVER be trusted when X-Subsite-Host is empty;
	// and because a valid X-Subsite-Edge-Secret means the request came via subsite edge ingress
	// (bypassing main-site WAF), it MUST fail closed (421) rather than falling through to main site (N-1).
	req = httptest.NewRequest(http.MethodGet, "/api/v1/whoami", nil)
	req.Host = "main.example.test"
	req.Header.Set(SubsiteEdgeSecretHeader, secret)
	req.Header.Set("X-Forwarded-Host", "sub-a.example.test")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusMisdirectedRequest, w.Code)
	require.Contains(t, w.Body.String(), "HOST_REQUIRED")
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	// 4. Valid secret + X-Subsite-Host overrides spoofed X-Forwarded-Host
	req = httptest.NewRequest(http.MethodGet, "/api/v1/whoami", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, secret)
	req.Header.Set(SubsiteHostHeader, "sub-a.example.test")
	req.Header.Set("X-Forwarded-Host", "suspended.example.test")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"tenant":"sub-a.example.test"`)

	// 5. Empty EdgeSecret in config -> fails safe (never trusts subsite headers)
	rEmpty := gin.New()
	rEmpty.Use(SubsiteTenant(subSvc, &config.Config{}))
	rEmpty.GET("/api/v1/whoami", func(c *gin.Context) {
		_, ok := GetSubsiteTenantFromContext(c)
		c.JSON(http.StatusOK, gin.H{"has_tenant": ok})
	})
	req = httptest.NewRequest(http.MethodGet, "/api/v1/whoami", nil)
	req.Host = "sub-a.example.test"
	req.Header.Set(SubsiteHostHeader, "sub-a.example.test")
	req.Header.Set("X-Forwarded-Host", "sub-a.example.test")
	w = httptest.NewRecorder()
	rEmpty.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"has_tenant":false`)

	// 6. Suspended & closed subsites return neutral 503 with Cache-Control: no-store
	for _, blockedHost := range []string{"suspended.example.test", "closed.example.test"} {
		reqAPI := httptest.NewRequest(http.MethodGet, "/api/v1/whoami", nil)
		reqAPI.Header.Set(SubsiteEdgeSecretHeader, secret)
		reqAPI.Header.Set(SubsiteHostHeader, blockedHost)
		wAPI := httptest.NewRecorder()
		r.ServeHTTP(wAPI, reqAPI)
		require.Equal(t, http.StatusServiceUnavailable, wAPI.Code)
		require.Equal(t, "no-store", wAPI.Header().Get("Cache-Control"))
		require.Contains(t, wAPI.Body.String(), "SERVICE_UNAVAILABLE")
		require.NotContains(t, strings.ToLower(wAPI.Body.String()), "subsite")

		reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
		reqHTML.Header.Set(SubsiteEdgeSecretHeader, secret)
		reqHTML.Header.Set(SubsiteHostHeader, blockedHost)
		wHTML := httptest.NewRecorder()
		r.ServeHTTP(wHTML, reqHTML)
		require.Equal(t, http.StatusServiceUnavailable, wHTML.Code)
		require.NotContains(t, wHTML.Body.String(), "main-home")
	}
}

// 2. uak_ Personal API Key Blocking (read + write + path obfuscation + both middleware layers)
func TestRedTeamMiddleware_PersonalAPIKeyUAKBlocking(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subSvc := newRedTeamMWSubsiteService()
	userRepo := &rtMWUserRepo{
		users: map[int64]*service.User{
			10: {ID: 10, Email: "owner-a@example.test", Role: service.RoleUser, Status: service.StatusActive, Concurrency: 5},
		},
	}
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	validUAK := service.UserPersonalAPIKeyPrefix + strings.Repeat("a", service.UserPersonalAPIKeyLength-len(service.UserPersonalAPIKeyPrefix))
	require.True(t, service.IsUserPersonalAPIKeyFormat(validUAK))

	r := gin.New()
	authMW := func(c *gin.Context) {
		rawKey, isPersonal := extractPersonalAPIKeyFromRequest(c)
		require.True(t, isPersonal)
		authenticatePersonalAPIKey(c, rawKey, &rtMWPersonalKeyAuth{userID: 10, prefix: "uak_aaaa"}, nil, userSvc, nil, nil)
	}
	ownerMW := gin.HandlerFunc(NewSubsiteOwnerAuthMiddleware(subSvc))
	g := r.Group("/api/v1/subsite-admin", authMW, ownerMW)
	ok := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) }
	g.GET("/overview", ok)
	g.GET("/users", ok)
	g.GET("/audit-logs", ok)
	g.PUT("/brand", ok)
	g.POST("/redeem-codes", ok)
	g.POST("/users/:id/reset-password", ok)

	endpoints := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/subsite-admin/overview"},
		{http.MethodGet, "/api/v1/subsite-admin/users"},
		{http.MethodGet, "/api/v1/subsite-admin/audit-logs"},
		{http.MethodPut, "/api/v1/subsite-admin/brand"},
		{http.MethodPost, "/api/v1/subsite-admin/redeem-codes"},
		{http.MethodPost, "/api/v1/subsite-admin/users/101/reset-password"},
	}
	// Test BOTH X-API-Key and Authorization: Bearer transport headers
	for _, ep := range endpoints {
		for _, hdr := range []string{"X-API-Key", "Authorization"} {
			req := httptest.NewRequest(ep.method, ep.path, nil)
			if hdr == "X-API-Key" {
				req.Header.Set("X-API-Key", validUAK)
			} else {
				req.Header.Set("Authorization", "Bearer "+validUAK)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusForbidden, w.Code, "uak_ via %s MUST be blocked on %s %s", hdr, ep.method, ep.path)
			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			require.Equal(t, "PERSONAL_API_KEY_FORBIDDEN", body["code"])
		}
	}

	// Path-cleaning traversal bypass check at matcher (blocked regardless of allowAPIKeyWrite)
	for _, allowWrite := range []bool{false, true} {
		forbidden, _, _ := checkPersonalAPIKeyRouteAccess(http.MethodGet, "", "/api/v1/subsite-admin//overview", allowWrite)
		require.True(t, forbidden)
		forbidden, _, _ = checkPersonalAPIKeyRouteAccess(http.MethodPost, "", "/api/v1/user/../subsite-admin/redeem-codes", allowWrite)
		require.True(t, forbidden)
		forbidden, _, _ = checkPersonalAPIKeyRouteAccess(http.MethodGet, "", "/api/v1/subsite-admin", allowWrite)
		require.True(t, forbidden)
	}

	// Defense-in-depth directly at SubsiteOwnerAuthMiddleware (even if upstream skipped path check)
	rDirect := newTestSubsiteOwnerEngine(subSvc, 10, service.AuditAuthMethodUserAPIKey)
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/subsite-admin/overview"},
		{http.MethodPost, "/api/v1/subsite-admin/redeem-codes"},
	} {
		w := httptest.NewRecorder()
		rDirect.ServeHTTP(w, httptest.NewRequest(ep.method, ep.path, nil))
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")
	}

	// Machine admin API key also rejected at SubsiteOwnerAuthMiddleware
	rMachine := newTestSubsiteOwnerEngine(subSvc, 10, service.AuditAuthMethodAdminAPIKey)
	wMachine := httptest.NewRecorder()
	rMachine.ServeHTTP(wMachine, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusForbidden, wMachine.Code)
	require.Contains(t, wMachine.Body.String(), "SUBSITE_HUMAN_SESSION_REQUIRED")
}

// 3. Subsite Lifecycle Write Gating & Non-Owner Isolation
func TestRedTeamMiddleware_SubsiteLifecycleWriteGating(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subSvc := newRedTeamMWSubsiteService()

	mountForUser := func(userID int64, role string) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(ContextKeyUser), AuthSubject{UserID: userID})
			c.Set(string(ContextKeyUserRole), role)
			c.Set("auth_method", service.AuditAuthMethodJWT)
			c.Next()
		})
		g := r.Group("/api/v1/subsite-admin", gin.HandlerFunc(NewSubsiteOwnerAuthMiddleware(subSvc)))
		ok := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) }
		g.GET("/overview", ok)
		g.GET("/commission-ledger", ok)
		g.GET("/audit-logs", ok)
		g.PUT("/brand", ok)
		g.POST("/domains", ok)
		g.POST("/domains/:id/verify-dns", ok)
		g.DELETE("/domains/:id", ok)
		g.PUT("/groups/:group_id", ok)
		g.POST("/announcements", ok)
		g.PUT("/users/:id/status", ok)
		g.POST("/users/:id/reset-password", ok)
		g.POST("/users/:id/api-keys/:key_id/disable", ok)
		g.POST("/commission/transfer-to-balance", ok)
		g.POST("/redeem-codes", ok)
		g.POST("/redeem-codes/:id/revoke", ok)
		g.POST("/balance-transfers", ok)
		g.POST("/tickets", ok)
		return r
	}

	// A. Pending owner (user 20): allowed brand + domain setup, blocked from financial/user/content mutations
	rPending := mountForUser(20, service.RoleUser)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/subsite-admin/overview"},
		{http.MethodPut, "/api/v1/subsite-admin/brand"},
		{http.MethodPost, "/api/v1/subsite-admin/domains"},
		{http.MethodPost, "/api/v1/subsite-admin/domains/1/verify-dns"},
		{http.MethodDelete, "/api/v1/subsite-admin/domains/1"},
	} {
		w := httptest.NewRecorder()
		rPending.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, http.StatusOK, w.Code, "pending should allow %s %s", tc.method, tc.path)
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPut, "/api/v1/subsite-admin/groups/1"},
		{http.MethodPost, "/api/v1/subsite-admin/announcements"},
		{http.MethodPut, "/api/v1/subsite-admin/users/101/status"},
		{http.MethodPost, "/api/v1/subsite-admin/users/101/reset-password"},
		{http.MethodPost, "/api/v1/subsite-admin/users/101/api-keys/501/disable"},
		{http.MethodPost, "/api/v1/subsite-admin/commission/transfer-to-balance"},
		{http.MethodPost, "/api/v1/subsite-admin/redeem-codes"},
		{http.MethodPost, "/api/v1/subsite-admin/redeem-codes/1/revoke"},
		{http.MethodPost, "/api/v1/subsite-admin/balance-transfers"},
		{http.MethodPost, "/api/v1/subsite-admin/tickets"},
	} {
		w := httptest.NewRecorder()
		rPending.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, http.StatusForbidden, w.Code, "pending MUST block %s %s", tc.method, tc.path)
		require.Contains(t, w.Body.String(), "SUBSITE_PENDING_APPROVAL")
	}

	// B. Suspended (user 30) & Closed (user 40) owners: read-only GET allowed, ALL writes blocked with SUBSITE_INACTIVE
	for _, uid := range []int64{30, 40} {
		rInactive := mountForUser(uid, service.RoleUser)
		for _, getPath := range []string{"/api/v1/subsite-admin/overview", "/api/v1/subsite-admin/commission-ledger", "/api/v1/subsite-admin/audit-logs"} {
			w := httptest.NewRecorder()
			rInactive.ServeHTTP(w, httptest.NewRequest(http.MethodGet, getPath, nil))
			require.Equal(t, http.StatusOK, w.Code, "inactive owner %d should still read %s", uid, getPath)
		}
		for _, write := range []struct{ method, path string }{
			{http.MethodPut, "/api/v1/subsite-admin/brand"},
			{http.MethodPost, "/api/v1/subsite-admin/domains"},
			{http.MethodPost, "/api/v1/subsite-admin/domains/1/verify-dns"},
			{http.MethodDelete, "/api/v1/subsite-admin/domains/1"},
			{http.MethodPut, "/api/v1/subsite-admin/groups/1"},
			{http.MethodPost, "/api/v1/subsite-admin/redeem-codes"},
			{http.MethodPost, "/api/v1/subsite-admin/balance-transfers"},
			{http.MethodPost, "/api/v1/subsite-admin/commission/transfer-to-balance"},
			{http.MethodPost, "/api/v1/subsite-admin/users/101/reset-password"},
			{http.MethodPost, "/api/v1/subsite-admin/tickets"},
		} {
			w := httptest.NewRecorder()
			rInactive.ServeHTTP(w, httptest.NewRequest(write.method, write.path, nil))
			require.Equal(t, http.StatusForbidden, w.Code, "inactive owner %d MUST block %s %s", uid, write.method, write.path)
			require.Contains(t, w.Body.String(), "SUBSITE_INACTIVE")
		}
	}

	// C. Non-owner user (even with RoleAdmin) gets 403 SUBSITE_NOT_OWNER
	for _, role := range []string{service.RoleUser, service.RoleAdmin} {
		rNonOwner := mountForUser(999, role)
		w := httptest.NewRecorder()
		rNonOwner.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "SUBSITE_NOT_OWNER")
	}
}

// 4. Mandatory 2FA + Step-Up Gate on ALL 6 Sensitive / Money Owner Routes
func TestRedTeamMiddleware_Mandatory2FAAndStepUpGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subSvc := newRedTeamMWSubsiteService()

	// Explicitly disable global admin step-up toggle to prove subsite owner routes IGNORE it!
	globalSettingsOff := service.NewSettingService(&rtMWSettingRepo{
		values: map[string]string{
			service.SettingKeyStepUpEnabled: "false",
		},
	}, &config.Config{})
	enabled, err := globalSettingsOff.IsStepUpEnabledStrict(context.Background())
	require.NoError(t, err)
	require.False(t, enabled, "sanity check: global admin step_up_enabled is false")

	sixSensitiveRoutes := []struct {
		routePattern string
		concretePath string
	}{
		{"/users/:id/reset-password", "/api/v1/subsite-admin/users/101/reset-password"},
		{"/users/:id/api-keys/:key_id/disable", "/api/v1/subsite-admin/users/101/api-keys/501/disable"},
		{"/commission/transfer-to-balance", "/api/v1/subsite-admin/commission/transfer-to-balance"},
		{"/redeem-codes", "/api/v1/subsite-admin/redeem-codes"},
		{"/redeem-codes/:id/revoke", "/api/v1/subsite-admin/redeem-codes/701/revoke"},
		{"/balance-transfers", "/api/v1/subsite-admin/balance-transfers"},
		{"/orders/:id/refund-request", "/api/v1/subsite-admin/orders/801/refund-request"},
		{"/users/:id/bonus-clawback", "/api/v1/subsite-admin/users/101/bonus-clawback"},
		{"/users/:id/balance-clawback", "/api/v1/subsite-admin/users/101/balance-clawback"},
	}

	// Static verification against production routes/subsite_admin.go so no route can silently drop stepUp
	routeFileBytes, readErr := os.ReadFile(filepath.Join("..", "routes", "subsite_admin.go"))
	require.NoError(t, readErr)
	routeSrc := string(routeFileBytes)
	for _, rt := range sixSensitiveRoutes {
		needle := fmt.Sprintf(`group.POST("%s", stepUp,`, rt.routePattern)
		require.Contains(t, routeSrc, needle, "production route %s MUST attach stepUp middleware", rt.routePattern)
	}

	mountSixRoutes := func(owner *service.User, sessionID string, grants map[string]time.Duration) *gin.Engine {
		userRepo := &rtMWUserRepo{users: map[int64]*service.User{owner.ID: owner}}
		userSvc := service.NewUserService(userRepo, nil, nil, nil)
		grantCache := &rtMWStepUpGrantCache{grants: grants}
		totpSvc := service.NewTotpService(userRepo, nil, grantCache, globalSettingsOff, nil, nil)

		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(ContextKeyUser), AuthSubject{UserID: owner.ID})
			c.Set(string(ContextKeyUserRole), owner.Role)
			c.Set("auth_method", service.AuditAuthMethodJWT)
			if sessionID != "" {
				c.Set(ContextKeySessionID, sessionID)
			}
			c.Next()
		})
		g := r.Group("/api/v1/subsite-admin",
			gin.HandlerFunc(NewSubsiteOwnerAuthMiddleware(subSvc)),
			gin.HandlerFunc(NewSubsiteOwnerStepUpMiddleware(totpSvc, userSvc)),
		)
		ok := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) }
		for _, rt := range sixSensitiveRoutes {
			g.POST(rt.routePattern, ok)
		}
		return r
	}

	// Case A: Owner WITHOUT 2FA enabled -> ALL 6 routes rejected with 403 STEP_UP_TOTP_NOT_ENABLED
	ownerNo2FA := &service.User{ID: 10, Email: "owner-a@example.test", Role: service.RoleUser, Status: service.StatusActive, TotpEnabled: false}
	rNo2FA := mountSixRoutes(ownerNo2FA, "sess-1", map[string]time.Duration{})
	for _, rt := range sixSensitiveRoutes {
		w := httptest.NewRecorder()
		rNo2FA.ServeHTTP(w, httptest.NewRequest(http.MethodPost, rt.concretePath, nil))
		require.Equal(t, http.StatusForbidden, w.Code, "owner without 2FA MUST be blocked on %s", rt.concretePath)
		require.Contains(t, w.Body.String(), "STEP_UP_TOTP_NOT_ENABLED")
	}

	// Case B: Owner WITH 2FA enabled, expired grant (<=0) or grant bound to a DIFFERENT session -> ALL 6 routes rejected with 403 STEP_UP_REQUIRED
	ownerWith2FA := &service.User{ID: 10, Email: "owner-a@example.test", Role: service.RoleUser, Status: service.StatusActive, TotpEnabled: true}
	rExpired := mountSixRoutes(ownerWith2FA, "sess-current", map[string]time.Duration{
		rtGrantKey(10, "sess-current", service.FactorTOTP): 0,
		rtGrantKey(10, "sess-other", service.FactorTOTP):   4 * time.Minute,
	})
	for _, rt := range sixSensitiveRoutes {
		w := httptest.NewRecorder()
		rExpired.ServeHTTP(w, httptest.NewRequest(http.MethodPost, rt.concretePath, nil))
		require.Equal(t, http.StatusForbidden, w.Code, "owner with expired/foreign-session step-up MUST be blocked on %s", rt.concretePath)
		require.Contains(t, w.Body.String(), "STEP_UP_REQUIRED")
		require.Empty(t, w.Header().Get(StepUpSkippedHeader))
	}

	// Case C: Owner WITH 2FA enabled + fresh grant on current session -> ALL 6 routes succeed and emit StepUpSkippedHeader
	rValid := mountSixRoutes(ownerWith2FA, "sess-current", map[string]time.Duration{
		rtGrantKey(10, "sess-current", service.FactorTOTP): 3 * time.Minute,
	})
	for _, rt := range sixSensitiveRoutes {
		w := httptest.NewRecorder()
		rValid.ServeHTTP(w, httptest.NewRequest(http.MethodPost, rt.concretePath, nil))
		require.Equal(t, http.StatusOK, w.Code, "owner with active step-up grant should pass %s", rt.concretePath)
		require.Equal(t, "1", w.Header().Get(StepUpSkippedHeader))
		require.NotEmpty(t, w.Header().Get(StepUpRemainingHeader))
	}

	// Case D: Nil TotpService/UserService fails closed (503 STEP_UP_UNAVAILABLE)
	rFailClosed := gin.New()
	rFailClosed.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyUser), AuthSubject{UserID: 10})
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Next()
	})
	rFailClosed.POST("/api/v1/subsite-admin/redeem-codes",
		gin.HandlerFunc(NewSubsiteOwnerAuthMiddleware(subSvc)),
		gin.HandlerFunc(NewSubsiteOwnerStepUpMiddleware(nil, nil)),
		func(c *gin.Context) { c.Status(http.StatusOK) },
	)
	wFail := httptest.NewRecorder()
	rFailClosed.ServeHTTP(wFail, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/redeem-codes", nil))
	require.Equal(t, http.StatusServiceUnavailable, wFail.Code)
	require.Contains(t, wFail.Body.String(), "STEP_UP_UNAVAILABLE")
}

// 5. CORS Origin Boundary
func TestRedTeamMiddleware_CORSOriginBoundary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subSvc := newRedTeamMWSubsiteService()
	corsCfg := config.CORSConfig{
		AllowedOrigins:   []string{"https://main.example.test"},
		AllowCredentials: true,
	}

	r := gin.New()
	r.Use(CORSWithDynamicOriginValidator(corsCfg, SubsiteCORSOriginValidator(subSvc)))
	r.POST("/api/v1/auth/oauth/github/start", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	r.GET("/api/v1/admin/subsites", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	r.GET("/api/v1/user/profile", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	r.GET("/api/v1/subsite-admin/overview", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	r.POST("/api/v1/auth/subsite-ticket", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	r.GET("/api/v1/ping", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"pong": true}) })

	// Active subsite HTTPS origin on cross-origin OAuth broker start path:
	// strictly echoed single origin + credentials + Vary: Origin + 204 preflight.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/github/start", nil)
	req.Header.Set("Origin", "https://sub-a.example.test")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, []string{"https://sub-a.example.test"}, w.Header().Values("Access-Control-Allow-Origin"))
	require.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))
	require.Contains(t, w.Header().Get("Vary"), "Origin")

	reqPre := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/oauth/github/start", nil)
	reqPre.Header.Set("Origin", "https://sub-a.example.test")
	wPre := httptest.NewRecorder()
	r.ServeHTTP(wPre, reqPre)
	require.Equal(t, http.StatusNoContent, wPre.Code)
	require.Equal(t, "https://sub-a.example.test", wPre.Header().Get("Access-Control-Allow-Origin"))

	// P1-1: Active subsite origin MUST NOT receive ACAO/ACAC on admin, user, subsite-admin,
	// subsite-ticket, path-traversal, or generic API routes (only /api/v1/auth/oauth/*).
	restrictedPaths := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/admin/subsites"},
		{http.MethodGet, "/api/v1/user/profile"},
		{http.MethodGet, "/api/v1/subsite-admin/overview"},
		{http.MethodPost, "/api/v1/auth/subsite-ticket"},
		{http.MethodGet, "/api/v1/ping"},
		{http.MethodPost, "/api/v1/auth/oauth/../subsite-ticket"},
	}
	for _, rp := range restrictedPaths {
		t.Run("active_subsite_blocked_on_"+rp.path, func(t *testing.T) {
			reqR := httptest.NewRequest(rp.method, rp.path, nil)
			reqR.Header.Set("Origin", "https://sub-a.example.test")
			wR := httptest.NewRecorder()
			r.ServeHTTP(wR, reqR)
			require.Empty(t, wR.Header().Get("Access-Control-Allow-Origin"), "active subsite origin MUST NOT receive ACAO on %s", rp.path)
			require.Empty(t, wR.Header().Get("Access-Control-Allow-Credentials"), "active subsite origin MUST NOT receive ACAC on %s", rp.path)

			reqOpt := httptest.NewRequest(http.MethodOptions, rp.path, nil)
			reqOpt.Header.Set("Origin", "https://sub-a.example.test")
			wOpt := httptest.NewRecorder()
			r.ServeHTTP(wOpt, reqOpt)
			require.Equal(t, http.StatusForbidden, wOpt.Code, "preflight for active subsite origin on %s MUST 403", rp.path)
			require.Empty(t, wOpt.Header().Get("Access-Control-Allow-Origin"))
		})
	}

	// Unverified, inactive, HTTP-downgraded, port-smuggled, and spoofed origins MUST NOT get ACAO or Allow-Credentials
	// even on the permitted OAuth start path.
	blockedOrigins := []string{
		"https://unverified.example.test",
		"https://dns-only.example.test",
		"https://revoked.example.test",
		"https://disabled.example.test",
		"https://pending.example.test",
		"https://suspended.example.test",
		"https://closed.example.test",
		"http://sub-a.example.test",
		"https://sub-a.example.test:8443",
		"https://evil.sub-a.example.test",
		"https://sub-a.example.test.evil.test",
		"https://sub-a.example.test@evil.test",
		"https://sub-a.example.test/extra",
		"https://sub-a.example.test?q=1",
		"https://sub-a.example.test\r\n",
		"https://sub-a.example.test\\evil.test",
		"null",
	}
	for _, origin := range blockedOrigins {
		t.Run("blocked_origin_"+fmt.Sprintf("%q", origin), func(t *testing.T) {
			reqPost := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/github/start", nil)
			reqPost.Header.Set("Origin", origin)
			wPost := httptest.NewRecorder()
			r.ServeHTTP(wPost, reqPost)
			require.Empty(t, wPost.Header().Get("Access-Control-Allow-Origin"), "blocked origin %q MUST NOT receive ACAO", origin)
			require.Empty(t, wPost.Header().Get("Access-Control-Allow-Credentials"), "blocked origin %q MUST NOT receive Allow-Credentials", origin)

			reqOpt := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/oauth/github/start", nil)
			reqOpt.Header.Set("Origin", origin)
			wOpt := httptest.NewRecorder()
			r.ServeHTTP(wOpt, reqOpt)
			require.Equal(t, http.StatusForbidden, wOpt.Code, "preflight for blocked origin %q MUST 403", origin)
			require.Empty(t, wOpt.Header().Get("Access-Control-Allow-Origin"))
			require.Empty(t, wOpt.Header().Get("Access-Control-Allow-Credentials"))
		})
	}
}

// 6. P0-4: Closed/suspended subsite whose domains were disabled MUST return neutral 503 instead of main site
func TestRedTeamMiddleware_P0_4_ClosedSubsiteWithDisabledDomainReturns503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &rtMWSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			40: {ID: 40, OwnerUserID: 400, Status: service.SubsiteStatusClosed, SiteName: "ClosedSite"},
			41: {ID: 41, OwnerUserID: 401, Status: service.SubsiteStatusSuspended, SiteName: "SuspSite"},
		},
		domains: map[string]*service.SubsiteDomain{
			"closed-disabled.example.test": {ID: 1, SubsiteID: 40, Domain: "closed-disabled.example.test", Status: service.SubsiteDomainStatusDisabled},
			"susp-disabled.example.test":   {ID: 2, SubsiteID: 41, Domain: "susp-disabled.example.test", Status: service.SubsiteDomainStatusDisabled},
			"closed-pending.example.test":  {ID: 3, SubsiteID: 40, Domain: "closed-pending.example.test", Status: service.SubsiteDomainStatusPendingDNS},
		},
	}
	cfg := &config.Config{Subsite: config.SubsiteConfig{EdgeSecret: "mw-secret-p04"}}
	subSvc := service.NewSubsiteService(repo, cfg, nil, nil, nil, nil)

	r := gin.New()
	r.Use(SubsiteTenant(subSvc, cfg))
	r.GET("/api/v1/public/info", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"site": "main"}) })

	for _, host := range []string{"closed-disabled.example.test", "susp-disabled.example.test"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/public/info", nil)
		req.Header.Set(SubsiteEdgeSecretHeader, "mw-secret-p04")
		req.Header.Set(SubsiteHostHeader, host)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code, "blocked subsite domain %q MUST return 503 instead of exposing main site", host)
		require.Contains(t, w.Body.String(), "SERVICE_UNAVAILABLE")
		require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
		require.NotContains(t, w.Body.String(), "ClosedSite")
		require.NotContains(t, w.Body.String(), "SuspSite")
	}

	// Never-verified pending_dns domain arriving via subsite edge ingress MUST fail closed (404)
	// rather than falling through to main site (N-1: blocks WAF bypass & cross-domain fronting).
	reqPend := httptest.NewRequest(http.MethodGet, "/api/v1/public/info", nil)
	reqPend.Header.Set(SubsiteEdgeSecretHeader, "mw-secret-p04")
	reqPend.Header.Set(SubsiteHostHeader, "closed-pending.example.test")
	wPend := httptest.NewRecorder()
	r.ServeHTTP(wPend, reqPend)
	require.Equal(t, http.StatusNotFound, wPend.Code)
	require.Contains(t, wPend.Body.String(), "SITE_NOT_FOUND")
	require.NotContains(t, strings.ToLower(wPend.Body.String()), "subsite")
	require.Equal(t, "no-store", wPend.Header().Get("Cache-Control"))
}

// 7. P1-2: Plaintext subsite tickets MUST NEVER be recorded in audit_logs
func TestRedTeamMiddleware_P1_2_SubsiteTicketAuditOmittedAndRedacted(t *testing.T) {
	for _, route := range []string{"POST /api/v1/auth/subsite-exchange", "POST /api/v1/auth/subsite-ticket", "POST /api/v1/auth/handoff-exchange"} {
		_, inAuth := auditAuthEvents[route]
		require.True(t, inAuth, "route %q must be registered in auditAuthEvents", route)
		_, inOmit := auditBodyOmittedRoutes[route]
		require.True(t, inOmit, "route %q must be registered in auditBodyOmittedRoutes", route)
	}
	redacted := service.RedactAuditBody([]byte(`{"ticket":"plain-ticket-secret-123","subsite_ticket":"plain-subsite-ticket-456","domain":"sub.example.test"}`), "application/json")
	require.NotContains(t, redacted, "plain-ticket-secret-123")
	require.NotContains(t, redacted, "plain-subsite-ticket-456")
	require.Contains(t, redacted, "sub.example.test")
}

// 8. N-1: Valid X-Subsite-Edge-Secret MUST ALWAYS fail closed on missing/unknown/pending/error hosts
// (never c.Next() fall through to main site, closing WAF bypass & cross-domain fronting).
type errLookupSubsiteRepo struct {
	rtMWSubsiteRepo
	lookupErr error
}

func (r *errLookupSubsiteRepo) GetTenantByDomain(_ context.Context, domain string) (*service.SubsiteTenant, error) {
	if r.lookupErr != nil {
		return nil, r.lookupErr
	}
	return r.rtMWSubsiteRepo.GetTenantByDomain(context.Background(), domain)
}

func TestRedTeamMiddleware_N1_ValidEdgeSecretAlwaysFailsClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	secret := "edge-n1-secret-99999"
	repo := &errLookupSubsiteRepo{
		rtMWSubsiteRepo: rtMWSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "ActiveSub"},
				2: {ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusPending, SiteName: "PendingSub"},
			},
			domains: map[string]*service.SubsiteDomain{
				"active.example.test":  {ID: 1, SubsiteID: 1, Domain: "active.example.test", Status: service.SubsiteDomainStatusActive},
				"pending.example.test": {ID: 2, SubsiteID: 2, Domain: "pending.example.test", Status: service.SubsiteDomainStatusActive},
			},
		},
	}
	cfg := &config.Config{Subsite: config.SubsiteConfig{EdgeSecret: secret}}
	subSvc := service.NewSubsiteService(repo, cfg, nil, nil, nil, nil)

	mainReached := 0
	r := gin.New()
	r.Use(SubsiteTenant(subSvc, cfg))
	r.GET("/api/v1/test", func(c *gin.Context) {
		mainReached++
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.GET("/", func(c *gin.Context) {
		mainReached++
		c.String(http.StatusOK, "main-home")
	})

	// 1. Unknown domain with valid edge secret (API) -> 404 JSON, never reaches main site
	req := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
	req.Header.Set(SubsiteEdgeSecretHeader, secret)
	req.Header.Set(SubsiteHostHeader, "unknown.example.test")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "SITE_NOT_FOUND")
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, 0, mainReached)

	// 2. Unknown domain with valid edge secret (browser HTML) -> 404 neutral HTML
	reqHTML := httptest.NewRequest(http.MethodGet, "/", nil)
	reqHTML.Header.Set("Accept", "text/html")
	reqHTML.Header.Set(SubsiteEdgeSecretHeader, secret)
	reqHTML.Header.Set(SubsiteHostHeader, "unknown.example.test")
	wHTML := httptest.NewRecorder()
	r.ServeHTTP(wHTML, reqHTML)
	require.Equal(t, http.StatusNotFound, wHTML.Code)
	require.Contains(t, wHTML.Header().Get("Content-Type"), "text/html")
	require.Equal(t, "no-store", wHTML.Header().Get("Cache-Control"))
	require.Equal(t, 0, mainReached)

	// 3. Pending subsite with valid edge secret -> 404, never reaches main site
	reqPending := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
	reqPending.Header.Set(SubsiteEdgeSecretHeader, secret)
	reqPending.Header.Set(SubsiteHostHeader, "pending.example.test")
	wPending := httptest.NewRecorder()
	r.ServeHTTP(wPending, reqPending)
	require.Equal(t, http.StatusNotFound, wPending.Code)
	require.Contains(t, wPending.Body.String(), "SITE_NOT_FOUND")
	require.NotContains(t, strings.ToLower(wPending.Body.String()), "subsite")
	require.Equal(t, 0, mainReached)

	// 4. Repository lookup error with valid edge secret -> 503 SERVICE_UNAVAILABLE, never reaches main site
	repo.lookupErr = errors.New("pg down")
	reqErr := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
	reqErr.Header.Set(SubsiteEdgeSecretHeader, secret)
	reqErr.Header.Set(SubsiteHostHeader, "err-lookup.example.test")
	wErr := httptest.NewRecorder()
	r.ServeHTTP(wErr, reqErr)
	require.Equal(t, http.StatusServiceUnavailable, wErr.Code)
	require.Contains(t, wErr.Body.String(), "SERVICE_UNAVAILABLE")
	require.NotContains(t, strings.ToLower(wErr.Body.String()), "subsite")
	require.Equal(t, "no-store", wErr.Header().Get("Cache-Control"))
	require.Equal(t, 0, mainReached)
	repo.lookupErr = nil

	// 5. Request WITHOUT edge secret still falls through cleanly as main site
	reqMain := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
	wMain := httptest.NewRecorder()
	r.ServeHTTP(wMain, reqMain)
	require.Equal(t, http.StatusOK, wMain.Code)
	require.Equal(t, 1, mainReached)
}

// 9. H-6: Runtime API key gateway auth (HTTP, Google, and queue/WS revalidator) enforces subsite group auth.
type h6FakeAPIKeyRepo struct {
	service.APIKeyRepository
	byKey map[string]*service.APIKey
}

func (r *h6FakeAPIKeyRepo) GetByKeyForAuth(_ context.Context, key string) (*service.APIKey, error) {
	if k, ok := r.byKey[key]; ok {
		cp := *k
		return &cp, nil
	}
	return nil, service.ErrAPIKeyNotFound
}

func (r *h6FakeAPIKeyRepo) UpdateLastUsed(_ context.Context, _ int64, _ time.Time) error {
	return nil
}

type h6FakeSubsiteRepo struct {
	service.SubsiteRepository
	subsites     map[int64]*service.Subsite
	distGroups   []service.SubsiteDistributableGroup
	groupConfigs map[int64][]service.SubsiteGroupConfig
}

func (r *h6FakeSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *h6FakeSubsiteRepo) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *h6FakeSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteGroupConfig, error) {
	return append([]service.SubsiteGroupConfig(nil), r.groupConfigs[subsiteID]...), nil
}

func (r *h6FakeSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteUserGroupRate, error) {
	return nil, nil
}

func TestRedTeamMiddleware_H6_RuntimeAPIKeySubsiteGroupAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(77)
	gid := int64(500)
	keyStr := "test-key-h6-subsite-auth"

	subRepo := &h6FakeSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: service.SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: gid, Name: "G500", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64][]service.SubsiteGroupConfig{
			// Subsite disabled group 500!
			subID: {{SubsiteID: subID, GroupID: gid, Enabled: false, RateMultiplier: 1.5}},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

	apiKeyObj := &service.APIKey{
		ID:      901,
		UserID:  501,
		Key:     keyStr,
		Status:  service.StatusAPIKeyActive,
		GroupID: &gid,
		User: &service.User{
			ID:        501,
			Email:     "subuser@example.test",
			Role:      service.RoleUser,
			Status:    service.StatusActive,
			Balance:   100,
			SubsiteID: &subID,
		},
		Group: &service.Group{
			ID:                   gid,
			Name:                 "G500",
			Platform:             service.PlatformAnthropic,
			Status:               service.StatusActive,
			SubscriptionType:     service.SubscriptionTypeStandard,
			RateMultiplier:       1.0,
			SubsiteDistributable: true,
		},
	}
	keyRepo := &h6FakeAPIKeyRepo{byKey: map[string]*service.APIKey{keyStr: apiKeyObj}}
	cfg := &config.Config{}
	apiKeySvc := service.NewAPIKeyService(keyRepo, nil, nil, nil, nil, nil, cfg)
	apiKeySvc.SetSubsiteService(subSvc)

	// 1. Standard HTTP APIKeyAuth middleware rejects with 403 GROUP_NOT_ALLOWED
	rHTTP := gin.New()
	rHTTP.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(apiKeySvc, nil, cfg)))
	rHTTP.POST("/v1/messages", func(c *gin.Context) { c.Status(http.StatusOK) })

	reqHTTP := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	reqHTTP.Header.Set("Authorization", "Bearer "+keyStr)
	wHTTP := httptest.NewRecorder()
	rHTTP.ServeHTTP(wHTTP, reqHTTP)
	require.Equal(t, http.StatusForbidden, wHTTP.Code)
	require.Contains(t, wHTTP.Body.String(), "GROUP_NOT_ALLOWED")

	// 2. Google APIKeyAuthGoogle middleware also rejects with 403
	rGoog := gin.New()
	rGoog.Use(APIKeyAuthGoogle(apiKeySvc, cfg))
	rGoog.POST("/v1beta/models/gemini:generateContent", func(c *gin.Context) { c.Status(http.StatusOK) })

	reqGoog := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini:generateContent", nil)
	reqGoog.Header.Set("x-goog-api-key", keyStr)
	wGoog := httptest.NewRecorder()
	rGoog.ServeHTTP(wGoog, reqGoog)
	require.Equal(t, http.StatusForbidden, wGoog.Code)

	// 3. Queue/WS admission revalidator also rejects with GROUP_NOT_ALLOWED
	revalidator := newAPIKeyAuthRevalidatorWithOptions(
		apiKeySvc.GetByKey,
		apiKeySvc.IsGroupAllowedForSubsiteAPIKey,
		keyStr,
		"203.0.113.10",
		apiKeyObj,
		false,
	)
	_, revErr := revalidator(context.Background())
	require.Error(t, revErr)
	require.Contains(t, revErr.Error(), "GROUP_NOT_ALLOWED")

	// 4. Re-enabling group 500 on subsite + invalidating cache allows all 3 paths!
	subRepo.groupConfigs[subID] = []service.SubsiteGroupConfig{{SubsiteID: subID, GroupID: gid, Enabled: true, RateMultiplier: 1.5}}
	subSvc.InvalidateCaches(context.Background())

	wHTTP2 := httptest.NewRecorder()
	rHTTP.ServeHTTP(wHTTP2, reqHTTP)
	require.Equal(t, http.StatusOK, wHTTP2.Code)

	wGoog2 := httptest.NewRecorder()
	rGoog.ServeHTTP(wGoog2, reqGoog)
	require.Equal(t, http.StatusOK, wGoog2.Code)

	_, revErr2 := revalidator(context.Background())
	require.NoError(t, revErr2)
}
