//go:build unit

package handler

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/authidentity"
	"github.com/Wei-Shaw/sub2api/ent/pendingauthsession"
	dbuser "github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

func (h *AuthHandler) captureOAuthSubsiteOriginForProvider(c *gin.Context, provider string, secure bool) bool {
	_, ok := h.captureOAuthSubsiteOriginTenantForProvider(c, provider, secure)
	return ok
}

type handlerSecuritySubsiteRepo struct {
	*stubHandlerSubsiteRepo
}

func (r *handlerSecuritySubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID && d.Status == service.SubsiteDomainStatusActive {
			return d.Domain, nil
		}
	}
	return "", service.ErrSubsiteDomainNotFound
}

func (r *handlerSecuritySubsiteRepo) IncrementDailyNewUsers(_ context.Context, _ int64, _ time.Time, _ int64) error {
	return nil
}

func (r *handlerSecuritySubsiteRepo) CreateAuditLog(_ context.Context, _ *service.SubsiteAuditLog) error {
	return nil
}

type handlerSecurityUserRepo struct {
	*stubHandlerUserRepo
}

func (r *handlerSecurityUserRepo) GetByEmail(_ context.Context, email string) (*service.User, error) {
	for _, u := range r.users {
		if u != nil && u.Email == email {
			cp := *u
			return &cp, nil
		}
	}
	return nil, service.ErrUserNotFound
}

type handlerStatefulRefreshTokenCache struct {
	track1StatefulRefreshCache
	tokens map[string]*service.RefreshTokenData
}

func (c *handlerStatefulRefreshTokenCache) StoreRefreshToken(_ context.Context, tokenHash string, data *service.RefreshTokenData, _ time.Duration) error {
	if c.tokens == nil {
		c.tokens = make(map[string]*service.RefreshTokenData)
	}
	cp := *data
	c.tokens[tokenHash] = &cp
	return nil
}

func (c *handlerStatefulRefreshTokenCache) GetRefreshToken(_ context.Context, tokenHash string) (*service.RefreshTokenData, error) {
	if c.tokens == nil {
		return nil, service.ErrRefreshTokenNotFound
	}
	d, ok := c.tokens[tokenHash]
	if !ok {
		return nil, service.ErrRefreshTokenNotFound
	}
	cp := *d
	return &cp, nil
}

func (c *handlerStatefulRefreshTokenCache) DeleteRefreshToken(_ context.Context, tokenHash string) error {
	delete(c.tokens, tokenHash)
	return nil
}

type handlerDiscoverablePasskeyRepo struct {
	*track1RealPasskeyRepo
}

func (r *handlerDiscoverablePasskeyRepo) GetByCredentialID(_ context.Context, credID []byte) (*service.PasskeyCredentialRecord, error) {
	for i := range r.records {
		if bytes.Equal(r.records[i].Credential.ID, credID) {
			cp := r.records[i]
			return &cp, nil
		}
	}
	return nil, errors.New("passkey credential not found")
}

type handlerStubSubsiteSecurityRepo struct {
	configs map[int64]*service.SubsiteSecurityConfig
}

func newHandlerStubSubsiteSecurityRepo() *handlerStubSubsiteSecurityRepo {
	return &handlerStubSubsiteSecurityRepo{configs: make(map[int64]*service.SubsiteSecurityConfig)}
}

func (r *handlerStubSubsiteSecurityRepo) GetBySubsiteID(_ context.Context, subsiteID int64) (*service.SubsiteSecurityConfig, error) {
	cfg, ok := r.configs[subsiteID]
	if !ok || cfg == nil {
		return nil, service.ErrSubsiteSecurityNotFound
	}
	return service.CloneSubsiteSecurityConfig(cfg), nil
}

func (r *handlerStubSubsiteSecurityRepo) Upsert(_ context.Context, cfg *service.SubsiteSecurityConfig) error {
	r.configs[cfg.SubsiteID] = service.CloneSubsiteSecurityConfig(cfg)
	return nil
}

func (r *handlerStubSubsiteSecurityRepo) AdminResetOrDisable(_ context.Context, subsiteID, adminUserID int64, scope, mode, reason string) (*service.SubsiteSecurityConfig, error) {
	cfg, ok := r.configs[subsiteID]
	if !ok || cfg == nil {
		cfg = &service.SubsiteSecurityConfig{SubsiteID: subsiteID, SMTPMode: service.SubsiteSMTPModeInheritPlatform}
	}
	cp := service.CloneSubsiteSecurityConfig(cfg)
	cp.AdminResetReason = reason
	cp.AdminUpdatedBy = &adminUserID
	if mode == service.SubsiteSecurityAdminActionDisable && (scope == service.SubsiteSecurityScopeOAuth || scope == service.SubsiteSecurityScopeAll) {
		cp.AdminDisabledOAuth = true
	}
	r.configs[subsiteID] = cp
	return service.CloneSubsiteSecurityConfig(cp), nil
}

type handlerSubsiteSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *handlerSubsiteSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	v, ok := r.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}
func (r *handlerSubsiteSettingRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}
func (r *handlerSubsiteSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *handlerSubsiteSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		_ = r.Set(context.Background(), k, v)
	}
	return nil
}
func (r *handlerSubsiteSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	out := make(map[string]string, len(r.values))
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}
func (r *handlerSubsiteSettingRepo) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func newSubsiteOAuthSecurityEnv(t *testing.T, extraSettings map[string]string) (
	*AuthHandler,
	*service.SubsiteSecurityService,
	*service.SubsiteService,
	*service.SubsiteOAuthBrokerService,
	*service.SettingService,
) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-jwt-secret-32bytes-long!!!",
			ExpireHour:               1,
			AccessTokenExpireMinutes: 60,
			RefreshTokenExpireDays:   7,
		},
		Totp: config.TotpConfig{
			EncryptionKey:           "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			EncryptionKeyConfigured: true,
		},
		WebAuthn: config.WebAuthnConfig{
			Enabled:       true,
			RPDisplayName: "Sub2API",
			RPID:          "example.test",
			RPOrigins:     []string{"https://example.test"},
		},
	}
	settingsMap := map[string]string{
		service.SettingKeyFrontendURL:                 "https://main.example.test",
		service.SettingKeyGitHubOAuthEnabled:          "true",
		service.SettingKeyGitHubOAuthClientID:         "plat-gh-id",
		service.SettingKeyGitHubOAuthClientSecret:     "plat-gh-sec",
		service.SettingKeyGoogleOAuthEnabled:          "true",
		service.SettingKeyGoogleOAuthClientID:         "plat-gg-id",
		service.SettingKeyGoogleOAuthClientSecret:     "plat-gg-sec",
		service.SettingKeyLinuxDoConnectEnabled:       "true",
		service.SettingKeyLinuxDoConnectClientID:      "plat-ld-id",
		service.SettingKeyLinuxDoConnectClientSecret:  "plat-ld-sec",
		service.SettingKeyWeChatConnectEnabled:        "true",
		service.SettingKeyWeChatConnectOpenEnabled:    "true",
		service.SettingKeyWeChatConnectMPEnabled:      "true",
		service.SettingKeyWeChatConnectOpenAppID:      "plat-wx-open-id",
		service.SettingKeyWeChatConnectOpenAppSecret:  "plat-wx-open-sec",
		service.SettingKeyWeChatConnectMPAppID:        "plat-wx-mp-id",
		service.SettingKeyWeChatConnectMPAppSecret:    "plat-wx-mp-sec",
		service.SettingKeyDingTalkConnectEnabled:      "true",
		service.SettingKeyDingTalkConnectClientID:     "plat-dt-id",
		service.SettingKeyDingTalkConnectClientSecret: "plat-dt-sec",
	}
	for k, v := range extraSettings {
		settingsMap[k] = v
	}

	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubOne"},
				2: {ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusActive, SiteName: "SubTwo"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub1.example.test": {ID: 1, SubsiteID: 1, Domain: "sub1.example.test", Status: service.SubsiteDomainStatusActive},
				"sub2.example.test": {ID: 2, SubsiteID: 2, Domain: "sub2.example.test", Status: service.SubsiteDomainStatusActive},
			},
		},
	}
	settingSvc := service.NewSettingService(&handlerSubsiteSettingRepo{values: settingsMap}, cfg)
	subSvc := service.NewSubsiteService(subRepo, cfg, settingSvc, nil, nil, nil)
	secRepo := newHandlerStubSubsiteSecurityRepo()
	secSvc := service.NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	settingSvc.SetSubsiteSecurityReader(secSvc)
	broker := service.NewSubsiteOAuthBrokerService(&stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}, subSvc)

	authHandler, client := newOAuthPendingFlowTestHandler(t, false)
	t.Cleanup(func() { _ = client.Close() })
	authHandler.cfg = cfg
	authHandler.settingSvc = settingSvc
	authHandler.SetSubsiteServices(subSvc, broker)

	return authHandler, secSvc, subSvc, broker, settingSvc
}

func TestSubsiteOAuth_StartAndBrokerPolicyMatrix(t *testing.T) {
	ctx := context.Background()
	authH, secSvc, _, _, _ := newSubsiteOAuthSecurityEnv(t, nil)

	_, err := secSvc.UpdateOAuthConfig(ctx, 1, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderGitHub: {
			Mode:         service.SubsiteOAuthModeCustom,
			ClientID:     "sub1-gh-id",
			ClientSecret: "sub1-gh-sec",
		},
		service.SubsiteOAuthProviderGoogle: {
			Mode: service.SubsiteOAuthModeDisabled,
		},
		service.SubsiteOAuthProviderLinuxDo: {
			Mode: service.SubsiteOAuthModeInheritPlatform,
		},
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	sub1Tenant := &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub1.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}

	// 1. Subsite active + mismatched ?subsite_domain -> 400 INVALID_REQUEST (neutralized for white-labeling)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/start?subsite_domain=sub2.example.test", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))
	require.False(t, authH.captureOAuthSubsiteOriginForProvider(c, "github", true))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_REQUEST")
	require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")

	// 2. Subsite active + disabled google -> 404 OAUTH_DISABLED
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/google/start", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))
	require.False(t, authH.captureOAuthSubsiteOriginForProvider(c, "google", true))
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "OAUTH_DISABLED")

	// 3. Subsite active + inherit_platform linuxdo -> 400 OAUTH_BROKER_REQUIRED
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/linuxdo/start", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))
	require.False(t, authH.captureOAuthSubsiteOriginForProvider(c, "linuxdo", true))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "OAUTH_BROKER_REQUIRED")

	// 4. Subsite active + custom github -> sets signed cookie bound to sub1
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/start", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))
	require.True(t, authH.captureOAuthSubsiteOriginForProvider(c, "github", true))
	ck := findCookie(w.Result().Cookies(), oauthSubsiteOriginCookieName)
	require.NotNil(t, ck)

	// 5. Main-site broker rejects disabled (google) and custom (github), accepts ONLY inherit_platform (linuxdo)
	for _, tc := range []struct {
		provider string
		wantCode int
		wantOK   bool
	}{
		{"google", http.StatusNotFound, false},
		{"github", http.StatusForbidden, false},
		{"linuxdo", http.StatusOK, true},
	} {
		wB := httptest.NewRecorder()
		cB, _ := gin.CreateTestContext(wB)
		cB.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/"+tc.provider+"/start?subsite_domain=sub1.example.test", nil)
		ok := authH.captureOAuthSubsiteOriginForProvider(cB, tc.provider, true)
		require.Equal(t, tc.wantOK, ok, tc.provider)
		if !tc.wantOK {
			require.Equal(t, tc.wantCode, wB.Code, tc.provider)
		}
	}

	// 6. Super-admin disables OAuth on sub1 -> even broker inherit_platform (linuxdo) is blocked!
	_, err = secSvc.AdminResetOrDisableSecurity(ctx, 1, 1, service.SubsiteSecurityScopeOAuth, service.SubsiteSecurityAdminActionDisable, "abuse", "198.51.100.99")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	wB := httptest.NewRecorder()
	cB, _ := gin.CreateTestContext(wB)
	cB.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/linuxdo/start?subsite_domain=sub1.example.test", nil)
	require.False(t, authH.captureOAuthSubsiteOriginForProvider(cB, "linuxdo", true))
	require.Equal(t, http.StatusNotFound, wB.Code)
}

func TestSubsiteOAuth_CallbackCookieMismatchRejectedAll5Handlers(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	authH, secSvc, _, _, _ := newSubsiteOAuthSecurityEnv(t, nil)
	_, err := secSvc.UpdateOAuthConfig(ctx, 1, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderGitHub: {
			Mode: service.SubsiteOAuthModeCustom, ClientID: "gh-id", ClientSecret: "gh-sec",
		},
		service.SubsiteOAuthProviderLinuxDo: {
			Mode: service.SubsiteOAuthModeCustom, ClientID: "ld-id", ClientSecret: "ld-sec",
		},
		service.SubsiteOAuthProviderOIDC: {
			Mode:         service.SubsiteOAuthModeCustom,
			ProviderName: "CustomOIDC",
			ClientID:     "oidc-id",
			ClientSecret: "oidc-sec",
			Scopes:       "openid email",
			IssuerURL:    "https://idp.sub1.example.test",
			AuthorizeURL: "https://idp.sub1.example.test/auth",
			TokenURL:     "https://idp.sub1.example.test/token",
			UserInfoURL:  "https://idp.sub1.example.test/userinfo",
			JWKSURL:      "https://idp.sub1.example.test/jwks",
		},
		service.SubsiteOAuthProviderWeChat: {
			Mode: service.SubsiteOAuthModeCustom, OpenEnabled: true, OpenAppID: "wx-id", OpenAppSecret: "wx-sec",
		},
		service.SubsiteOAuthProviderDingTalk: {
			Mode: service.SubsiteOAuthModeCustom, ClientID: "dt-id", ClientSecret: "dt-sec",
		},
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	sub1Tenant := &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub1.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	sub2Tenant := &service.SubsiteTenant{
		ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusActive, Domain: "sub2.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	sub2OriginCookieVal := buildSubsiteOriginCookieValue(sub2Tenant.ID, sub2Tenant.Domain, authH.oauthBindCookieSecret())
	require.NotEmpty(t, sub2OriginCookieVal)

	cases := []struct {
		name         string
		path         string
		extraCookies []*http.Cookie
		invoke       func(c *gin.Context)
	}{
		{
			name: "github",
			path: "/api/v1/auth/oauth/github/callback?code=c1&state=s1",
			extraCookies: []*http.Cookie{
				encodedCookie(emailOAuthProviderCookie, "github"),
				encodedCookie(emailOAuthStateCookieName, "s1"),
				encodedCookie(oauthPendingBrowserCookieName, "b1"),
			},
			invoke: func(c *gin.Context) { authH.emailOAuthCallback(c, "github") },
		},
		{
			name: "linuxdo",
			path: "/api/v1/auth/oauth/linuxdo/callback?code=c1&state=s1",
			extraCookies: []*http.Cookie{
				encodedCookie(linuxDoOAuthStateCookieName, "s1"),
				encodedCookie(oauthPendingBrowserCookieName, "b1"),
			},
			invoke: authH.LinuxDoOAuthCallback,
		},
		{
			name: "oidc",
			path: "/api/v1/auth/oauth/oidc/callback?code=c1&state=s1",
			extraCookies: []*http.Cookie{
				encodedCookie(oidcOAuthStateCookieName, "s1"),
				encodedCookie(oauthPendingBrowserCookieName, "b1"),
			},
			invoke: authH.OIDCOAuthCallback,
		},
		{
			name: "wechat",
			path: "/api/v1/auth/oauth/wechat/callback?code=c1&state=s1",
			extraCookies: []*http.Cookie{
				encodedCookie(wechatOAuthStateCookieName, "s1"),
				encodedCookie(wechatOAuthModeCookieName, "open"),
				encodedCookie(oauthPendingBrowserCookieName, "b1"),
			},
			invoke: authH.WeChatOAuthCallback,
		},
		{
			name: "dingtalk",
			path: "/api/v1/auth/oauth/dingtalk/callback?code=c1&state=s1",
			extraCookies: []*http.Cookie{
				encodedCookie(dingTalkOAuthStateCookieName, "s1"),
				encodedCookie(oauthPendingBrowserCookieName, "b1"),
			},
			invoke: authH.DingTalkOAuthCallback,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"_missing_cookie", func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Host = "sub1.example.test"
			for _, ck := range tc.extraCookies {
				req.AddCookie(ck)
			}
			c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))
			tc.invoke(c)
			require.Equal(t, http.StatusFound, w.Code)
			require.Contains(t, w.Header().Get("Location"), "error=oauth_domain_mismatch")
		})
		t.Run(tc.name+"_mismatched_cookie", func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Host = "sub1.example.test"
			for _, ck := range tc.extraCookies {
				req.AddCookie(ck)
			}
			req.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, sub2OriginCookieVal))
			c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))
			tc.invoke(c)
			require.Equal(t, http.StatusFound, w.Code)
			require.Contains(t, w.Header().Get("Location"), "error=oauth_domain_mismatch")
		})
	}
}

