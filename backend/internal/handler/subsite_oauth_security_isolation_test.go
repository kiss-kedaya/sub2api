//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/authidentity"
	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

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

	// 1. Subsite active + mismatched ?subsite_domain -> 400 SUBSITE_DOMAIN_INVALID
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/start?subsite_domain=sub2.example.test", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), sub1Tenant))
	require.False(t, authH.captureOAuthSubsiteOriginForProvider(c, "github", true))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_DOMAIN_INVALID")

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
			require.Contains(t, w.Header().Get("Location"), "error=subsite_domain_mismatch")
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
			require.Contains(t, w.Header().Get("Location"), "error=subsite_domain_mismatch")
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
	// 1. Private IP blocked when AllowPrivate=false
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(false))
	privSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer privSrv.Close()

	noRedir := service.NewOAuthNoRedirectOutboundHTTPClient(5 * time.Second)
	_, err := noRedir.Get(privSrv.URL)
	require.Error(t, err)
	require.Contains(t, err.Error(), "not allowed")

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

	// Platform WeChat Pay JSAPI still works using platform MP config even under sub1Tenant!
	wPay := httptest.NewRecorder()
	cPay, _ := gin.CreateTestContext(wPay)
	reqPay := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/start?payment_type=wxpay&redirect=/purchase", nil)
	cPay.Request = reqPay.WithContext(service.WithSubsiteTenant(reqPay.Context(), sub1Tenant))
	authH.WeChatPaymentOAuthStart(cPay)
	require.Equal(t, http.StatusFound, wPay.Code)
	require.Contains(t, wPay.Header().Get("Location"), "https://main.example.test/api/v1/auth/oauth/wechat/payment/start")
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

	// 1. AuthHandler.Login on active subsite
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		bytes.NewBufferString(`{"email":"admin@example.test","password":"AdminPass123!"}`)))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.Login(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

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
	require.Contains(t, w.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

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
	require.Contains(t, w.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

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
	require.Contains(t, w.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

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
	require.Contains(t, w.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

	// 5. PasskeyHandler.FinishLogin on active subsite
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
	require.Contains(t, w.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

	// 6. AuthHandler.IssueSubsiteOAuthTicket rejects admin user
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/subsite/oauth-ticket",
		bytes.NewBufferString(`{"subsite_domain":"sub1.example.test","provider":"github"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: adminUser.ID})
	authHandler.IssueSubsiteOAuthTicket(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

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
	require.Contains(t, w.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

	// 8. AuthHandler.OAuthCodeExchange on active subsite rejects admin user
	oauthCode, err := authSvc.CreateOAuthLoginCode(ctx, adminUser.ID, "github", "/dashboard")
	require.NoError(t, err)
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = withSub1(httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/exchange",
		bytes.NewBufferString(`{"code":"`+oauthCode+`"}`)))
	c.Request.Header.Set("Content-Type", "application/json")
	authHandler.OAuthCodeExchange(c)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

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
	require.Contains(t, wEx.Body.String(), "ADMIN_SUBSITE_LOGIN_FORBIDDEN")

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
	require.Equal(t, "ADMIN_SUBSITE_LOGIN_FORBIDDEN", frag.Get("error"))
}