func TestSubsiteOAuth_CustomFlowSameOriginProviderIsolationAnd2FA(t *testing.T) {
	ctx := context.Background()
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	authH, secSvc, _, _, _ := newSubsiteOAuthSecurityEnv(t, map[string]string{
		service.SettingKeyRegistrationEnabled: "true",
		service.SettingKeyEmailVerifyEnabled:  "false",
	})
	// Attach TOTP service so LoginRequiredFactors is tested under custom OAuth!
	totpCache := &stubHandlerTotpCache{sessions: map[string]*service.TotpLoginSession{}, used: map[string]bool{}}
	totpSvc := service.NewTotpService(&track1UserRepoAdapter{userSvc: authH.userService}, &stubHandlerEncryptor{}, totpCache, nil, nil, nil)
	authH.totpService = totpSvc
	authH.authService.SetLoginTwoFactorPolicy(totpSvc)

	_, err := secSvc.UpdateOAuthConfig(ctx, 1, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderGitHub: {
			Mode: service.SubsiteOAuthModeCustom, ClientID: "sub1-gh-id", ClientSecret: "sub1-gh-sec",
		},
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	sub1Tenant := &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub1.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	sub1Ctx := service.WithSubsiteTenant(ctx, sub1Tenant)

	// Verify scoped provider keys across subsites & platform never collide
	sub2Ctx := service.WithSubsiteTenant(ctx, &service.SubsiteTenant{
		ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusActive, Domain: "sub2.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	})
	require.Equal(t, "github:subsite:1", scopedOAuthProviderKey(sub1Ctx, "github"))
	require.Equal(t, "github:subsite:2", scopedOAuthProviderKey(sub2Ctx, "github"))
	require.Equal(t, "github", scopedOAuthProviderKey(ctx, "github"))
	require.Equal(t, "oidc:subsite:1:https://issuer.example", scopedOIDCProviderKey(sub1Ctx, "https://issuer.example"))
	require.Equal(t, "wechat:subsite:1", scopedWeChatProviderKey(sub1Ctx))

	// 1a. New user via emailOAuthCallbackWithProfile on sub1 creates pending session scoped to github:subsite:1
	sub1CookieVal := buildSubsiteOriginCookieValue(sub1Tenant.ID, sub1Tenant.Domain, authH.oauthBindCookieSecret())
	require.NotEmpty(t, sub1CookieVal)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback?code=c1&state=s1", nil)
	req.Host = "sub1.example.test"
	req.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, sub1CookieVal))
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))

	authH.emailOAuthCallbackWithProfile(c, "github", config.EmailOAuthProviderConfig{ClientID: "sub1-gh-id"}, "/auth/callback", "/dashboard", &emailOAuthProfile{
		Subject:       "shared-gh-subj",
		Email:         "sub1-alice@example.test",
		EmailVerified: true,
		Username:      "sub1_alice",
	})
	require.Equal(t, http.StatusFound, w.Code)
	require.Equal(t, "/auth/callback", w.Header().Get("Location"))

	client := authH.entClient()
	pendSess, err := client.PendingAuthSession.Query().Only(ctx)
	require.NoError(t, err)
	require.Equal(t, "github:subsite:1", pendSess.ProviderKey)

	// 1b. Existing user with github:subsite:1 identity redirects directly to same-origin /auth/callback#oauth_code=... (NOT /auth/subsite-callback)!
	entUser, err := client.User.Create().
		SetEmail("sub1-alice@example.test").
		SetUsername("sub1_alice").
		SetPasswordHash("x").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		SetBalance(0).
		SetConcurrency(5).
		SetSubsiteID(sub1Tenant.ID).
		Save(ctx)
	require.NoError(t, err)
	subjPlain, subjHash, subjPrefix := pendingSessionSubjectFields("github", "shared-gh-subj")
	_, err = client.AuthIdentity.Create().
		SetUserID(entUser.ID).
		SetProviderType("github").
		SetProviderKey("github:subsite:1").
		SetNillableProviderSubject(subjPlain).
		SetNillableProviderSubjectHash(subjHash).
		SetNillableProviderSubjectPrefix(subjPrefix).
		Save(ctx)
	require.NoError(t, err)

	w1b := httptest.NewRecorder()
	c1b, _ := gin.CreateTestContext(w1b)
	req1b := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback?code=c1b&state=s1b", nil)
	req1b.Host = "sub1.example.test"
	req1b.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, sub1CookieVal))
	c1b.Request = req1b.WithContext(service.WithSubsiteTenant(req1b.Context(), sub1Tenant))

	authH.emailOAuthCallbackWithProfile(c1b, "github", config.EmailOAuthProviderConfig{ClientID: "sub1-gh-id"}, "/auth/callback", "/dashboard", &emailOAuthProfile{
		Subject:       "shared-gh-subj",
		Email:         "sub1-alice@example.test",
		EmailVerified: true,
		Username:      "sub1_alice",
	})
	require.Equal(t, http.StatusFound, w1b.Code)
	loc := w1b.Header().Get("Location")
	require.Contains(t, loc, "/auth/callback#")
	require.NotContains(t, loc, "/auth/subsite-callback")
	require.NotContains(t, loc, "/auth/handoff-callback")
	require.NotContains(t, loc, "subsite_ticket=")
	require.NotContains(t, loc, "subsite_domain=")
	require.True(t, strings.Contains(loc, "oauth_code=") || strings.Contains(loc, "access_token="), loc)

	// Verify DB AuthIdentity remains scoped to ProviderKey == "github:subsite:1"
	count, err := client.AuthIdentity.Query().
		Where(authidentity.ProviderTypeEQ("github"), authidentity.ProviderKeyEQ("github:subsite:1")).
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	// 2. Enable TOTP on that user and repeat custom GitHub OAuth callback -> LoginRequiredFactors triggers 2FA
	//    via pending-2FA session on same-origin /auth/callback (NOT cross-domain subsite handoff) and
	//    direct redirectEmailOAuthTOTPChallenge emits requires_2fa=1 WITHOUT subsite_domain=.
	totpKey, err := totp.Generate(totp.GenerateOpts{Issuer: "Sub2", AccountName: entUser.Email})
	require.NoError(t, err)
	secret := totpKey.Secret()
	_, err = client.User.UpdateOneID(entUser.ID).SetTotpEnabled(true).SetTotpSecretEncrypted(secret).Save(ctx)
	require.NoError(t, err)

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback?code=c2&state=s2", nil)
	req2.Host = "sub1.example.test"
	req2.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, sub1CookieVal))
	c2.Request = req2.WithContext(service.WithSubsiteTenant(req2.Context(), sub1Tenant))

	authH.emailOAuthCallbackWithProfile(c2, "github", config.EmailOAuthProviderConfig{ClientID: "sub1-gh-id"}, "/auth/callback", "/dashboard", &emailOAuthProfile{
		Subject:       "shared-gh-subj",
		Email:         "sub1-alice@example.test",
		EmailVerified: true,
		Username:      "sub1_alice",
	})
	require.Equal(t, http.StatusFound, w2.Code)
	require.Equal(t, "/auth/callback", w2.Header().Get("Location"))
	sessCK := findCookie(w2.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessCK)
	browsCK := findCookie(w2.Result().Cookies(), oauthPendingBrowserCookieName)
	require.NotNil(t, browsCK)

	wEx := httptest.NewRecorder()
	cEx, _ := gin.CreateTestContext(wEx)
	reqEx := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	reqEx.Host = "sub1.example.test"
	reqEx.AddCookie(sessCK)
	reqEx.AddCookie(browsCK)
	cEx.Request = reqEx.WithContext(service.WithSubsiteTenant(reqEx.Context(), sub1Tenant))
	authH.ExchangePendingOAuthCompletion(cEx)
	require.Equal(t, http.StatusOK, wEx.Code, wEx.Body.String())
	require.Contains(t, wEx.Body.String(), `"requires_2fa":true`)
	require.Contains(t, wEx.Body.String(), `"totp"`)
	require.NotContains(t, wEx.Body.String(), "subsite_domain")

	// Also verify redirectEmailOAuthTOTPChallenge directly skips subsite_domain fragment when already on active subsite
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil)
	req3.Host = "sub1.example.test"
	req3.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, sub1CookieVal))
	c3.Request = req3.WithContext(service.WithSubsiteTenant(req3.Context(), sub1Tenant))
	authH.redirectEmailOAuthTOTPChallenge(c3, &service.User{
		ID:                  entUser.ID,
		Email:               entUser.Email,
		Role:                service.RoleUser,
		Status:              service.StatusActive,
		SubsiteID:           entUser.SubsiteID,
		TotpEnabled:         true,
		TotpSecretEncrypted: &secret,
	}, "github", "/auth/callback", "/dashboard")
	require.Equal(t, http.StatusFound, w3.Code)
	frag := parseOAuthRedirectFragment(t, w3.Header().Get("Location"))
	require.Equal(t, "1", frag.Get("requires_2fa"))
	require.NotEmpty(t, frag.Get("temp_token"))
	require.Empty(t, frag.Get("subsite_domain"))
}

func TestSubsiteOAuth_HTTPClientsBlockSSRFAndRedirects(t *testing.T) {
	// 1. Private IP blocked when AllowPrivate=false (use HTTPS target so private-IP dial guard is tested, not HTTP scheme rejection)
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(false))
	var privSrvHit atomic.Bool
	privSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		privSrvHit.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer privSrv.Close()

	noRedir := service.NewOAuthNoRedirectOutboundHTTPClient(5 * time.Second)
	_, err := noRedir.Get(privSrv.URL)
	require.Error(t, err)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.False(t, privSrvHit.Load(), "private-IP guard must reject HTTPS loopback before dialing")

	_, err = service.NewOAuthSameOriginOutboundHTTPClient(5 * time.Second).Get(privSrv.URL)
	require.Error(t, err)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	require.False(t, privSrvHit.Load(), "same-origin client must also reject HTTPS loopback before dialing")

	// Non-HTTPS URL on first hop MUST be rejected when AllowPrivate=false (CWE-319).
	_, err = noRedir.Get("http://oauth.example.com/token")
	require.Error(t, err)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
	_, err = service.NewOAuthSameOriginOutboundHTTPClient(5 * time.Second).Get("http://oauth.example.com/userinfo")
	require.Error(t, err)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)

	// 2. When AllowPrivate=true (simulating unit test local hosts):
	//    - NoRedirect rejects 302 redirects (protects client_secret during token exchange)
	//    - SameOrigin allows same-origin redirect, rejects cross-origin redirect (protects Bearer token during userinfo)
	service.SetAdminOutboundAllowPrivateForTest(true)
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer otherSrv.Close()

	var redirTarget string
	srcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, redirTarget, http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{"same_origin":true}`))
	}))
	defer srcSrv.Close()

	redirTarget = srcSrv.URL + "/final"
	_, err = service.NewOAuthNoRedirectOutboundHTTPClient(5 * time.Second).Get(srcSrv.URL + "/redirect")
	require.Error(t, err)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)

	resp, err := service.NewOAuthSameOriginOutboundHTTPClient(5 * time.Second).Get(srcSrv.URL + "/redirect")
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	redirTarget = otherSrv.URL + "/steal"
	_, err = service.NewOAuthSameOriginOutboundHTTPClient(5 * time.Second).Get(srcSrv.URL + "/redirect")
	require.Error(t, err)
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
}

func TestSubsiteOAuth_WeChatPayJSAPIIsolatedFromSubsiteWeChatDisable(t *testing.T) {
	ctx := context.Background()
	authH, secSvc, _, _, _ := newSubsiteOAuthSecurityEnv(t, nil)

	_, err := secSvc.UpdateOAuthConfig(ctx, 1, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderWeChat: {Mode: service.SubsiteOAuthModeDisabled},
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	sub1Tenant := &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub1.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}

	// Subsite login WeChat OAuth is disabled (404 OAUTH_DISABLED)
	wLogin := httptest.NewRecorder()
	cLogin, _ := gin.CreateTestContext(wLogin)
	reqLogin := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/start", nil)
	cLogin.Request = reqLogin.WithContext(service.WithSubsiteTenant(reqLogin.Context(), sub1Tenant))
	authH.WeChatOAuthStart(cLogin)
	require.Equal(t, http.StatusNotFound, wLogin.Code)
	require.Contains(t, wLogin.Body.String(), "OAUTH_DISABLED")

	// White-label P0: Subsite WeChat Pay JSAPI OAuth MUST fail closed with neutral 404
	// (never redirect browser to main.example.test broker with subsite_domain).
	wPay := httptest.NewRecorder()
	cPay, _ := gin.CreateTestContext(wPay)
	reqPay := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/start?payment_type=wxpay&redirect=/purchase", nil)
	cPay.Request = reqPay.WithContext(service.WithSubsiteTenant(reqPay.Context(), sub1Tenant))
	authH.WeChatPaymentOAuthStart(cPay)
	require.Equal(t, http.StatusNotFound, wPay.Code)
	require.Empty(t, wPay.Header().Get("Location"))
	require.NotContains(t, wPay.Body.String(), "main.example.test")

	// Main-site platform WeChat Pay JSAPI still works using platform MP config even when sub1 disabled WeChat.
	wBrokerPay := httptest.NewRecorder()
	cBrokerPay, _ := gin.CreateTestContext(wBrokerPay)
	cBrokerPay.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/start?payment_type=wxpay&redirect=/purchase", nil)
	authH.WeChatPaymentOAuthStart(cBrokerPay)
	require.Equal(t, http.StatusFound, wBrokerPay.Code)
	providerLoc := wBrokerPay.Header().Get("Location")
	parsedProvider, parseErr := url.Parse(providerLoc)
	require.NoError(t, parseErr)
	require.Equal(t, "open.weixin.qq.com", parsedProvider.Hostname())
	require.Equal(t, "plat-wx-mp-id", parsedProvider.Query().Get("appid"))
	require.Equal(t, "https://main.example.test/api/v1/auth/oauth/wechat/payment/callback", parsedProvider.Query().Get("redirect_uri"))
}

func TestSubsiteSecurity_AdminUserBannedAcrossAllAuthBoundaries(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-jwt-secret-32bytes-long!!!",
			ExpireHour:               1,
			AccessTokenExpireMinutes: 60,
			RefreshTokenExpireDays:   7,
		},
		Totp: config.TotpConfig{
			EncryptionKey:           "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			EncryptionKeyConfigured: true,
		},
		WebAuthn: config.WebAuthnConfig{
			Enabled:       true,
			RPDisplayName: "Sub2API",
			RPID:          "example.test",
			RPOrigins:     []string{"https://example.test"},
		},
	}

	totpKey, err := totp.Generate(totp.GenerateOpts{Issuer: "Sub2", AccountName: "admin@example.test"})
	require.NoError(t, err)
	totpSecret := totpKey.Secret()

	adminUser := &service.User{
		ID:                  1,
		Email:               "admin@example.test",
		Role:                service.RoleAdmin,
		Status:              service.StatusActive,
		Concurrency:         5,
		TotpEnabled:         true,
		TotpSecretEncrypted: &totpSecret,
	}
	require.NoError(t, adminUser.SetPassword("AdminPass123!"))

	userRepo := &handlerSecurityUserRepo{
		stubHandlerUserRepo: &stubHandlerUserRepo{users: map[int64]*service.User{adminUser.ID: adminUser}},
	}
	totpCache := &stubHandlerTotpCache{sessions: map[string]*service.TotpLoginSession{}, used: map[string]bool{}}
	settingSvc := service.NewSettingService(&handlerSubsiteSettingRepo{values: map[string]string{
		service.SettingKeyFrontendURL: "https://main.example.test",
	}}, cfg)
	totpSvc := service.NewTotpService(userRepo, &stubHandlerEncryptor{}, totpCache, settingSvc, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	authSvc := service.NewAuthService(nil, userRepo, nil, &handlerStatefulRefreshTokenCache{}, cfg, settingSvc, nil, nil, nil, nil, nil, nil, nil)

	subRepo := &stubHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubOne"},
		},
		domains: map[string]*service.SubsiteDomain{
			"sub1.example.test": {ID: 1, SubsiteID: 1, Domain: "sub1.example.test", Status: service.SubsiteDomainStatusActive},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, settingSvc, nil, nil, nil)
	broker := service.NewSubsiteOAuthBrokerService(&stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}, subSvc)

	passkeyFixture := newTrack1RealPasskeyFixture(t, userSvc, adminUser.ID)
	discoverablePasskeys, err := service.NewPasskeyService(cfg, &handlerDiscoverablePasskeyRepo{track1RealPasskeyRepo: passkeyFixture.repo}, newFactorLoginSessionStore(), &track1UserRepoAdapter{userSvc: userSvc})
	require.NoError(t, err)
	authHandler := NewAuthHandler(cfg, authSvc, userSvc, settingSvc, nil, nil, totpSvc, nil)
	authHandler.passkeys = passkeyFixture.svc
	authHandler.SetSubsiteServices(subSvc, broker)
	passkeyHandler := NewPasskeyHandler(discoverablePasskeys, authSvc, settingSvc)

	sub1Tenant := &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub1.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	withSub1 := func(req *http.Request) *http.Request {
		return req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))
	}

	// 1. AuthHandler.Login on active subsite returns neutral 401 INVALID_CREDENTIALS
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		bytes.NewBufferString(`{"email":"admin@example.test","password":"AdminPass123!"}`)))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.Login(c)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_CREDENTIALS")

	// 2. AuthHandler.Login2FA on active subsite AND main-site SubsiteHandoff != nil
	code, err := totp.GenerateCode(totpSecret, time.Now())
	require.NoError(t, err)

	tempTok, err := totpSvc.CreateLoginSessionForFactors(ctx, adminUser.ID, adminUser.Email, []service.Factor{service.FactorTOTP}, nil)
	require.NoError(t, err)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa",
		bytes.NewBufferString(`{"temp_token":"`+tempTok+`","totp_code":"`+code+`"}`)))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.Login2FA(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")

	tempTokHandoff, err := totpSvc.CreateLoginSessionForFactors(ctx, adminUser.ID, adminUser.Email, []service.Factor{service.FactorTOTP}, nil)
	require.NoError(t, err)
	authHandler.attachTotpLoginSubsiteHandoff(ctx, tempTokHandoff, sub1Tenant, "/keys", "github")
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa",
		bytes.NewBufferString(`{"temp_token":"`+tempTokHandoff+`","totp_code":"`+code+`"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.Login2FA(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")

	// 3. AuthHandler.Login2FAPasskeyFinish on active subsite AND main-site SubsiteHandoff != nil
	tempPK, err := totpSvc.CreateLoginSessionForFactors(ctx, adminUser.ID, adminUser.Email, []service.Factor{service.FactorPasskey}, nil)
	require.NoError(t, err)
	pk2FAOpts, pk2FAChallenge, err := passkeyFixture.svc.BeginLoginForUser(ctx, adminUser.ID, service.PasskeySessionKindLogin2FA)
	require.NoError(t, err)
	assertion := passkeyFixture.signAssertionJSON(t, pk2FAOpts)
	finishBody, _ := json.Marshal(map[string]any{
		"temp_token":    tempPK,
		"session_token": pk2FAChallenge,
		"credential":    assertion,
	})
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa/passkey/finish", bytes.NewReader(finishBody)))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.Login2FAPasskeyFinish(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")

	// 4. AuthHandler.RefreshToken on active subsite
	mainPair, err := authSvc.GenerateTokenPairForSession(ctx, adminUser, "fam-1", time.Now())
	require.NoError(t, err)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
		bytes.NewBufferString(`{"refresh_token":"`+mainPair.RefreshToken+`"}`)))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.RefreshToken(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")

	// 5. PasskeyHandler.FinishLogin on active subsite fails closed before verifying any credential
	pkOpts, pkChallenge, err := discoverablePasskeys.BeginLogin(ctx)
	require.NoError(t, err)
	pkAssertion := passkeyFixture.signAssertionJSON(t, pkOpts)
	pkBody, _ := json.Marshal(map[string]any{
		"session_token": pkChallenge,
		"credential":    pkAssertion,
	})
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/login/finish", bytes.NewReader(pkBody)))
	c.Request.Header.Set("Content-Type", "application/json")
	passkeyHandler.FinishLogin(c)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "PASSKEY_DISABLED")

	// 6. AuthHandler.IssueSubsiteOAuthTicket rejects admin user
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite/oauth-ticket",
		bytes.NewBufferString(`{"subsite_domain":"sub1.example.test","provider":"github"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: adminUser.ID})
	authHandler.IssueSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")

	// 7. AuthHandler.ExchangeSubsiteOAuthTicket rejects ticket belonging to admin user
	rawTicket, err := broker.IssueTicket(ctx, adminUser.ID, sub1Tenant.ID, sub1Tenant.Domain, "/dashboard", "github")
	require.NoError(t, err)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite/oauth-ticket/exchange",
		bytes.NewBufferString(`{"ticket":"`+rawTicket+`"}`)))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.ExchangeSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")

	// 8. AuthHandler.OAuthCodeExchange on active subsite rejects admin user
	oauthCode, err := authSvc.CreateOAuthLoginCode(service.WithSubsiteTenant(ctx, sub1Tenant), adminUser.ID, "github", "/dashboard")
	require.NoError(t, err)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/exchange",
		bytes.NewBufferString(`{"code":"`+oauthCode+`"}`)))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.OAuthCodeExchange(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")

	// 9. Pending OAuth ExchangePendingOAuthCompletion on active subsite rejects admin user
	pendH, pendClient := newOAuthPendingFlowTestHandler(t, false)
	t.Cleanup(func() { _ = pendClient.Close() })
	pendH.cfg = cfg
	pendH.SetSubsiteServices(subSvc, broker)
	entAdmin, err := pendClient.User.Create().
		SetEmail("ent-admin@example.test").
		SetUsername("ent_admin").
		SetPasswordHash("x").
		SetRole(service.RoleAdmin).
		SetStatus(service.StatusActive).
		SetBalance(0).
		SetConcurrency(5).
		Save(ctx)
	require.NoError(t, err)

	wP := httptest.NewRecorder()
	cP, _ := gin.CreateTestContext(wP)
	cP.Request = withSub1(httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil))
	require.NoError(t, pendH.createOAuthPendingSession(cP, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "github", ProviderKey: "github:subsite:1", ProviderSubject: "admin-sub"},
		TargetUserID:      &entAdmin.ID,
		ResolvedEmail:     entAdmin.Email,
		RedirectTo:        "/dashboard",
		BrowserSessionKey: "browser-admin-ban",
		UpstreamIdentityClaims: map[string]any{
			"subsite_id":     sub1Tenant.ID,
			"subsite_domain": sub1Tenant.Domain,
		},
	}))
	sessCookie := findCookie(wP.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessCookie)

	wEx := httptest.NewRecorder()
	cEx, _ := gin.CreateTestContext(wEx)
	reqEx := withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil))
	reqEx.AddCookie(sessCookie)
	reqEx.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-admin-ban"))
	cEx.Request = reqEx
	pendH.ExchangePendingOAuthCompletion(cEx)
	require.Equal(t, http.StatusForbidden, wEx.Code)
	require.Contains(t, wEx.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")

	// 10. emailOAuthCallbackWithProfile on active subsite redirects login_blocked for admin user
	sub1CookieVal := buildSubsiteOriginCookieValue(sub1Tenant.ID, sub1Tenant.Domain, pendH.oauthBindCookieSecret())
	require.NotEmpty(t, sub1CookieVal)
	wCB := httptest.NewRecorder()
	cCB, _ := gin.CreateTestContext(wCB)
	reqCB := withSub1(httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil))
	reqCB.Host = "sub1.example.test"
	reqCB.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, sub1CookieVal))
	cCB.Request = reqCB
	pendH.emailOAuthCallbackWithProfile(cCB, "github", config.EmailOAuthProviderConfig{ClientID: "plat-gh"}, "/auth/callback", "/dashboard", &emailOAuthProfile{
		Subject:       "admin-gh-sub",
		Email:         entAdmin.Email,
		EmailVerified: true,
		Username:      entAdmin.Username,
	})
	require.Equal(t, http.StatusFound, wCB.Code)
	frag := parseOAuthRedirectFragment(t, wCB.Header().Get("Location"))
	require.Equal(t, "ACCOUNT_LOGIN_FORBIDDEN", frag.Get("error"))
}

func TestSubsiteOAuth_MainAndCrossSubsiteAccountsForbiddenAcrossAllPaths(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	totpKey, err := totp.Generate(totp.GenerateOpts{Issuer: "Sub2API", AccountName: "main-old@example.test"})
	require.NoError(t, err)
	totpSecret := totpKey.Secret()

	sub1ID := int64(1)
	sub2ID := int64(2)
	mainUser := &service.User{
		ID:                  501,
		Email:               "main-old@example.test",
		Username:            "main_old",
		Role:                service.RoleUser,
		Status:              service.StatusActive,
		TotpEnabled:         true,
		TotpSecretEncrypted: &totpSecret,
	}
	require.NoError(t, mainUser.SetPassword("UserPass123!"))
	otherSubUser := &service.User{
		ID:                  502,
		Email:               "sub2-member@example.test",
		Username:            "sub2_member",
		Role:                service.RoleUser,
		Status:              service.StatusActive,
		SubsiteID:           &sub2ID,
		TotpEnabled:         true,
		TotpSecretEncrypted: &totpSecret,
	}
	require.NoError(t, otherSubUser.SetPassword("UserPass123!"))
	sub1User := &service.User{
		ID:        503,
		Email:     "sub1-member@example.test",
		Username:  "sub1_member",
		Role:      service.RoleUser,
		Status:    service.StatusActive,
		SubsiteID: &sub1ID,
	}
	require.NoError(t, sub1User.SetPassword("UserPass123!"))

	userRepo := &handlerSecurityUserRepo{
		stubHandlerUserRepo: &stubHandlerUserRepo{
			users: map[int64]*service.User{
				mainUser.ID:     mainUser,
				otherSubUser.ID: otherSubUser,
				sub1User.ID:     sub1User,
			},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:     "unit-test-jwt-secret-value-123456",
			ExpireHour: 1,
		},
	}
	settingSvc := service.NewSettingService(&handlerSubsiteSettingRepo{values: map[string]string{}}, cfg)
	totpCache := &stubHandlerTotpCache{sessions: map[string]*service.TotpLoginSession{}, used: map[string]bool{}}
	totpSvc := service.NewTotpService(userRepo, &stubHandlerEncryptor{}, totpCache, settingSvc, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	authSvc := service.NewAuthService(nil, userRepo, nil, &handlerStatefulRefreshTokenCache{}, cfg, settingSvc, nil, nil, nil, nil, nil, nil, nil)

	subRepo := &stubHandlerSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub1"},
			2: {ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusActive, SiteName: "Sub2"},
		},
		domains: map[string]*service.SubsiteDomain{
			"sub1.example.test": {ID: 1, SubsiteID: 1, Domain: "sub1.example.test", Status: service.SubsiteDomainStatusActive},
			"sub2.example.test": {ID: 2, SubsiteID: 2, Domain: "sub2.example.test", Status: service.SubsiteDomainStatusActive},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, settingSvc, nil, nil, nil)
	broker := service.NewSubsiteOAuthBrokerService(&stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}, subSvc)

	authHandler := NewAuthHandler(cfg, authSvc, userSvc, settingSvc, nil, nil, totpSvc, nil)
	authHandler.SetSubsiteServices(subSvc, broker)

	sub1Tenant := &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub1.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	withSub1 := func(req *http.Request) *http.Request {
		return req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))
	}

	code, err := totp.GenerateCode(totpSecret, time.Now())
	require.NoError(t, err)

	cases := []struct {
		name       string
		user       *service.User
		expectCode string
	}{
		{name: "main-site account", user: mainUser, expectCode: "INVALID_CREDENTIALS"},
		{name: "cross-subsite account", user: otherSubUser, expectCode: "INVALID_CREDENTIALS"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 1. Password login on active subsite 1 returns neutral 401 INVALID_CREDENTIALS
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
				bytes.NewBufferString(`{"email":"`+tc.user.Email+`","password":"UserPass123!"}`)))
			c.Request.Header.Set("Content-Type", "application/json")
			authHandler.Login(c)
			require.Equal(t, http.StatusUnauthorized, w.Code)
			require.Contains(t, w.Body.String(), tc.expectCode)

			// 2. Login2FA on active subsite 1 AND via main-site SubsiteHandoff to subsite 1
			tempTok, tErr := totpSvc.CreateLoginSessionForFactors(ctx, tc.user.ID, tc.user.Email, []service.Factor{service.FactorTOTP}, nil)
			require.NoError(t, tErr)
			w = httptest.NewRecorder()
			c, _ = gin.CreateTestContext(w)
			c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa",
				bytes.NewBufferString(`{"temp_token":"`+tempTok+`","totp_code":"`+code+`"}`)))
			c.Request.Header.Set("Content-Type", "application/json")
			authHandler.Login2FA(c)
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Contains(t, w.Body.String(), tc.expectCode)

			tempTokHandoff, tErr := totpSvc.CreateLoginSessionForFactors(ctx, tc.user.ID, tc.user.Email, []service.Factor{service.FactorTOTP}, nil)
			require.NoError(t, tErr)
			authHandler.attachTotpLoginSubsiteHandoff(ctx, tempTokHandoff, sub1Tenant, "/keys", "github")
			w = httptest.NewRecorder()
			c, _ = gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa",
				bytes.NewBufferString(`{"temp_token":"`+tempTokHandoff+`","totp_code":"`+code+`"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			authHandler.Login2FA(c)
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Contains(t, w.Body.String(), tc.expectCode)

			// 3. RefreshToken on active subsite 1
			mainPair, pErr := authSvc.GenerateTokenPairForSession(ctx, tc.user, "fam-"+tc.user.Username, time.Now())
			require.NoError(t, pErr)
			w = httptest.NewRecorder()
			c, _ = gin.CreateTestContext(w)
			c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh",
				bytes.NewBufferString(`{"refresh_token":"`+mainPair.RefreshToken+`"}`)))
			c.Request.Header.Set("Content-Type", "application/json")
			authHandler.RefreshToken(c)
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Contains(t, w.Body.String(), tc.expectCode)

			// 4. ExchangeSubsiteOAuthTicket on active subsite 1
			rawTicket, tkErr := broker.IssueTicket(ctx, tc.user.ID, sub1Tenant.ID, sub1Tenant.Domain, "/keys", "github")
			require.NoError(t, tkErr)
			w = httptest.NewRecorder()
			c, _ = gin.CreateTestContext(w)
			c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite-exchange",
				bytes.NewBufferString(`{"ticket":"`+rawTicket+`"}`)))
			c.Request.Header.Set("Content-Type", "application/json")
			authHandler.ExchangeSubsiteOAuthTicket(c)
			require.Equal(t, http.StatusForbidden, w.Code)
			require.Contains(t, w.Body.String(), tc.expectCode)
		})
	}

	// Matching subsite 1 user still logs in cleanly on subsite 1
	wOK := httptest.NewRecorder()
	cOK, _ := gin.CreateTestContext(wOK)
	cOK.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		bytes.NewBufferString(`{"email":"sub1-member@example.test","password":"UserPass123!"}`)))
	cOK.Request.Header.Set("Content-Type", "application/json")
	authHandler.Login(cOK)
	require.Equal(t, http.StatusOK, wOK.Code)
	require.Contains(t, wOK.Body.String(), `"access_token"`)
}

func TestSubsiteOAuth_EmailOAuthBindWithProfileScopesProviderKey(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	subTenant := &service.SubsiteTenant{
		ID:           42,
		OwnerUserID:  10,
		Status:       service.SubsiteStatusActive,
		Domain:       "sub42.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Sub42",
	}
	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub42.example.test": {ID: 42, SubsiteID: 42, Domain: "sub42.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
			},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "bind-scope-test-secret-1234567890", ExpireHour: 1},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, &rtTLSRateLimiter{allowed: true}, nil)
	ticketStore := &stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}
	broker := service.NewSubsiteOAuthBrokerService(ticketStore, subSvc)

	authH, client := newOAuthPendingFlowTestHandler(t, false)
	t.Cleanup(func() { _ = client.Close() })
	authH.cfg = cfg
	authH.SetSubsiteServices(subSvc, broker)

	entUser, err := client.User.Create().
		SetEmail("sub42-bind@example.test").
		SetUsername("sub42_bind").
		SetPasswordHash("x").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		SetSubsiteID(42).
		Save(ctx)
	require.NoError(t, err)

	bindCookieVal, err := buildOAuthBindUserCookieValue(entUser.ID, authH.oauthBindCookieSecret())
	require.NoError(t, err)
	subCookieVal := buildSubsiteOriginCookieValue(subTenant.ID, subTenant.Domain, authH.oauthBindCookieSecret())
	require.NotEmpty(t, subCookieVal)

	// Main-site broker bind with signed oauth_subsite_origin cookie MUST scope ProviderKey to github:subsite:42
	wCB := httptest.NewRecorder()
	cCB, _ := gin.CreateTestContext(wCB)
	reqCB := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil)
	reqCB.Host = "main.example.test"
	reqCB.AddCookie(encodedCookie(emailOAuthBindUserCookie, bindCookieVal))
	reqCB.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, subCookieVal))
	cCB.Request = reqCB

	authH.emailOAuthCallbackBindWithProfile(cCB, "github", "/auth/callback", "/profile", &emailOAuthProfile{
		Subject:       "gh-bind-sub42",
		Email:         entUser.Email,
		EmailVerified: true,
		Username:      "gh_user",
	})
	require.Equal(t, http.StatusFound, wCB.Code)
	require.Equal(t, "/auth/callback", wCB.Header().Get("Location"))
	var sessCK, browsCK *http.Cookie
	for _, ck := range wCB.Result().Cookies() {
		if ck.Name == oauthPendingSessionCookieName && ck.Value != "" {
			sessCK = ck
		}
		if ck.Name == oauthPendingBrowserCookieName && ck.Value != "" {
			browsCK = ck
		}
	}
	require.NotNil(t, sessCK)
	require.NotNil(t, browsCK)

	wEx := httptest.NewRecorder()
	cEx, _ := gin.CreateTestContext(wEx)
	reqEx := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	reqEx.Host = "main.example.test"
	reqEx.AddCookie(sessCK)
	reqEx.AddCookie(browsCK)
	cEx.Request = reqEx
	authH.ExchangePendingOAuthCompletion(cEx)
	require.Equal(t, http.StatusOK, wEx.Code, wEx.Body.String())

	scopedCount, err := client.AuthIdentity.Query().
		Where(
			authidentity.UserIDEQ(entUser.ID),
			authidentity.ProviderTypeEQ("github"),
			authidentity.ProviderKeyEQ("github:subsite:42"),
		).
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, scopedCount, "bind must persist ProviderKey == github:subsite:42")

	unscopedCount, err := client.AuthIdentity.Query().
		Where(
			authidentity.UserIDEQ(entUser.ID),
			authidentity.ProviderTypeEQ("github"),
			authidentity.ProviderKeyEQ("github"),
		).
		Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, unscopedCount, "bind must NOT persist unscoped platform ProviderKey")
}

func TestSubsiteOAuth_PendingExchangeSubsiteHandoffRevokesAndOmitsMainTokens(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	subTenant := &service.SubsiteTenant{
		ID:           42,
		OwnerUserID:  10,
		Status:       service.SubsiteStatusActive,
		Domain:       "sub42.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Sub42",
	}
	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub42.example.test": {ID: 42, SubsiteID: 42, Domain: "sub42.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
			},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "pending-handoff-revoke-secret-123456", ExpireHour: 1},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, &rtTLSRateLimiter{allowed: true}, nil)
	ticketStore := &stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}
	broker := service.NewSubsiteOAuthBrokerService(ticketStore, subSvc)
	rtCache := &handlerStatefulRefreshTokenCache{tokens: make(map[string]*service.RefreshTokenData)}

	authH, client := newOAuthPendingFlowTestHandlerWithDependencies(t, oauthPendingFlowTestHandlerOptions{
		refreshTokenCache: rtCache,
	})
	t.Cleanup(func() { _ = client.Close() })
	authH.cfg = cfg
	authH.SetSubsiteServices(subSvc, broker)

	entUser, err := client.User.Create().
		SetEmail("sub42-login@example.test").
		SetUsername("sub42_login").
		SetPasswordHash("x").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		SetSubsiteID(42).
		Save(ctx)
	require.NoError(t, err)

	subCookieVal := buildSubsiteOriginCookieValue(subTenant.ID, subTenant.Domain, authH.oauthBindCookieSecret())
	require.NotEmpty(t, subCookieVal)

	// Case A: Cross-origin main-site broker ExchangePendingOAuthCompletion MUST return subsite_ticket/handoff URLs,
	// omit main-site access_token/refresh_token/expires_in/token_type, and revoke the minted refresh token.
	wSetup := httptest.NewRecorder()
	cSetup, _ := gin.CreateTestContext(wSetup)
	reqSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil)
	reqSetup.Host = "main.example.test"
	reqSetup.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, subCookieVal))
	cSetup.Request = reqSetup

	require.NoError(t, authH.createOAuthPendingSession(cSetup, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "github", ProviderKey: "github:subsite:42", ProviderSubject: "gh-sub42-1"},
		TargetUserID:      &entUser.ID,
		ResolvedEmail:     entUser.Email,
		RedirectTo:        "/keys",
		BrowserSessionKey: "browser-key-handoff-1",
		UpstreamIdentityClaims: map[string]any{
			"email":          entUser.Email,
			"email_verified": true,
		},
	}))
	sessCK := findCookie(wSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessCK)

	wEx := httptest.NewRecorder()
	cEx, _ := gin.CreateTestContext(wEx)
	reqEx := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	reqEx.Host = "main.example.test"
	reqEx.AddCookie(sessCK)
	reqEx.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-handoff-1"))
	cEx.Request = reqEx
	authH.ExchangePendingOAuthCompletion(cEx)
	require.Equal(t, http.StatusOK, wEx.Code, wEx.Body.String())

	var exResp struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wEx.Body.Bytes(), &exResp))
	require.NotEmpty(t, exResp.Data["subsite_ticket"])
	require.NotEmpty(t, exResp.Data["subsite_handoff_url"])
	require.NotEmpty(t, exResp.Data["subsite_callback_url"])
	require.Equal(t, "sub42.example.test", exResp.Data["subsite_domain"])
	require.NotContains(t, exResp.Data, "access_token")
	require.NotContains(t, exResp.Data, "refresh_token")
	require.NotContains(t, exResp.Data, "expires_in")
	require.NotContains(t, exResp.Data, "token_type")
	require.Empty(t, rtCache.tokens, "all temp refresh tokens MUST be revoked on cross-origin subsite handoff")

	// Case B: Same-origin custom OAuth (SubsiteTenantFromContext matches tenant.ID) MUST return token pair normally.
	wSameSetup := httptest.NewRecorder()
	cSameSetup, _ := gin.CreateTestContext(wSameSetup)
	reqSameSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil)
	reqSameSetup.Host = "sub42.example.test"
	reqSameSetup.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, subCookieVal))
	cSameSetup.Request = reqSameSetup.WithContext(service.WithSubsiteTenant(reqSameSetup.Context(), subTenant))

	require.NoError(t, authH.createOAuthPendingSession(cSameSetup, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "github", ProviderKey: "github:subsite:42", ProviderSubject: "gh-sub42-2"},
		TargetUserID:      &entUser.ID,
		ResolvedEmail:     entUser.Email,
		RedirectTo:        "/keys",
		BrowserSessionKey: "browser-key-same-origin-1",
		UpstreamIdentityClaims: map[string]any{
			"email":          entUser.Email,
			"email_verified": true,
		},
	}))
	sameSessCK := findCookie(wSameSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sameSessCK)

	wSameEx := httptest.NewRecorder()
	cSameEx, _ := gin.CreateTestContext(wSameEx)
	reqSameEx := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	reqSameEx.Host = "sub42.example.test"
	reqSameEx.AddCookie(sameSessCK)
	reqSameEx.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-same-origin-1"))
	cSameEx.Request = reqSameEx.WithContext(service.WithSubsiteTenant(reqSameEx.Context(), subTenant))
	authH.ExchangePendingOAuthCompletion(cSameEx)
	require.Equal(t, http.StatusOK, wSameEx.Code, wSameEx.Body.String())

	var sameResp struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wSameEx.Body.Bytes(), &sameResp))
	require.NotEmpty(t, sameResp.Data["access_token"])
	require.NotEmpty(t, sameResp.Data["refresh_token"])
	require.NotContains(t, sameResp.Data, "subsite_ticket")
	require.Len(t, rtCache.tokens, 1)

	// Verify RefreshToken on main site fails with 401 when refresh token was revoked or invalid
	wRef := httptest.NewRecorder()
	cRef, _ := gin.CreateTestContext(wRef)
	reqRef := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", bytes.NewBufferString(`{"refresh_token":"rt_revoked_or_missing"}`))
	reqRef.Header.Set("Content-Type", "application/json")
	cRef.Request = reqRef
	authH.RefreshToken(cRef)
	require.Equal(t, http.StatusUnauthorized, wRef.Code)
}

func TestSubsiteOAuth_OAuthCodeExchangeTenantIsolation(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	authH, client, _ := newOAuthCodeExchangeTestHandler(t)
	t.Cleanup(func() { _ = client.Close() })

	sub1Tenant := &service.SubsiteTenant{ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub1.example.test", DomainStatus: service.SubsiteDomainStatusActive}
	sub2Tenant := &service.SubsiteTenant{ID: 2, OwnerUserID: 20, Status: service.SubsiteStatusActive, Domain: "sub2.example.test", DomainStatus: service.SubsiteDomainStatusActive}

	sub1ID := sub1Tenant.ID
	entUser, err := client.User.Create().
		SetEmail("code-sub1@example.test").
		SetUsername("code_sub1").
		SetPasswordHash("x").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		SetSubsiteID(sub1ID).
		Save(ctx)
	require.NoError(t, err)

	// 1. Code minted on sub1 MUST be rejected on sub2 and on main site.
	codeSub1, err := authH.authService.CreateOAuthLoginCode(service.WithSubsiteTenant(ctx, sub1Tenant), entUser.ID, "github", "/dashboard")
	require.NoError(t, err)

	wCross := httptest.NewRecorder()
	cCross, _ := gin.CreateTestContext(wCross)
	reqCross := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/exchange", bytes.NewBufferString(`{"code":"`+codeSub1+`"}`))
	reqCross.Header.Set("Content-Type", "application/json")
	cCross.Request = reqCross.WithContext(service.WithSubsiteTenant(reqCross.Context(), sub2Tenant))
	authH.OAuthCodeExchange(cCross)
	require.Equal(t, http.StatusUnauthorized, wCross.Code)
	require.Contains(t, wCross.Body.String(), "OAUTH_CODE_INVALID")

	codeSub1Main, err := authH.authService.CreateOAuthLoginCode(service.WithSubsiteTenant(ctx, sub1Tenant), entUser.ID, "github", "/dashboard")
	require.NoError(t, err)
	wMain := httptest.NewRecorder()
	cMain, _ := gin.CreateTestContext(wMain)
	reqMain := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/exchange", bytes.NewBufferString(`{"code":"`+codeSub1Main+`"}`))
	reqMain.Header.Set("Content-Type", "application/json")
	cMain.Request = reqMain
	authH.OAuthCodeExchange(cMain)
	require.Equal(t, http.StatusUnauthorized, wMain.Code)
	require.Contains(t, wMain.Body.String(), "OAUTH_CODE_INVALID")

	// 2. Code minted on sub1 MUST succeed when redeemed on sub1.
	codeSub1OK, err := authH.authService.CreateOAuthLoginCode(service.WithSubsiteTenant(ctx, sub1Tenant), entUser.ID, "github", "/dashboard")
	require.NoError(t, err)
	wOK := httptest.NewRecorder()
	cOK, _ := gin.CreateTestContext(wOK)
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/exchange", bytes.NewBufferString(`{"code":"`+codeSub1OK+`"}`))
	reqOK.Header.Set("Content-Type", "application/json")
	cOK.Request = reqOK.WithContext(service.WithSubsiteTenant(reqOK.Context(), sub1Tenant))
	authH.OAuthCodeExchange(cOK)
	require.Equal(t, http.StatusOK, wOK.Code, wOK.Body.String())
	require.Contains(t, wOK.Body.String(), `"access_token"`)
}

type handlerTestEmailCache struct {
	service.EmailCache
}

func (c *handlerTestEmailCache) GetVerificationCode(context.Context, string) (*service.VerificationCodeData, error) {
	return nil, nil
}

func (c *handlerTestEmailCache) SetVerificationCode(context.Context, string, *service.VerificationCodeData, time.Duration) error {
	return nil
}

func (c *handlerTestEmailCache) DeleteVerificationCode(context.Context, string) error {
	return nil
}

func startHandlerFakeSMTPServer(t *testing.T) (port int, conns *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	var counter atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			counter.Add(1)
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				r := bufio.NewReader(c)
				w := bufio.NewWriter(c)
				_, _ = w.WriteString("220 fake-smtp ESMTP\r\n")
				_ = w.Flush()
				inData := false
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if inData {
						if strings.TrimSpace(line) == "." {
							inData = false
							_, _ = w.WriteString("250 OK\r\n")
							_ = w.Flush()
						}
						continue
					}
					upper := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO"):
						_, _ = w.WriteString("250-fake-smtp\r\n250 AUTH PLAIN LOGIN\r\n")
					case strings.HasPrefix(upper, "AUTH"):
						_, _ = w.WriteString("235 Authentication succeeded\r\n")
					case strings.HasPrefix(upper, "MAIL FROM"):
						_, _ = w.WriteString("250 OK\r\n")
					case strings.HasPrefix(upper, "RCPT TO"):
						_, _ = w.WriteString("250 OK\r\n")
					case upper == "DATA":
						inData = true
						_, _ = w.WriteString("354 Start mail input\r\n")
					case upper == "QUIT":
						_, _ = w.WriteString("221 Bye\r\n")
						_ = w.Flush()
						return
					default:
						_, _ = w.WriteString("250 OK\r\n")
					}
					_ = w.Flush()
				}
			}(conn)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, &counter
}

func TestSubsiteOAuth_SendPendingOAuthVerifyCodeUsesSubsiteSMTP(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)
	service.SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { service.SetSMTPAllowPrivateTargetsForTest(false) })

	platPort, platConns := startHandlerFakeSMTPServer(t)
	subPort, subConns := startHandlerFakeSMTPServer(t)

	subTenant := &service.SubsiteTenant{
		ID:           42,
		OwnerUserID:  10,
		Status:       service.SubsiteStatusActive,
		Domain:       "sub42.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Sub42",
	}
	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub42.example.test": {ID: 42, SubsiteID: 42, Domain: "sub42.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
			},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "pending-smtp-test-secret-1234567890", ExpireHour: 1},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, &rtTLSRateLimiter{allowed: true}, nil)
	secRepo := newHandlerStubSubsiteSecurityRepo()
	secSvc := service.NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	_, err := secSvc.UpdateSMTPConfig(ctx, 42, 10, service.SubsiteSMTPUpdateInput{
		SMTPMode:      service.SubsiteSMTPModeCustom,
		SMTPHost:      "127.0.0.1",
		SMTPPort:      subPort,
		SMTPUsername:  "sub42-user",
		SMTPFromEmail: "noreply@sub42.example.test",
		SMTPFromName:  "Sub42",
		SMTPUseTLS:    false,
		SMTPPassword:  "sub42-pass",
	}, "198.51.100.1")
	require.NoError(t, err)

	settingRepo := &oauthPendingFlowSettingRepoStub{
		values: map[string]string{
			service.SettingKeyRegistrationEnabled: "true",
			service.SettingKeyEmailVerifyEnabled:  "true",
			service.SettingKeySMTPHost:            "127.0.0.1",
			service.SettingKeySMTPPort:            strconv.Itoa(platPort),
			service.SettingKeySMTPUsername:        "plat-user",
			service.SettingKeySMTPPassword:        "plat-pass",
			service.SettingKeySMTPFrom:            "noreply@platform.example.test",
			service.SettingKeySMTPUseTLS:          "false",
		},
	}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	emailSvc := service.NewEmailService(settingRepo, &handlerTestEmailCache{})
	emailSvc.SetSubsiteSecurityReader(secSvc)

	authH, client := newOAuthPendingFlowTestHandler(t, true)
	t.Cleanup(func() { _ = client.Close() })
	userRepo := &oauthPendingFlowUserRepo{client: client}
	authSvc := service.NewAuthService(client, userRepo, nil, nil, cfg, settingSvc, emailSvc, nil, nil, nil, nil, nil, nil)
	authSvc.SetSubsiteService(subSvc)
	authH.authService = authSvc
	authH.settingSvc = settingSvc
	authH.cfg = cfg
	authH.SetSubsiteServices(subSvc, nil)

	subCookieVal := buildSubsiteOriginCookieValue(subTenant.ID, subTenant.Domain, authH.oauthBindCookieSecret())
	wSetup := httptest.NewRecorder()
	cSetup, _ := gin.CreateTestContext(wSetup)
	reqSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil)
	reqSetup.Host = "main.example.test"
	reqSetup.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, subCookieVal))
	cSetup.Request = reqSetup

	require.NoError(t, authH.createOAuthPendingSession(cSetup, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "oidc", ProviderKey: "oidc:subsite:42:https://idp.example.test", ProviderSubject: "sub42-reg"},
		RedirectTo:        "/dashboard",
		BrowserSessionKey: "browser-key-verify-smtp",
		CompletionResponse: map[string]any{
			"auth_result": "complete_registration_required",
		},
	}))
	sessCK := findCookie(wSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessCK)

	// Main-site broker SendPendingOAuthVerifyCode for subsite 42 MUST route via subsite 42's custom SMTP!
	wSend := httptest.NewRecorder()
	cSend, _ := gin.CreateTestContext(wSend)
	reqSend := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"newsubuser@example.test"}`))
	reqSend.Host = "main.example.test"
	reqSend.Header.Set("Content-Type", "application/json")
	reqSend.AddCookie(sessCK)
	reqSend.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-verify-smtp"))
	cSend.Request = reqSend
	authH.SendPendingOAuthVerifyCode(cSend)
	require.Equal(t, http.StatusOK, wSend.Code, wSend.Body.String())
	require.Equal(t, int32(1), subConns.Load())
	require.Equal(t, int32(0), platConns.Load())

	// When subsite 42 disables SMTP, SendPendingOAuthVerifyCode MUST respect disabled SMTP (never leak to platform SMTP)!
	_, err = secSvc.UpdateSMTPConfig(ctx, 42, 10, service.SubsiteSMTPUpdateInput{
		SMTPMode: service.SubsiteSMTPModeDisabled,
	}, "198.51.100.1")
	require.NoError(t, err)

	wDisabled := httptest.NewRecorder()
	cDisabled, _ := gin.CreateTestContext(wDisabled)
	reqDisabled := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"newsubuser2@example.test"}`))
	reqDisabled.Host = "main.example.test"
	reqDisabled.Header.Set("Content-Type", "application/json")
	reqDisabled.AddCookie(sessCK)
	reqDisabled.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-verify-smtp"))
	cDisabled.Request = reqDisabled
	authH.SendPendingOAuthVerifyCode(cDisabled)
	require.NotEqual(t, http.StatusOK, wDisabled.Code)
	require.Equal(t, int32(0), platConns.Load())
}

type failingSubsiteTicketStore struct {
	service.SubsiteOAuthTicketStore
	err error
}

func (f *failingSubsiteTicketStore) StoreSubsiteOAuthTicket(_ context.Context, _ string, _ *service.SubsiteOAuthTicket, _ time.Duration) error {
	return f.err
}

type handlerStubTurnstileVerifier struct{}

func (v *handlerStubTurnstileVerifier) VerifyToken(_ context.Context, _, token, _ string) (*service.TurnstileVerifyResponse, error) {
	return &service.TurnstileVerifyResponse{Success: strings.TrimSpace(token) == "ok"}, nil
}

func TestSubsiteOAuth_TicketFailureWithholdsTokensAndRevokesRefreshToken(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub42.example.test": {ID: 1, SubsiteID: 42, Domain: "sub42.example.test", Status: service.SubsiteDomainStatusActive},
			},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "sub42-ticket-fail-jwt-secret-1234567890", ExpireHour: 1},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, nil, nil)
	rtCache := &handlerStatefulRefreshTokenCache{tokens: make(map[string]*service.RefreshTokenData)}
	authSvc := service.NewAuthService(nil, &rtUserRepo{}, nil, rtCache, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	broker := service.NewSubsiteOAuthBrokerService(&failingSubsiteTicketStore{err: errors.New("redis down")}, subSvc)
	authH := NewAuthHandler(cfg, authSvc, nil, nil, nil, nil, nil, nil)
	authH.SetSubsiteServices(subSvc, broker)

	subID := int64(42)
	pair, err := authSvc.GenerateTokenPair(ctx, &service.User{ID: 88, Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &subID}, "")
	require.NoError(t, err)
	require.NotEmpty(t, rtCache.tokens)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	c.Request.Host = "main.example.test"
	authH.writeOAuthTokenPairWithSubsiteHandoff(
		c,
		&dbent.PendingAuthSession{
			RedirectTo: "/keys",
			LocalFlowState: map[string]any{
				oauthSubsiteIDStateKey:     "42",
				oauthSubsiteDomainStateKey: "sub42.example.test",
			},
		},
		&service.User{ID: 88, SubsiteID: &subID},
		"github",
		pair,
	)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.NotContains(t, w.Body.String(), `"access_token"`)
	require.NotContains(t, w.Body.String(), `"refresh_token"`)
	require.Empty(t, rtCache.tokens, "failed cross-origin ticket issuance MUST revoke temp refresh token")
}

type handlerHostnameTurnstileVerifier struct{}

func (v *handlerHostnameTurnstileVerifier) VerifyToken(_ context.Context, secret, token, _ string) (*service.TurnstileVerifyResponse, error) {
	switch strings.TrimSpace(token) {
	case "tok-main":
		if strings.TrimSpace(secret) != "plat-secret" {
			return &service.TurnstileVerifyResponse{Success: false}, nil
		}
		return &service.TurnstileVerifyResponse{Success: true, Hostname: "main.example.test"}, nil
	case "tok-sub43":
		if strings.TrimSpace(secret) != "sub43-secret" {
			return &service.TurnstileVerifyResponse{Success: false}, nil
		}
		return &service.TurnstileVerifyResponse{Success: true, Hostname: "sub43.example.test"}, nil
	default:
		return &service.TurnstileVerifyResponse{Success: false}, nil
	}
}

func TestSubsiteOAuth_PendingVerifyAndCreateCaptchaHostParity(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	subTenant := &service.SubsiteTenant{
		ID: 43, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub43.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				43: {ID: 43, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub43"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub43.example.test": {ID: 1, SubsiteID: 43, Domain: "sub43.example.test", Status: service.SubsiteDomainStatusActive},
			},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "sub43-captcha-jwt-secret-1234567890", ExpireHour: 1},
		Server: config.ServerConfig{
			FrontendURL: "https://main.example.test",
		},
		Turnstile: config.TurnstileConfig{
			Required: true,
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, nil, nil)
	secRepo := newHandlerStubSubsiteSecurityRepo()

	platPort, platAccepted := startHandlerFakeSMTPServer(t)
	subPort, subAccepted := startHandlerFakeSMTPServer(t)
	service.SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { service.SetSMTPAllowPrivateTargetsForTest(false) })

	settingRepo := &oauthPendingFlowSettingRepoStub{
		values: map[string]string{
			service.SettingKeyRegistrationEnabled: "true",
			service.SettingKeyEmailVerifyEnabled:  "true",
			service.SettingKeyTurnstileEnabled:    "true",
			service.SettingKeyTurnstileSiteKey:    "plat-site",
			service.SettingKeyTurnstileSecretKey:  "plat-secret",
			service.SettingKeySMTPHost:            "127.0.0.1",
			service.SettingKeySMTPPort:            strconv.Itoa(platPort),
			service.SettingKeySMTPUsername:        "plat-user",
			service.SettingKeySMTPPassword:        "plat-pass",
			service.SettingKeySMTPFrom:            "noreply@platform.example.test",
			service.SettingKeySMTPUseTLS:          "false",
		},
	}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	turnstileSvc := service.NewTurnstileService(settingSvc, &handlerHostnameTurnstileVerifier{})
	secSvc := service.NewSubsiteSecurityService(secRepo, subSvc, turnstileSvc, nil, nil)
	settingSvc.SetSubsiteSecurityReader(secSvc)

	// Configure custom SMTP on subsite 43 so we verify SMTP still routes to sub43 even on main-site broker.
	_, err := secSvc.UpdateSMTPConfig(ctx, 43, 10, service.SubsiteSMTPUpdateInput{
		SMTPMode:      service.SubsiteSMTPModeCustom,
		SMTPHost:      "127.0.0.1",
		SMTPPort:      subPort,
		SMTPUsername:  "sub43-user",
		SMTPPassword:  "sub43-pass",
		SMTPFromEmail: "noreply@sub43.example.test",
		SMTPUseTLS:    false,
	}, "198.51.100.1")
	require.NoError(t, err)

	emailCache := &handlerTestEmailCache{}
	emailSvc := service.NewEmailService(settingRepo, emailCache)
	emailSvc.SetSubsiteSecurityReader(secSvc)

	authH, client := newOAuthPendingFlowTestHandler(t, true)
	t.Cleanup(func() { _ = client.Close() })
	userRepo := &oauthPendingFlowUserRepo{client: client}
	authSvc := service.NewAuthService(client, userRepo, nil, nil, cfg, settingSvc, emailSvc, turnstileSvc, nil, nil, nil, nil, nil)
	authSvc.SetSubsiteService(subSvc)
	authH.authService = authSvc
	authH.settingSvc = settingSvc
	authH.cfg = cfg
	authH.SetSubsiteServices(subSvc, nil)

	// 1. Main-site broker pending session (platform Turnstile ON, sub43 captcha OFF).
	subCookieVal := buildSubsiteOriginCookieValue(subTenant.ID, subTenant.Domain, authH.oauthBindCookieSecret())
	wBrokerSetup := httptest.NewRecorder()
	cBrokerSetup, _ := gin.CreateTestContext(wBrokerSetup)
	reqBrokerSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil)
	reqBrokerSetup.Host = "main.example.test"
	reqBrokerSetup.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, subCookieVal))
	cBrokerSetup.Request = reqBrokerSetup
	require.NoError(t, authH.createOAuthPendingSession(cBrokerSetup, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "oidc", ProviderKey: "oidc:subsite:43:https://idp.example.test", ProviderSubject: "sub43-broker"},
		RedirectTo:        "/dashboard",
		BrowserSessionKey: "browser-key-broker",
		CompletionResponse: map[string]any{
			"auth_result": "complete_registration_required",
		},
	}))
	brokerSessCK := findCookie(wBrokerSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, brokerSessCK)

	// Broker page renders main-site Turnstile: missing token fails, tok-main passes,
	// and verification code email still sends through subsite 43's SMTP server.
	wBrokerFail := httptest.NewRecorder()
	cBrokerFail, _ := gin.CreateTestContext(wBrokerFail)
	reqBrokerFail := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"broker-1@example.test"}`))
	reqBrokerFail.Host = "main.example.test"
	reqBrokerFail.Header.Set("Content-Type", "application/json")
	reqBrokerFail.AddCookie(brokerSessCK)
	reqBrokerFail.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-broker"))
	cBrokerFail.Request = reqBrokerFail
	authH.SendPendingOAuthVerifyCode(cBrokerFail)
	require.Equal(t, http.StatusBadRequest, wBrokerFail.Code, wBrokerFail.Body.String())

	wBrokerOK := httptest.NewRecorder()
	cBrokerOK, _ := gin.CreateTestContext(wBrokerOK)
	reqBrokerOK := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"broker-2@example.test","turnstile_token":"tok-main"}`))
	reqBrokerOK.Host = "main.example.test"
	reqBrokerOK.Header.Set("Content-Type", "application/json")
	reqBrokerOK.AddCookie(brokerSessCK)
	reqBrokerOK.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-broker"))
	cBrokerOK.Request = reqBrokerOK
	authH.SendPendingOAuthVerifyCode(cBrokerOK)
	require.Equal(t, http.StatusOK, wBrokerOK.Code, wBrokerOK.Body.String())
	require.Equal(t, int32(1), subAccepted.Load(), "broker verification email must still send via subsite SMTP")
	require.Equal(t, int32(0), platAccepted.Load(), "broker verification email must not fall back to platform SMTP")

	// When platform disables Turnstile and subsite 43 enables Turnstile, main-site broker
	// still uses platform CAPTCHA policy (disabled) so broker users aren't locked out by
	// sub43.example.test hostname pinning.
	settingRepo.values[service.SettingKeyTurnstileEnabled] = "false"
	_, err = secSvc.UpdateCaptchaConfig(ctx, 43, 10, service.SubsiteCaptchaUpdateInput{
		CaptchaProvider:    service.SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "sub43-site",
		TurnstileSecretKey: "sub43-secret",
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	wBrokerPlatOff := httptest.NewRecorder()
	cBrokerPlatOff, _ := gin.CreateTestContext(wBrokerPlatOff)
	reqBrokerPlatOff := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"broker-3@example.test"}`))
	reqBrokerPlatOff.Host = "main.example.test"
	reqBrokerPlatOff.Header.Set("Content-Type", "application/json")
	reqBrokerPlatOff.AddCookie(brokerSessCK)
	reqBrokerPlatOff.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-broker"))
	cBrokerPlatOff.Request = reqBrokerPlatOff
	authH.SendPendingOAuthVerifyCode(cBrokerPlatOff)
	require.Equal(t, http.StatusOK, wBrokerPlatOff.Code, wBrokerPlatOff.Body.String())

	// 2. Same-origin subsite pending session on sub43.example.test.
	settingRepo.values[service.SettingKeyTurnstileEnabled] = "true"
	_, err = secSvc.UpdateCaptchaConfig(ctx, 43, 10, service.SubsiteCaptchaUpdateInput{
		CaptchaProvider: service.SubsiteCaptchaProviderDisabled,
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	wSameSetup := httptest.NewRecorder()
	cSameSetup, _ := gin.CreateTestContext(wSameSetup)
	reqSameSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback", nil)
	reqSameSetup.Host = "sub43.example.test"
	reqSameSetup = reqSameSetup.WithContext(service.WithSubsiteTenant(ctx, subTenant))
	cSameSetup.Request = reqSameSetup
	require.NoError(t, authH.createOAuthPendingSession(cSameSetup, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "oidc", ProviderKey: "oidc:subsite:43:https://idp.example.test", ProviderSubject: "sub43-same"},
		RedirectTo:        "/dashboard",
		BrowserSessionKey: "browser-key-same",
		CompletionResponse: map[string]any{
			"auth_result": "complete_registration_required",
		},
	}))
	sameSessCK := findCookie(wSameSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sameSessCK)

	// Same-origin sub43 with captcha disabled succeeds without token even though platform Turnstile is ON.
	wSameOK := httptest.NewRecorder()
	cSameOK, _ := gin.CreateTestContext(wSameOK)
	reqSameOK := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"same-sub43@example.test"}`))
	reqSameOK.Host = "sub43.example.test"
	reqSameOK.Header.Set("Content-Type", "application/json")
	reqSameOK.AddCookie(sameSessCK)
	reqSameOK.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-same"))
	reqSameOK = reqSameOK.WithContext(service.WithSubsiteTenant(ctx, subTenant))
	cSameOK.Request = reqSameOK
	authH.SendPendingOAuthVerifyCode(cSameOK)
	require.Equal(t, http.StatusOK, wSameOK.Code, wSameOK.Body.String())

	// Enable Turnstile on sub43 -> same-origin requires tok-sub43 and rejects tok-main (wrong hostname).
	_, err = secSvc.UpdateCaptchaConfig(ctx, 43, 10, service.SubsiteCaptchaUpdateInput{
		CaptchaProvider:    service.SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "sub43-site",
		TurnstileSecretKey: "sub43-secret",
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	for _, tc := range []struct {
		name  string
		token string
		code  int
	}{
		{name: "missing-token", token: "", code: http.StatusBadRequest},
		{name: "wrong-host-token", token: "tok-main", code: http.StatusBadRequest},
		{name: "matching-subsite-token", token: "tok-sub43", code: http.StatusOK},
	} {
		t.Run("same-origin-send-code-"+tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			body := `{"email":"same-sub43-check@example.test","turnstile_token":"` + tc.token + `"}`
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code", bytes.NewBufferString(body))
			req.Host = "sub43.example.test"
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(sameSessCK)
			req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-same"))
			req = req.WithContext(service.WithSubsiteTenant(ctx, subTenant))
			c.Request = req
			authH.SendPendingOAuthVerifyCode(c)
			require.Equal(t, tc.code, w.Code, w.Body.String())
		})
	}

	// Replaying a same-origin sub43 session onto main-site host (with platform captcha OFF)
	// MUST STILL enforce sub43's Turnstile policy.
	settingRepo.values[service.SettingKeyTurnstileEnabled] = "false"
	wReplay := httptest.NewRecorder()
	cReplay, _ := gin.CreateTestContext(wReplay)
	reqReplay := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"replay-sub43@example.test"}`))
	reqReplay.Host = "main.example.test"
	reqReplay.Header.Set("Content-Type", "application/json")
	reqReplay.AddCookie(sameSessCK)
	reqReplay.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-same"))
	cReplay.Request = reqReplay
	authH.SendPendingOAuthVerifyCode(cReplay)
	require.Equal(t, http.StatusBadRequest, wReplay.Code, wReplay.Body.String())
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestWeChatOAuth_SubsiteSyntheticEmailIsolationAndSecretRedaction(t *testing.T) {
	ctx := context.Background()
	sub1Ctx := service.WithSubsiteTenant(ctx, &service.SubsiteTenant{
		ID: 1, Status: service.SubsiteStatusActive, Domain: "sub1.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	})
	sub2Ctx := service.WithSubsiteTenant(ctx, &service.SubsiteTenant{
		ID: 2, Status: service.SubsiteStatusActive, Domain: "sub2.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	})

	mainEmail := wechatSyntheticEmailForContext(ctx, "same-union")
	sub1Email := wechatSyntheticEmailForContext(sub1Ctx, "same-union")
	sub2Email := wechatSyntheticEmailForContext(sub2Ctx, "same-union")
	require.Equal(t, wechatSyntheticEmail("same-union"), mainEmail)
	require.NotEqual(t, mainEmail, sub1Email)
	require.NotEqual(t, sub1Email, sub2Email)
	require.True(t, strings.HasSuffix(sub1Email, service.WeChatConnectSyntheticEmailDomain))

	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	// 1. Deterministic transport failure in exchangeWeChatOAuthCode (no live WeChat call).
	prevTokenClient := newWeChatTokenHTTPClient
	newWeChatTokenHTTPClient = func() *http.Client {
		return &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, &url.Error{Op: "Get", URL: r.URL.String(), Err: errors.New("dial tcp timeout")}
			}),
		}
	}
	t.Cleanup(func() { newWeChatTokenHTTPClient = prevTokenClient })

	secretVal := "wx-super-secret-value-999"
	_, err := exchangeWeChatOAuthCode(ctx, wechatOAuthConfig{
		appID:     "wx-app-1",
		appSecret: secretVal,
	}, "auth-code-1")
	require.Error(t, err)
	require.NotContains(t, err.Error(), secretVal)
	require.NotContains(t, err.Error(), "api.weixin.qq.com")
	require.NotContains(t, logBuf.String(), secretVal)
	require.Contains(t, logBuf.String(), "REDACTED")

	// 2. Deterministic cross-origin redirect failure in fetchWeChatUserInfo containing access_token in *url.Error.
	logBuf.Reset()
	prevUserInfoClient := newWeChatUserInfoHTTPClient
	newWeChatUserInfoHTTPClient = func() *http.Client {
		return &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, &url.Error{Op: "Get", URL: r.URL.String(), Err: errors.New("cross-origin redirect rejected")}
			}),
		}
	}
	t.Cleanup(func() { newWeChatUserInfoHTTPClient = prevUserInfoClient })

	accessTokenVal := "wx-access-token-secret-777"
	openIDVal := "wx-openid-sensitive-888"
	_, err = fetchWeChatUserInfo(ctx, &wechatOAuthTokenResponse{
		AccessToken: accessTokenVal,
		OpenID:      openIDVal,
	})
	require.Error(t, err)
	require.Equal(t, "request wechat userinfo failed", err.Error())
	require.NotContains(t, err.Error(), accessTokenVal)
	require.NotContains(t, err.Error(), openIDVal)
	require.NotContains(t, err.Error(), "api.weixin.qq.com")
	require.NotContains(t, logBuf.String(), accessTokenVal)
	require.NotContains(t, logBuf.String(), openIDVal)
	require.Contains(t, logBuf.String(), "REDACTED")

	// 3. Malformed provider Location header inside *url.Error MUST NOT leak raw header text into logs.
	logBuf.Reset()
	newWeChatTokenHTTPClient = func() *http.Client {
		return &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, &url.Error{
					Op:  "Get",
					URL: r.URL.String(),
					Err: errors.New(`failed to parse Location header "https://evil.test/?leaked=header-secret"`),
				}
			}),
		}
	}
	_, err = exchangeWeChatOAuthCode(ctx, wechatOAuthConfig{
		appID:     "wx-app-1",
		appSecret: secretVal,
	}, "auth-code-2")
	require.Error(t, err)
	require.Equal(t, "request wechat access token failed", err.Error())
	require.NotContains(t, logBuf.String(), "leaked=header-secret")
	require.NotContains(t, logBuf.String(), "Location header")
	require.NotContains(t, logBuf.String(), secretVal)
	require.Contains(t, logBuf.String(), "REDACTED")
}

type rolePromotingOnSecondGetUserRepo struct {
	*oauthPendingFlowUserRepo
	getCalls atomic.Int32
}

func (r *rolePromotingOnSecondGetUserRepo) GetByID(ctx context.Context, id int64) (*service.User, error) {
	u, err := r.oauthPendingFlowUserRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.getCalls.Add(1) >= 2 {
		// Simulate role promotion in DB between initial check and finalizePendingOAuthBindOn2FAComplete reload.
		_, _ = r.oauthPendingFlowUserRepo.client.User.UpdateOneID(id).SetRole(service.RoleAdmin).Save(ctx)
		u.Role = service.RoleAdmin
	}
	return u, nil
}

func TestAuthHandler_BuildTokenPairAuthResponse_NoFallbackOnAdminSubsiteLoginForbidden(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	subTenant := &service.SubsiteTenant{
		ID: 55, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub55.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "sub55-admin-fallback-jwt-secret-123456", ExpireHour: 1},
	}
	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				55: {ID: 55, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub55"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub55.example.test": {ID: 1, SubsiteID: 55, Domain: "sub55.example.test", Status: service.SubsiteDomainStatusActive},
			},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, nil, nil)

	// Simulate a user promoted to RoleAdmin between the initial login check and token generation
	// while signing in on an active subsite domain.
	authSvc := service.NewAuthService(nil, &rtUserRepo{}, nil, &handlerStatefulRefreshTokenCache{}, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	authSvc.SetSubsiteService(subSvc)
	authH := NewAuthHandler(cfg, authSvc, nil, nil, nil, nil, nil, nil)
	authH.SetSubsiteServices(subSvc, nil)

	promotedAdmin := &service.User{
		ID:     501,
		Email:  "promoted-admin@example.test",
		Role:   service.RoleAdmin,
		Status: service.StatusActive,
	}

	// 1. Direct buildTokenPairAuthResponse on active subsite MUST return 403 ACCOUNT_LOGIN_FORBIDDEN
	// and MUST NOT fall back to GenerateToken.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa", nil)
	req.Host = "sub55.example.test"
	c.Request = req.WithContext(service.WithSubsiteTenant(ctx, subTenant))

	resp, ok := buildTokenPairAuthResponse(c, authSvc, promotedAdmin)
	require.False(t, ok)
	require.Empty(t, resp.AccessToken)
	require.Empty(t, resp.RefreshToken)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")

	// 2. End-to-end Login2FA with PendingOAuthBind on active subsite where user is promoted
	// to RoleAdmin between initial Login2FA check and finalizePendingOAuthBindOn2FAComplete reload:
	// MUST return 403 ACCOUNT_LOGIN_FORBIDDEN and zero tokens.
	pendingH, client := newOAuthPendingFlowTestHandler(t, false)
	t.Cleanup(func() { _ = client.Close() })
	totpSecret := "JBSWY3DPEHPK3PXP"
	createdUser, err := client.User.Create().
		SetEmail("promoted-2fa@example.test").
		SetPasswordHash("$2a$10$aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		SetTotpEnabled(true).
		SetTotpSecretEncrypted(totpSecret).
		Save(ctx)
	require.NoError(t, err)

	baseRepo := &oauthPendingFlowUserRepo{client: client}
	promotingRepo := &rolePromotingOnSecondGetUserRepo{oauthPendingFlowUserRepo: baseRepo}
	pendingAuthSvc := service.NewAuthService(client, promotingRepo, nil, &handlerStatefulRefreshTokenCache{}, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	pendingAuthSvc.SetSubsiteService(subSvc)
	totpCache := &stubHandlerTotpCache{sessions: map[string]*service.TotpLoginSession{}, used: map[string]bool{}}
	totpSvc := service.NewTotpService(promotingRepo, &stubHandlerEncryptor{}, totpCache, nil, nil, nil)
	userSvc := service.NewUserService(promotingRepo, nil, nil, nil)
	pendingH.authService = pendingAuthSvc
	pendingH.userService = userSvc
	pendingH.totpService = totpSvc
	pendingH.SetSubsiteServices(subSvc, nil)

	// Create pending OAuth session for this user on subsite 55.
	wSetup := httptest.NewRecorder()
	cSetup, _ := gin.CreateTestContext(wSetup)
	reqSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback", nil)
	reqSetup.Host = "sub55.example.test"
	cSetup.Request = reqSetup.WithContext(service.WithSubsiteTenant(ctx, subTenant))
	require.NoError(t, pendingH.createOAuthPendingSession(cSetup, oauthPendingSessionPayload{
		Intent:              oauthIntentLogin,
		Identity:            service.PendingAuthIdentityKey{ProviderType: "oidc", ProviderKey: "oidc:subsite:55:https://idp.example.test", ProviderSubject: "sub55-prom"},
		TargetUserID:        &createdUser.ID,
		ResolvedEmail:       createdUser.Email,
		RedirectTo:          "/dashboard",
		BrowserSessionKey:   "browser-prom-55",
		PendingBindAfter2FA: true,
	}))
	sessCK := findCookie(wSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessCK)

	tempTok, err := totpSvc.CreateLoginSessionForFactors(
		ctx,
		createdUser.ID,
		createdUser.Email,
		[]service.Factor{service.FactorTOTP},
		nil,
		&service.PendingOAuthBindLoginSession{
			PendingSessionToken: sessCK.Value,
			BrowserSessionKey:   "browser-prom-55",
		},
	)
	require.NoError(t, err)
	code, err := totp.GenerateCode(totpSecret, time.Now())
	require.NoError(t, err)

	w2FA := httptest.NewRecorder()
	c2FA, _ := gin.CreateTestContext(w2FA)
	req2FA := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa",
		bytes.NewBufferString(`{"temp_token":"`+tempTok+`","totp_code":"`+code+`"}`))
	req2FA.Host = "sub55.example.test"
	req2FA.Header.Set("Content-Type", "application/json")
	c2FA.Request = req2FA.WithContext(service.WithSubsiteTenant(ctx, subTenant))
	pendingH.Login2FA(c2FA)
	require.Equal(t, http.StatusForbidden, w2FA.Code, w2FA.Body.String())
	require.Contains(t, w2FA.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")
	require.NotContains(t, w2FA.Body.String(), `"access_token"`)
	require.NotContains(t, w2FA.Body.String(), `"refresh_token"`)

	// 3. Verify respondWithTokenPairAndSubsiteHandoff also blocks cross-origin broker 2FA handoff if user is promoted to admin.
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa", nil)
	pendingH.respondWithTokenPairAndSubsiteHandoff(c2, promotedAdmin, &service.SubsiteOAuthHandoffSession{
		SubsiteID:  55,
		Domain:     "sub55.example.test",
		RedirectTo: "/dashboard",
		Provider:   "github",
	})
	require.Equal(t, http.StatusForbidden, w2.Code, w2.Body.String())
	require.Contains(t, w2.Body.String(), "ACCOUNT_LOGIN_FORBIDDEN")
	require.NotContains(t, w2.Body.String(), `"access_token"`)
	require.NotContains(t, w2.Body.String(), `"refresh_token"`)
}

func TestSubsiteOAuth_ExchangePendingCompletionWithholdsTokensOnTicketFailure(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	subTenant := &service.SubsiteTenant{
		ID:           42,
		OwnerUserID:  10,
		Status:       service.SubsiteStatusActive,
		Domain:       "sub42.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Sub42",
	}
	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub42.example.test": {ID: 42, SubsiteID: 42, Domain: "sub42.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
			},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "exchange-ticket-fail-secret-12345678", ExpireHour: 1},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, &rtTLSRateLimiter{allowed: true}, nil)
	broker := service.NewSubsiteOAuthBrokerService(&failingSubsiteTicketStore{err: errors.New("redis down")}, subSvc)
	rtCache := &handlerStatefulRefreshTokenCache{tokens: make(map[string]*service.RefreshTokenData)}

	authH, client := newOAuthPendingFlowTestHandlerWithDependencies(t, oauthPendingFlowTestHandlerOptions{
		refreshTokenCache: rtCache,
	})
	t.Cleanup(func() { _ = client.Close() })
	authH.cfg = cfg
	authH.SetSubsiteServices(subSvc, broker)

	entUser, err := client.User.Create().
		SetEmail("sub42-fail-exchange@example.test").
		SetUsername("sub42_fail_exchange").
		SetPasswordHash("x").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		SetSubsiteID(42).
		Save(ctx)
	require.NoError(t, err)

	subCookieVal := buildSubsiteOriginCookieValue(subTenant.ID, subTenant.Domain, authH.oauthBindCookieSecret())
	wSetup := httptest.NewRecorder()
	cSetup, _ := gin.CreateTestContext(wSetup)
	reqSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/callback", nil)
	reqSetup.Host = "main.example.test"
	reqSetup.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, subCookieVal))
	cSetup.Request = reqSetup

	require.NoError(t, authH.createOAuthPendingSession(cSetup, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "github", ProviderKey: "github:subsite:42", ProviderSubject: "gh-sub42-fail"},
		TargetUserID:      &entUser.ID,
		ResolvedEmail:     entUser.Email,
		RedirectTo:        "/keys",
		BrowserSessionKey: "browser-key-handoff-fail",
		UpstreamIdentityClaims: map[string]any{
			"email":          entUser.Email,
			"email_verified": true,
		},
	}))
	sessCK := findCookie(wSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessCK)

	wEx := httptest.NewRecorder()
	cEx, _ := gin.CreateTestContext(wEx)
	reqEx := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	reqEx.Host = "main.example.test"
	reqEx.AddCookie(sessCK)
	reqEx.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-handoff-fail"))
	cEx.Request = reqEx
	authH.ExchangePendingOAuthCompletion(cEx)
	require.Equal(t, http.StatusServiceUnavailable, wEx.Code, wEx.Body.String())
	require.NotContains(t, wEx.Body.String(), `"access_token"`)
	require.NotContains(t, wEx.Body.String(), `"refresh_token"`)
	require.NotContains(t, wEx.Body.String(), `"expires_in"`)
	require.NotContains(t, wEx.Body.String(), `"token_type"`)
	require.Empty(t, rtCache.tokens, "failed ExchangePendingOAuthCompletion ticket issuance MUST revoke refresh token")
}

type countingHandlerTurnstileVerifier struct {
	calls atomic.Int32
}

func (v *countingHandlerTurnstileVerifier) VerifyToken(_ context.Context, _, _, _ string) (*service.TurnstileVerifyResponse, error) {
	v.calls.Add(1)
	return &service.TurnstileVerifyResponse{Success: true, Hostname: "sub44.example.test"}, nil
}

func TestSubsiteOAuth_PendingSessionRejectsDomainReassignedToTenantBMidSession(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	tenant43 := &service.SubsiteTenant{
		ID: 43, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "moved.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	tenant44 := &service.SubsiteTenant{
		ID: 44, OwnerUserID: 20, Status: service.SubsiteStatusActive, Domain: "moved.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				43: {ID: 43, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub43"},
				44: {ID: 44, OwnerUserID: 20, Status: service.SubsiteStatusActive, SiteName: "Sub44"},
			},
			domains: map[string]*service.SubsiteDomain{
				"moved.example.test": {ID: 1, SubsiteID: 43, Domain: "moved.example.test", Status: service.SubsiteDomainStatusActive},
				"sub44.example.test": {ID: 2, SubsiteID: 44, Domain: "sub44.example.test", Status: service.SubsiteDomainStatusActive},
			},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "moved-domain-jwt-secret-1234567890", ExpireHour: 1},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, nil, nil)
	secRepo := newHandlerStubSubsiteSecurityRepo()

	smtp44Port, smtp44Conns := startHandlerFakeSMTPServer(t)
	service.SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { service.SetSMTPAllowPrivateTargetsForTest(false) })

	settingRepo := &oauthPendingFlowSettingRepoStub{
		values: map[string]string{
			service.SettingKeyRegistrationEnabled: "true",
			service.SettingKeyEmailVerifyEnabled:  "true",
		},
	}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	turnstileVerifier := &countingHandlerTurnstileVerifier{}
	turnstileSvc := service.NewTurnstileService(settingSvc, turnstileVerifier)
	secSvc := service.NewSubsiteSecurityService(secRepo, subSvc, turnstileSvc, nil, nil)
	settingSvc.SetSubsiteSecurityReader(secSvc)

	_, err := secSvc.UpdateCaptchaConfig(ctx, 44, 20, service.SubsiteCaptchaUpdateInput{
		CaptchaProvider:    service.SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "sub44-site",
		TurnstileSecretKey: "sub44-secret",
	}, "198.51.100.1")
	require.NoError(t, err)
	_, err = secSvc.UpdateSMTPConfig(ctx, 44, 20, service.SubsiteSMTPUpdateInput{
		SMTPMode:      service.SubsiteSMTPModeCustom,
		SMTPHost:      "127.0.0.1",
		SMTPPort:      smtp44Port,
		SMTPUsername:  "sub44-user",
		SMTPFromEmail: "noreply@sub44.example.test",
		SMTPFromName:  "Sub44",
		SMTPUseTLS:    false,
		SMTPPassword:  "sub44-pass",
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	emailSvc := service.NewEmailService(settingRepo, &handlerTestEmailCache{})
	emailSvc.SetSubsiteSecurityReader(secSvc)

	authH, client := newOAuthPendingFlowTestHandler(t, true)
	t.Cleanup(func() { _ = client.Close() })
	userRepo := &oauthPendingFlowUserRepo{client: client}
	authSvc := service.NewAuthService(client, userRepo, nil, &handlerStatefulRefreshTokenCache{}, cfg, settingSvc, emailSvc, turnstileSvc, nil, nil, nil, nil, nil)
	authSvc.SetSubsiteService(subSvc)
	authH.authService = authSvc
	authH.settingSvc = settingSvc
	authH.cfg = cfg
	authH.SetSubsiteServices(subSvc, nil)

	// 0. Sanity check: a valid pending session belonging to tenant 44 routes through tenant 44's SMTP listener.
	sub44ValidTenant := &service.SubsiteTenant{
		ID: 44, OwnerUserID: 20, Status: service.SubsiteStatusActive, Domain: "sub44.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	wValidSetup := httptest.NewRecorder()
	cValidSetup, _ := gin.CreateTestContext(wValidSetup)
	reqValidSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback", nil)
	reqValidSetup.Host = "sub44.example.test"
	cValidSetup.Request = reqValidSetup.WithContext(service.WithSubsiteTenant(ctx, sub44ValidTenant))
	require.NoError(t, authH.createOAuthPendingSession(cValidSetup, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "oidc", ProviderKey: "oidc:subsite:44:https://idp.example.test", ProviderSubject: "sub44-valid"},
		RedirectTo:        "/dashboard",
		BrowserSessionKey: "browser-key-sub44-valid",
		CompletionResponse: map[string]any{
			"auth_result": "complete_registration_required",
		},
	}))
	validSessCK := findCookie(wValidSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, validSessCK)

	wValidSend := httptest.NewRecorder()
	cValidSend, _ := gin.CreateTestContext(wValidSend)
	reqValidSend := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"valid-sub44@example.test","turnstile_token":"tok"}`))
	reqValidSend.Host = "sub44.example.test"
	reqValidSend.Header.Set("Content-Type", "application/json")
	reqValidSend.AddCookie(validSessCK)
	reqValidSend.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-sub44-valid"))
	cValidSend.Request = reqValidSend.WithContext(service.WithSubsiteTenant(ctx, sub44ValidTenant))
	authH.SendPendingOAuthVerifyCode(cValidSend)
	require.Equal(t, http.StatusOK, wValidSend.Code, wValidSend.Body.String())
	connsAfterValid := smtp44Conns.Load()
	require.Greater(t, connsAfterValid, int32(0), "valid tenant 44 email send must increment tenant 44 SMTP connection counter")

	// Session originates on moved.example.test while owned by tenant 43.
	wSetup := httptest.NewRecorder()
	cSetup, _ := gin.CreateTestContext(wSetup)
	reqSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback", nil)
	reqSetup.Host = "moved.example.test"
	cSetup.Request = reqSetup.WithContext(service.WithSubsiteTenant(ctx, tenant43))
	require.NoError(t, authH.createOAuthPendingSession(cSetup, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "oidc", ProviderKey: "oidc:subsite:43:https://idp.example.test", ProviderSubject: "sub43-moved"},
		RedirectTo:        "/dashboard",
		BrowserSessionKey: "browser-key-moved",
		CompletionResponse: map[string]any{
			"auth_result": "complete_registration_required",
		},
	}))
	sessCK := findCookie(wSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessCK)

	// Mid-session: moved.example.test is reassigned to tenant 44.
	subRepo.domains["moved.example.test"] = &service.SubsiteDomain{
		ID: 1, SubsiteID: 44, Domain: "moved.example.test", Status: service.SubsiteDomainStatusActive,
	}

	// Reset verifier call counter after UpdateCaptchaConfig's ValidateSecretKey call.
	turnstileVerifier.calls.Store(0)

	// 1. SendPendingOAuthVerifyCode on reassigned tenant 44 host MUST reject BEFORE VerifyCaptcha & SMTP.
	wSend := httptest.NewRecorder()
	cSend, _ := gin.CreateTestContext(wSend)
	reqSend := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"victim@example.test","turnstile_token":"tok"}`))
	reqSend.Host = "moved.example.test"
	reqSend.Header.Set("Content-Type", "application/json")
	reqSend.AddCookie(sessCK)
	reqSend.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-moved"))
	cSend.Request = reqSend.WithContext(service.WithSubsiteTenant(ctx, tenant44))
	authH.SendPendingOAuthVerifyCode(cSend)
	require.Equal(t, http.StatusForbidden, wSend.Code, wSend.Body.String())
	require.Zero(t, turnstileVerifier.calls.Load(), "mismatch MUST reject before VerifyCaptcha")
	require.Equal(t, connsAfterValid, smtp44Conns.Load(), "mismatch MUST reject before email delivery")

	// 2. SendPendingOAuthVerifyCode on broker host MUST also reject reassigned domain BEFORE VerifyCaptcha & SMTP.
	wBroker := httptest.NewRecorder()
	cBroker, _ := gin.CreateTestContext(wBroker)
	reqBroker := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/send-verify-code",
		bytes.NewBufferString(`{"email":"victim@example.test","turnstile_token":"tok"}`))
	reqBroker.Host = "main.example.test"
	reqBroker.Header.Set("Content-Type", "application/json")
	reqBroker.AddCookie(sessCK)
	reqBroker.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-moved"))
	cBroker.Request = reqBroker
	authH.SendPendingOAuthVerifyCode(cBroker)
	require.Equal(t, http.StatusBadRequest, wBroker.Code, wBroker.Body.String())
	require.Zero(t, turnstileVerifier.calls.Load(), "reassigned domain MUST reject before VerifyCaptcha")
	require.Equal(t, connsAfterValid, smtp44Conns.Load(), "reassigned domain MUST reject before email delivery")

	// 3. bindPendingOAuthLogin, createPendingOAuthAccount, ExchangePendingOAuthCompletion MUST all reject before VerifyCaptcha/completion.
	wBind := httptest.NewRecorder()
	cBind, _ := gin.CreateTestContext(wBind)
	reqBind := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/bind-login",
		bytes.NewBufferString(`{"email":"victim@example.test","password":"Password123!"}`))
	reqBind.Host = "moved.example.test"
	reqBind.Header.Set("Content-Type", "application/json")
	reqBind.AddCookie(sessCK)
	reqBind.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-moved"))
	cBind.Request = reqBind.WithContext(service.WithSubsiteTenant(ctx, tenant44))
	authH.BindPendingOAuthLogin(cBind)
	require.Equal(t, http.StatusForbidden, wBind.Code, wBind.Body.String())
	require.Zero(t, turnstileVerifier.calls.Load())

	wCreate := httptest.NewRecorder()
	cCreate, _ := gin.CreateTestContext(wCreate)
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/create-account",
		bytes.NewBufferString(`{"email":"fresh-victim@example.test","password":"Password123!","verify_code":"123456"}`))
	reqCreate.Host = "moved.example.test"
	reqCreate.Header.Set("Content-Type", "application/json")
	reqCreate.AddCookie(sessCK)
	reqCreate.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-moved"))
	cCreate.Request = reqCreate.WithContext(service.WithSubsiteTenant(ctx, tenant44))
	authH.CreatePendingOAuthAccount(cCreate)
	require.Equal(t, http.StatusForbidden, wCreate.Code, wCreate.Body.String())
	require.Zero(t, turnstileVerifier.calls.Load())

	wEx := httptest.NewRecorder()
	cEx, _ := gin.CreateTestContext(wEx)
	reqEx := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	reqEx.Host = "moved.example.test"
	reqEx.AddCookie(sessCK)
	reqEx.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-moved"))
	cEx.Request = reqEx.WithContext(service.WithSubsiteTenant(ctx, tenant44))
	authH.ExchangePendingOAuthCompletion(cEx)
	require.Equal(t, http.StatusForbidden, wEx.Code, wEx.Body.String())
}

type toggleableSubsiteTicketStore struct {
	err     error
	tickets map[string]*service.SubsiteOAuthTicket
}

func (s *toggleableSubsiteTicketStore) StoreSubsiteOAuthTicket(_ context.Context, ticket string, data *service.SubsiteOAuthTicket, _ time.Duration) error {
	if s.err != nil {
		return s.err
	}
	if s.tickets == nil {
		s.tickets = make(map[string]*service.SubsiteOAuthTicket)
	}
	cp := *data
	s.tickets[ticket] = &cp
	return nil
}

func (s *toggleableSubsiteTicketStore) ConsumeSubsiteOAuthTicket(_ context.Context, ticket string) (*service.SubsiteOAuthTicket, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.tickets == nil {
		return nil, service.ErrSubsiteOAuthTicketInvalid
	}
	data, ok := s.tickets[ticket]
	if !ok {
		return nil, service.ErrSubsiteOAuthTicketInvalid
	}
	delete(s.tickets, ticket)
	cp := *data
	return &cp, nil
}

func TestSubsiteOAuth_BrokerStateBindsTenantAcrossConcurrentProviderStarts(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	oidcUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"oidc-tok","token_type":"Bearer","expires_in":3600}`))
		case "/userinfo":
			_, _ = w.Write([]byte(`{"sub":"oidc-sub-cwe841","preferred_username":"cwe841_user"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer oidcUpstream.Close()

	authH, secSvc, subSvc, _, settingSvc := newSubsiteOAuthSecurityEnv(t, map[string]string{
		service.SettingKeyOIDCConnectEnabled:             "true",
		service.SettingKeyOIDCConnectClientID:            "plat-oidc-id",
		service.SettingKeyOIDCConnectClientSecret:        "plat-oidc-sec",
		service.SettingKeyOIDCConnectIssuerURL:           "https://idp.example.test",
		service.SettingKeyOIDCConnectAuthorizeURL:        oidcUpstream.URL + "/authorize",
		service.SettingKeyOIDCConnectTokenURL:            oidcUpstream.URL + "/token",
		service.SettingKeyOIDCConnectUserInfoURL:         oidcUpstream.URL + "/userinfo",
		service.SettingKeyOIDCConnectScopes:              "openid profile email",
		service.SettingKeyOIDCConnectRedirectURL:         "https://main.example.test/api/v1/auth/oauth/oidc/callback",
		service.SettingKeyOIDCConnectFrontendRedirectURL: "/auth/oidc/callback",
		service.SettingKeyOIDCConnectUsePKCE:             "false",
		service.SettingKeyOIDCConnectValidateIDToken:     "false",
		service.SettingKeyGitHubOAuthRedirectURL:         "https://main.example.test/api/v1/auth/oauth/github/callback",
		service.SettingKeyGitHubOAuthFrontendRedirectURL: "/auth/oauth/callback",
	})
	_, err := secSvc.UpdateOAuthConfig(ctx, 1, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderOIDC: {Mode: service.SubsiteOAuthModeInheritPlatform},
	}, "127.0.0.1")
	require.NoError(t, err)
	_, err = secSvc.UpdateOAuthConfig(ctx, 2, 20, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderGitHub: {Mode: service.SubsiteOAuthModeInheritPlatform},
		service.SubsiteOAuthProviderWeChat: {Mode: service.SubsiteOAuthModeInheritPlatform},
	}, "127.0.0.1")
	require.NoError(t, err)
	_ = subSvc
	_ = settingSvc

	// Step 1: Start OIDC for subsite 1 (sub1.example.test) on the broker.
	wStart1 := httptest.NewRecorder()
	cStart1, _ := gin.CreateTestContext(wStart1)
	reqStart1 := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/start?subsite_domain=sub1.example.test&redirect=/keys", nil)
	reqStart1.Host = "main.example.test"
	cStart1.Request = reqStart1
	authH.OIDCOAuthStart(cStart1)
	require.Equal(t, http.StatusFound, wStart1.Code)
	oidcAuthURL, err := url.Parse(wStart1.Header().Get("Location"))
	require.NoError(t, err)
	oidcState := oidcAuthURL.Query().Get("state")
	require.NotEmpty(t, oidcState)
	oidcStateCK := findCookie(wStart1.Result().Cookies(), oidcOAuthStateCookieName)
	oidcRedirCK := findCookie(wStart1.Result().Cookies(), oidcOAuthRedirectCookie)
	oidcIntentCK := findCookie(wStart1.Result().Cookies(), oidcOAuthIntentCookieName)
	oidcBrowserCK := findCookie(wStart1.Result().Cookies(), oauthPendingBrowserCookieName)
	require.NotNil(t, oidcStateCK)
	require.NotNil(t, oidcBrowserCK)

	// Step 2: In the same browser, start GitHub and WeChat for subsite 2 (sub2.example.test),
	// overwriting the shared oauth_subsite_origin cookie to sub2 without invalidating OIDC's state.
	wStartGH := httptest.NewRecorder()
	cStartGH, _ := gin.CreateTestContext(wStartGH)
	reqStartGH := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/start?subsite_domain=sub2.example.test", nil)
	reqStartGH.Host = "main.example.test"
	cStartGH.Request = reqStartGH
	authH.GitHubOAuthStart(cStartGH)
	require.Equal(t, http.StatusFound, wStartGH.Code)

	wStartWX := httptest.NewRecorder()
	cStartWX, _ := gin.CreateTestContext(wStartWX)
	reqStartWX := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/start?subsite_domain=sub2.example.test", nil)
	reqStartWX.Host = "main.example.test"
	cStartWX.Request = reqStartWX
	authH.WeChatOAuthStart(cStartWX)
	require.Equal(t, http.StatusFound, wStartWX.Code)
	overwrittenOriginCK := findCookie(wStartWX.Result().Cookies(), oauthSubsiteOriginCookieName)
	require.NotNil(t, overwrittenOriginCK)

	// Step 3: Complete OIDC callback carrying OIDC's state cookie AND the overwritten sub2 origin cookie.
	// Callback MUST still bind and resolve subsite 1 (never subsite 2!).
	wCB := httptest.NewRecorder()
	cCB, _ := gin.CreateTestContext(wCB)
	reqCB := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback?code=c1&state="+url.QueryEscape(oidcState), nil)
	reqCB.Host = "main.example.test"
	reqCB.AddCookie(oidcStateCK)
	if oidcRedirCK != nil {
		reqCB.AddCookie(oidcRedirCK)
	}
	if oidcIntentCK != nil {
		reqCB.AddCookie(oidcIntentCK)
	}
	reqCB.AddCookie(oidcBrowserCK)
	reqCB.AddCookie(overwrittenOriginCK)
	cCB.Request = reqCB
	authH.OIDCOAuthCallback(cCB)
	require.Equal(t, http.StatusFound, wCB.Code)
	require.Equal(t, "/auth/oidc/callback", wCB.Header().Get("Location"))

	pendSessCK := findCookie(wCB.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, pendSessCK)
	sessToken, err := decodeCookieValue(pendSessCK.Value)
	require.NoError(t, err)
	pendSess, err := authH.entClient().PendingAuthSession.Query().
		Where(pendingauthsession.SessionTokenEQ(sessToken)).
		Only(ctx)
	require.NoError(t, err)
	require.Equal(t, "oidc:subsite:1:https://idp.example.test", pendSess.ProviderKey)
	require.Equal(t, "1", pendingSessionStringValue(pendSess.LocalFlowState, oauthSubsiteIDStateKey))
	require.Equal(t, "sub1.example.test", pendingSessionStringValue(pendSess.LocalFlowState, oauthSubsiteDomainStateKey))

	// Step 4: If sub1's OAuth is disabled mid-transaction before callback completes,
	// callback MUST reject rather than falling back to sub2 or main site.
	_, err = secSvc.UpdateOAuthConfig(ctx, 1, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderOIDC: {Mode: service.SubsiteOAuthModeDisabled},
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	wDisabled := httptest.NewRecorder()
	cDisabled, _ := gin.CreateTestContext(wDisabled)
	reqDisabled := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback?code=c2&state="+url.QueryEscape(oidcState), nil)
	reqDisabled.Host = "main.example.test"
	reqDisabled.AddCookie(oidcStateCK)
	if oidcRedirCK != nil {
		reqDisabled.AddCookie(oidcRedirCK)
	}
	if oidcIntentCK != nil {
		reqDisabled.AddCookie(oidcIntentCK)
	}
	reqDisabled.AddCookie(oidcBrowserCK)
	reqDisabled.AddCookie(overwrittenOriginCK)
	cDisabled.Request = reqDisabled
	authH.OIDCOAuthCallback(cDisabled)
	require.Equal(t, http.StatusFound, wDisabled.Code)
	require.Contains(t, wDisabled.Header().Get("Location"), "error=login_blocked")
}

func TestSubsiteOAuth_OIDCMigratesVerifiedLegacySubsiteBindingOnly(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	var currentSubject string
	oidcUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"oidc-tok","token_type":"Bearer","expires_in":3600}`))
		case "/userinfo":
			// Intentionally omit email so legacy lookup is the only path back to the existing account.
			_, _ = w.Write([]byte(`{"sub":"` + currentSubject + `","preferred_username":"returning_user"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer oidcUpstream.Close()

	const issuer = "https://idp.example.test"
	authH, secSvc, _, _, _ := newSubsiteOAuthSecurityEnv(t, map[string]string{
		service.SettingKeyOIDCConnectEnabled:             "true",
		service.SettingKeyOIDCConnectClientID:            "plat-oidc-id",
		service.SettingKeyOIDCConnectClientSecret:        "plat-oidc-sec",
		service.SettingKeyOIDCConnectIssuerURL:           issuer,
		service.SettingKeyOIDCConnectAuthorizeURL:        oidcUpstream.URL + "/authorize",
		service.SettingKeyOIDCConnectTokenURL:            oidcUpstream.URL + "/token",
		service.SettingKeyOIDCConnectUserInfoURL:         oidcUpstream.URL + "/userinfo",
		service.SettingKeyOIDCConnectScopes:              "openid profile email",
		service.SettingKeyOIDCConnectRedirectURL:         "https://main.example.test/api/v1/auth/oauth/oidc/callback",
		service.SettingKeyOIDCConnectFrontendRedirectURL: "/auth/oidc/callback",
		service.SettingKeyOIDCConnectUsePKCE:             "false",
		service.SettingKeyOIDCConnectValidateIDToken:     "false",
		service.SettingKeyGitHubOAuthRedirectURL:         "https://main.example.test/api/v1/auth/oauth/github/callback",
		service.SettingKeyGitHubOAuthFrontendRedirectURL: "/auth/oauth/callback",
	})
	_, err := secSvc.UpdateOAuthConfig(ctx, 1, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderOIDC: {Mode: service.SubsiteOAuthModeInheritPlatform},
	}, "127.0.0.1")
	require.NoError(t, err)
	client := authH.entClient()

	createLegacyUser := func(email string, role string, subsiteID *int64, subj string) (*dbent.User, *dbent.AuthIdentity) {
		b := client.User.Create().
			SetEmail(email).
			SetUsername(strings.Split(email, "@")[0]).
			SetPasswordHash("x").
			SetRole(role).
			SetStatus(service.StatusActive)
		if subsiteID != nil {
			b = b.SetSubsiteID(*subsiteID)
		}
		u, err := b.Save(ctx)
		require.NoError(t, err)
		subjPlain, subjHash, subjPrefix := pendingSessionSubjectFields("oidc", subj)
		idRow, err := client.AuthIdentity.Create().
			SetUserID(u.ID).
			SetProviderType("oidc").
			SetProviderKey(issuer).
			SetNillableProviderSubject(subjPlain).
			SetNillableProviderSubjectHash(subjHash).
			SetNillableProviderSubjectPrefix(subjPrefix).
			Save(ctx)
		require.NoError(t, err)
		return u, idRow
	}

	sub1ID := int64(1)
	sub2ID := int64(2)
	sub1User, sub1Identity := createLegacyUser("sub1-legacy@example.test", service.RoleUser, &sub1ID, "subj-sub1")
	_, mainIdentity := createLegacyUser("main-legacy@example.test", service.RoleUser, nil, "subj-main")
	_, sub2Identity := createLegacyUser("sub2-legacy@example.test", service.RoleUser, &sub2ID, "subj-sub2")
	_, adminIdentity := createLegacyUser("admin-legacy@example.test", service.RoleAdmin, &sub1ID, "subj-admin")

	sub1OriginVal := buildSubsiteOriginCookieValue(1, "sub1.example.test", authH.oauthBindCookieSecret())
	runCallback := func(subj string) *dbent.PendingAuthSession {
		currentSubject = subj
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		state := "state-" + subj
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback?code=c1&state="+url.QueryEscape(state), nil)
		req.Host = "main.example.test"
		req.AddCookie(encodedCookie(oidcOAuthStateCookieName, state))
		req.AddCookie(encodedCookie(oidcOAuthRedirectCookie, "/dashboard"))
		req.AddCookie(encodedCookie(oidcOAuthIntentCookieName, oauthIntentLogin))
		req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-"+subj))
		req.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, sub1OriginVal))
		c.Request = req
		authH.OIDCOAuthCallback(c)
		require.Equal(t, http.StatusFound, w.Code)
		require.Equal(t, "/auth/oidc/callback", w.Header().Get("Location"))
		sessCK := findCookie(w.Result().Cookies(), oauthPendingSessionCookieName)
		require.NotNil(t, sessCK)
		tok, err := decodeCookieValue(sessCK.Value)
		require.NoError(t, err)
		sess, err := client.PendingAuthSession.Query().Where(pendingauthsession.SessionTokenEQ(tok)).Only(ctx)
		require.NoError(t, err)
		return sess
	}

	// (a) Existing subsite 1 user is migrated to scoped key and routed to direct login (TargetUserID == sub1User.ID).
	sessSub1 := runCallback("subj-sub1")
	require.NotNil(t, sessSub1.TargetUserID)
	require.Equal(t, sub1User.ID, *sessSub1.TargetUserID)
	require.Equal(t, "oidc:subsite:1:"+issuer, sessSub1.ProviderKey)
	migratedRow, err := client.AuthIdentity.Get(ctx, sub1Identity.ID)
	require.NoError(t, err)
	require.Equal(t, "oidc:subsite:1:"+issuer, migratedRow.ProviderKey)

	// (b) Main-site user, subsite 2 user, and admin user MUST NOT be matched or migrated on subsite 1.
	for _, tc := range []struct {
		subj     string
		rowID    int64
		testName string
	}{
		{"subj-main", mainIdentity.ID, "main-site user"},
		{"subj-sub2", sub2Identity.ID, "subsite-2 user"},
		{"subj-admin", adminIdentity.ID, "admin user"},
	} {
		sess := runCallback(tc.subj)
		require.Nil(t, sess.TargetUserID, tc.testName+" must not match on subsite 1")
		row, err := client.AuthIdentity.Get(ctx, tc.rowID)
		require.NoError(t, err)
		require.Equal(t, issuer, row.ProviderKey, tc.testName+" identity must remain unscoped")
	}
}

func TestSubsiteOAuth_WeChatMigratesVerifiedLegacySubsiteBindingOnly(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	var currentUnionID, currentOpenID string
	wxUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/sns/oauth2/access_token":
			_, _ = w.Write([]byte(`{"access_token":"wx-tok","expires_in":7200,"openid":"` + currentOpenID + `","unionid":"` + currentUnionID + `","scope":"snsapi_login"}`))
		case "/sns/userinfo":
			_, _ = w.Write([]byte(`{"openid":"` + currentOpenID + `","unionid":"` + currentUnionID + `","nickname":"wx_nick"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer wxUpstream.Close()

	origTokenURL := wechatOAuthAccessTokenURL
	origUserInfoURL := wechatOAuthUserInfoURL
	wechatOAuthAccessTokenURL = wxUpstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = wxUpstream.URL + "/sns/userinfo"
	t.Cleanup(func() {
		wechatOAuthAccessTokenURL = origTokenURL
		wechatOAuthUserInfoURL = origUserInfoURL
	})

	authH, secSvc, _, _, _ := newSubsiteOAuthSecurityEnv(t, nil)
	_, err := secSvc.UpdateOAuthConfig(ctx, 1, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderWeChat: {Mode: service.SubsiteOAuthModeInheritPlatform},
	}, "127.0.0.1")
	require.NoError(t, err)
	client := authH.entClient()

	createLegacyWeChatUser := func(email, role string, subsiteID *int64, unionID, openID string) (*dbent.User, *dbent.AuthIdentity, *dbent.AuthIdentityChannel) {
		b := client.User.Create().
			SetEmail(email).
			SetUsername(strings.Split(email, "@")[0]).
			SetPasswordHash("x").
			SetRole(role).
			SetStatus(service.StatusActive)
		if subsiteID != nil {
			b = b.SetSubsiteID(*subsiteID)
		}
		u, err := b.Save(ctx)
		require.NoError(t, err)
		subjPlain, subjHash, subjPrefix := pendingSessionSubjectFields("wechat", unionID)
		idRow, err := client.AuthIdentity.Create().
			SetUserID(u.ID).
			SetProviderType("wechat").
			SetProviderKey(wechatOAuthProviderKey).
			SetNillableProviderSubject(subjPlain).
			SetNillableProviderSubjectHash(subjHash).
			SetNillableProviderSubjectPrefix(subjPrefix).
			Save(ctx)
		require.NoError(t, err)
		chCreate := client.AuthIdentityChannel.Create().
			SetIdentityID(idRow.ID).
			SetProviderType("wechat").
			SetProviderKey(wechatOAuthProviderKey).
			SetChannel("open").
			SetChannelAppID("plat-wx-open-id")
		chCreate = service.ApplyAuthChannelSubjectCreate(chCreate, "wechat", openID)
		chRow, err := chCreate.Save(ctx)
		require.NoError(t, err)
		return u, idRow, chRow
	}

	sub1ID := int64(1)
	sub2ID := int64(2)
	sub1User, sub1Identity, sub1Channel := createLegacyWeChatUser("wx-sub1@example.test", service.RoleUser, &sub1ID, "wx-union-sub1", "wx-open-sub1")
	_, mainIdentity, _ := createLegacyWeChatUser("wx-main@example.test", service.RoleUser, nil, "wx-union-main", "wx-open-main")
	_, sub2Identity, _ := createLegacyWeChatUser("wx-sub2@example.test", service.RoleUser, &sub2ID, "wx-union-sub2", "wx-open-sub2")
	_, sub1CustomUserIdentity, _ := createLegacyWeChatUser("wx-sub1-custom@example.test", service.RoleUser, &sub1ID, "wx-union-custom", "wx-open-custom")

	sub1OriginVal := buildSubsiteOriginCookieValue(1, "sub1.example.test", authH.oauthBindCookieSecret())
	runCallback := func(unionID, openID string, customTenant *service.SubsiteTenant) *dbent.PendingAuthSession {
		currentUnionID = unionID
		currentOpenID = openID
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		state := "wx-state-" + unionID
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wx-code&state="+url.QueryEscape(state), nil)
		req.AddCookie(encodedCookie(wechatOAuthStateCookieName, state))
		req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
		req.AddCookie(encodedCookie(wechatOAuthIntentCookieName, wechatOAuthIntentLogin))
		req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
		req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "wx-browser-"+unionID))
		req.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, sub1OriginVal))
		if customTenant != nil {
			req.Host = customTenant.Domain
			c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), customTenant))
		} else {
			req.Host = "main.example.test"
			c.Request = req
		}
		authH.WeChatOAuthCallback(c)
		require.Equal(t, http.StatusFound, w.Code)
		require.Equal(t, "/auth/wechat/callback", w.Header().Get("Location"))
		sessCK := findCookie(w.Result().Cookies(), oauthPendingSessionCookieName)
		require.NotNil(t, sessCK)
		tok, err := decodeCookieValue(sessCK.Value)
		require.NoError(t, err)
		sess, err := client.PendingAuthSession.Query().Where(pendingauthsession.SessionTokenEQ(tok)).Only(ctx)
		require.NoError(t, err)
		return sess
	}

	// (a) Existing subsite 1 inherit_platform user with wechat-main identity+channel is migrated to wechat:subsite:1.
	sessSub1 := runCallback("wx-union-sub1", "wx-open-sub1", nil)
	require.NotNil(t, sessSub1.TargetUserID)
	require.Equal(t, sub1User.ID, *sessSub1.TargetUserID)
	require.Equal(t, "wechat:subsite:1", sessSub1.ProviderKey)
	migratedID, err := client.AuthIdentity.Get(ctx, sub1Identity.ID)
	require.NoError(t, err)
	require.Equal(t, "wechat:subsite:1", migratedID.ProviderKey)
	migratedCh, err := client.AuthIdentityChannel.Get(ctx, sub1Channel.ID)
	require.NoError(t, err)
	require.Equal(t, "wechat:subsite:1", migratedCh.ProviderKey)

	// (b) Main-site user and subsite 2 user MUST NOT match or migrate on subsite 1.
	for _, tc := range []struct {
		unionID  string
		openID   string
		rowID    int64
		testName string
	}{
		{"wx-union-main", "wx-open-main", mainIdentity.ID, "main-site user"},
		{"wx-union-sub2", "wx-open-sub2", sub2Identity.ID, "subsite-2 user"},
	} {
		sess := runCallback(tc.unionID, tc.openID, nil)
		require.Nil(t, sess.TargetUserID, tc.testName+" must not match on subsite 1")
		row, err := client.AuthIdentity.Get(ctx, tc.rowID)
		require.NoError(t, err)
		require.Equal(t, wechatOAuthProviderKey, row.ProviderKey)
	}

	// (c) Custom WeChat subsite MUST NOT migrate wechat-main even for a subsite 1 user.
	_, err = secSvc.UpdateOAuthConfig(ctx, 1, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
		service.SubsiteOAuthProviderWeChat: {
			Mode:          service.SubsiteOAuthModeCustom,
			OpenEnabled:   true,
			OpenAppID:     "custom-wx-open-id",
			OpenAppSecret: "custom-wx-open-sec",
		},
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	sub1Tenant := &service.SubsiteTenant{
		ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub1.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	sessCustom := runCallback("wx-union-custom", "wx-open-custom", sub1Tenant)
	require.Nil(t, sessCustom.TargetUserID, "custom WeChat subsite must not migrate legacy wechat-main")
	customRow, err := client.AuthIdentity.Get(ctx, sub1CustomUserIdentity.ID)
	require.NoError(t, err)
	require.Equal(t, wechatOAuthProviderKey, customRow.ProviderKey)
}

func TestSubsiteOAuth_CompleteRegistrationRecoverableWhenTicketStoreFails(t *testing.T) {
	ctx := context.Background()
	gin.SetMode(gin.TestMode)

	subTenant := &service.SubsiteTenant{
		ID:           42,
		OwnerUserID:  10,
		Status:       service.SubsiteStatusActive,
		Domain:       "sub42.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
		SiteName:     "Sub42",
	}
	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub42.example.test": {ID: 42, SubsiteID: 42, Domain: "sub42.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
			},
		},
	}
	cfg := &config.Config{
		JWT: config.JWTConfig{Secret: "complete-reg-retry-secret-12345678", ExpireHour: 1},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, nil, nil, &rtTLSRateLimiter{allowed: true}, nil)
	ticketStore := &toggleableSubsiteTicketStore{
		err:     errors.New("redis temporarily unavailable"),
		tickets: make(map[string]*service.SubsiteOAuthTicket),
	}
	broker := service.NewSubsiteOAuthBrokerService(ticketStore, subSvc)
	rtCache := &handlerStatefulRefreshTokenCache{tokens: make(map[string]*service.RefreshTokenData)}

	authH, client := newOAuthPendingFlowTestHandlerWithDependencies(t, oauthPendingFlowTestHandlerOptions{
		invitationEnabled: false,
		refreshTokenCache: rtCache,
	})
	t.Cleanup(func() { _ = client.Close() })
	authH.cfg = cfg
	authH.SetSubsiteServices(subSvc, broker)

	subCookieVal := buildSubsiteOriginCookieValue(subTenant.ID, subTenant.Domain, authH.oauthBindCookieSecret())
	wSetup := httptest.NewRecorder()
	cSetup, _ := gin.CreateTestContext(wSetup)
	reqSetup := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/oidc/callback", nil)
	reqSetup.Host = "main.example.test"
	reqSetup.AddCookie(encodedCookie(oauthSubsiteOriginCookieName, subCookieVal))
	cSetup.Request = reqSetup

	synthEmail := oidcSyntheticEmailFromIdentityKey(oidcIdentityKey("oidc:subsite:42:https://idp.example.test", "sub42-reg-retry"))
	require.NoError(t, authH.createOAuthPendingSession(cSetup, oauthPendingSessionPayload{
		Intent:            oauthIntentLogin,
		Identity:          service.PendingAuthIdentityKey{ProviderType: "oidc", ProviderKey: "oidc:subsite:42:https://idp.example.test", ProviderSubject: "sub42-reg-retry"},
		ResolvedEmail:     synthEmail,
		RedirectTo:        "/dashboard",
		BrowserSessionKey: "browser-key-retry-42",
		UpstreamIdentityClaims: map[string]any{
			"username": "sub42_retry_user",
			"email":    synthEmail,
		},
		CompletionResponse: map[string]any{
			"error": "invitation_required",
		},
	}))
	sessCK := findCookie(wSetup.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessCK)

	// Attempt 1: registration commits, IssueTicket fails -> 503, no bearer tokens, cookies preserved, session unconsumed.
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/oidc/complete-registration",
		bytes.NewBufferString(`{"invitation_code":"inv-retry-42"}`))
	req1.Host = "main.example.test"
	req1.Header.Set("Content-Type", "application/json")
	req1.AddCookie(sessCK)
	req1.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-retry-42"))
	c1.Request = req1
	authH.CompleteOIDCOAuthRegistration(c1)
	require.Equal(t, http.StatusServiceUnavailable, w1.Code, w1.Body.String())
	require.NotContains(t, w1.Body.String(), `"access_token"`)
	require.NotContains(t, w1.Body.String(), `"refresh_token"`)
	require.Empty(t, rtCache.tokens)
	require.Nil(t, findCookie(w1.Result().Cookies(), oauthPendingSessionCookieName), "pending session cookie must NOT be cleared on 503")
	require.Nil(t, findCookie(w1.Result().Cookies(), oauthPendingBrowserCookieName), "pending browser cookie must NOT be cleared on 503")

	tok, err := decodeCookieValue(sessCK.Value)
	require.NoError(t, err)
	sessAfterFail, err := client.PendingAuthSession.Query().Where(pendingauthsession.SessionTokenEQ(tok)).Only(ctx)
	require.NoError(t, err)
	require.Nil(t, sessAfterFail.ConsumedAt, "session must remain unconsumed while handoff ticket failed")

	// Attempt 2: ticket store recovers -> retry succeeds with 200 + subsite_ticket, consumes session, clears cookies, 1 user total.
	ticketStore.err = nil
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/oidc/complete-registration",
		bytes.NewBufferString(`{"invitation_code":"inv-retry-42"}`))
	req2.Host = "main.example.test"
	req2.Header.Set("Content-Type", "application/json")
	req2.AddCookie(sessCK)
	req2.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-retry-42"))
	c2.Request = req2
	authH.CompleteOIDCOAuthRegistration(c2)
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())

	var okBody map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &okBody))
	require.NotEmpty(t, okBody["subsite_ticket"])
	require.NotEmpty(t, okBody["subsite_handoff_url"])
	require.NotContains(t, okBody, "access_token")
	require.NotContains(t, okBody, "refresh_token")

	clearedSessCK := findCookie(w2.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, clearedSessCK)
	require.Equal(t, -1, clearedSessCK.MaxAge)
	clearedBrowsCK := findCookie(w2.Result().Cookies(), oauthPendingBrowserCookieName)
	require.NotNil(t, clearedBrowsCK)
	require.Equal(t, -1, clearedBrowsCK.MaxAge)

	sessAfterOK, err := client.PendingAuthSession.Query().Where(pendingauthsession.SessionTokenEQ(tok)).Only(ctx)
	require.NoError(t, err)
	require.NotNil(t, sessAfterOK.ConsumedAt)

	userCount, err := client.User.Query().Where(dbuser.EmailEQ(synthEmail)).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, userCount, "retry must not duplicate user creation")

	// Attempt 3: replay after consumption MUST be rejected.
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/oidc/complete-registration",
		bytes.NewBufferString(`{"invitation_code":"inv-retry-42"}`))
	req3.Host = "main.example.test"
	req3.Header.Set("Content-Type", "application/json")
	req3.AddCookie(sessCK)
	req3.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-key-retry-42"))
	c3.Request = req3
	authH.CompleteOIDCOAuthRegistration(c3)
	require.Equal(t, http.StatusUnauthorized, w3.Code, w3.Body.String())
}
