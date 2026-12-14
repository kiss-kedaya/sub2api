//go:build unit

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newSubsiteEmailVerifyOAuthTestEnv(
	t *testing.T,
	mainEmailVerifyEnabled bool,
	mainBackendModeEnabled bool,
	subsiteEmailVerifyEnabled bool,
	subsiteSMTPDisabled bool,
	linuxDoCfg config.LinuxDoConnectConfig,
) (*AuthHandler, *dbent.Client, *service.SubsiteTenant) {
	t.Helper()
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	db, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsureAuthIdentitySQLiteTables(context.Background(), db))
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS user_provider_default_grants (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	provider_type TEXT NOT NULL,
	grant_reason TEXT NOT NULL DEFAULT 'first_bind',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(user_id, provider_type, grant_reason)
)`)
	require.NoError(t, err)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS user_avatars (
	user_id INTEGER PRIMARY KEY,
	storage_provider TEXT NOT NULL,
	storage_key TEXT NOT NULL DEFAULT '',
	url TEXT NOT NULL,
	content_type TEXT NOT NULL DEFAULT '',
	byte_size INTEGER NOT NULL DEFAULT 0,
	sha256 TEXT NOT NULL DEFAULT '',
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
)`)
	require.NoError(t, err)
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS redeem_codes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	code TEXT NULL UNIQUE,
	code_hash TEXT NULL UNIQUE,
	code_prefix TEXT NULL,
	type TEXT NOT NULL DEFAULT 'balance',
	value REAL NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'unused',
	used_by INTEGER NULL,
	used_at TIMESTAMP NULL,
	notes TEXT NULL,
	source_ref TEXT NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	expires_at TIMESTAMP NULL,
	group_id INTEGER NULL,
	validity_days INTEGER NOT NULL DEFAULT 30,
	subsite_id INTEGER NULL
)`)
	require.NoError(t, err)

	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "subsite-email-verify-test-secret",
			ExpireHour:               1,
			AccessTokenExpireMinutes: 60,
			RefreshTokenExpireDays:   7,
		},
		Default: config.DefaultConfig{
			UserBalance:     0,
			UserConcurrency: 1,
		},
		LinuxDo: linuxDoCfg,
	}

	settingsMap := map[string]string{
		service.SettingKeyRegistrationEnabled:    "true",
		service.SettingKeyEmailVerifyEnabled:     boolSettingValue(mainEmailVerifyEnabled),
		service.SettingKeyBackendModeEnabled:     boolSettingValue(mainBackendModeEnabled),
		service.SettingKeyLinuxDoConnectEnabled:  "true",
		service.SettingKeyLinuxDoConnectClientID: "ld-client-id",
	}
	settingSvc := service.NewSettingService(&handlerSubsiteSettingRepo{values: settingsMap}, cfg)

	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				1: {ID: 1, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "SubOne"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub1.example.test": {ID: 1, SubsiteID: 1, Domain: "sub1.example.test", Status: service.SubsiteDomainStatusActive},
			},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, cfg, settingSvc, nil, nil, nil)
	secRepo := newHandlerStubSubsiteSecurityRepo()
	secRepo.configs[1] = &service.SubsiteSecurityConfig{
		SubsiteID:          1,
		EmailVerifyEnabled: subsiteEmailVerifyEnabled,
		AdminDisabledSMTP:  subsiteSMTPDisabled,
		OAuthConfigs: map[string]service.SubsiteOAuthProviderConfig{
			service.SubsiteOAuthProviderLinuxDo: {Mode: service.SubsiteOAuthModeInheritPlatform},
		},
	}
	secSvc := service.NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	settingSvc.SetSubsiteSecurityReader(secSvc)
	broker := service.NewSubsiteOAuthBrokerService(&stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}, subSvc)

	userRepo := &oauthPendingFlowUserRepo{client: client}
	redeemRepo := &oauthPendingFlowRedeemCodeRepo{client: client}
	authSvc := service.NewAuthService(
		client,
		userRepo,
		redeemRepo,
		&oauthPendingFlowRefreshTokenCacheStub{},
		cfg,
		settingSvc,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	totpSvc := service.NewTotpService(userRepo, oauthPendingFlowTotpEncryptorStub{}, &oauthPendingFlowTotpCacheStub{}, settingSvc, nil, nil)
	authSvc.SetLoginTwoFactorPolicy(totpSvc)

	h := &AuthHandler{
		authService: authSvc,
		userService: userSvc,
		settingSvc:  settingSvc,
		totpService: totpSvc,
		cfg:         cfg,
	}
	h.SetSubsiteServices(subSvc, broker)

	tenant := &service.SubsiteTenant{
		ID:           1,
		OwnerUserID:  10,
		Status:       service.SubsiteStatusActive,
		Domain:       "sub1.example.test",
		DomainStatus: service.SubsiteDomainStatusActive,
	}
	return h, client, tenant
}

func TestLinuxDoOAuthCallbackUsesSubsiteEmailVerifyPolicyOnCrossOriginBroker(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ld-token","token_type":"Bearer"}`))
		case "/api/user":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":9001,"username":"subuser","name":"Sub User","avatar_url":""}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	linuxDoCfg := config.LinuxDoConnectConfig{
		Enabled:             true,
		ClientID:            "ld-client-id",
		ClientSecret:        "ld-client-secret",
		AuthorizeURL:        "https://connect.linux.do/oauth2/authorize",
		TokenURL:            upstream.URL + "/oauth2/token",
		UserInfoURL:         upstream.URL + "/api/user",
		RedirectURL:         "https://main.example.test/api/v1/auth/oauth/linuxdo/callback",
		FrontendRedirectURL: "/auth/linuxdo/callback",
		TokenAuthMethod:     "client_secret_post",
	}

	buildCallbackReq := func(t *testing.T, h *AuthHandler, tenant *service.SubsiteTenant) (*httptest.ResponseRecorder, *gin.Context) {
		t.Helper()
		// Capture signed cross-origin subsite cookie via main-site broker /start?subsite_domain=sub1.example.test.
		startRec := httptest.NewRecorder()
		startCtx, _ := gin.CreateTestContext(startRec)
		startReq := httptest.NewRequest(http.MethodGet, "https://main.example.test/api/v1/auth/oauth/linuxdo/start?subsite_domain="+tenant.Domain, nil)
		startReq.Host = "main.example.test"
		startCtx.Request = startReq
		require.True(t, h.captureOAuthSubsiteOriginForProvider(startCtx, "linuxdo", false))
		subsiteCookie := findCookie(startRec.Result().Cookies(), oauthSubsiteOriginCookieName)
		require.NotNil(t, subsiteCookie)

		// Callback arrives on main-site broker host (SubsiteTenantFromContext(c.Request.Context()) == nil).
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodGet, "https://main.example.test/api/v1/auth/oauth/linuxdo/callback?code=abc&state=st-1", nil)
		req.Host = "main.example.test"
		req.AddCookie(encodedCookie(linuxDoOAuthStateCookieName, "st-1"))
		req.AddCookie(encodedCookie(linuxDoOAuthVerifierCookie, "verifier-1"))
		req.AddCookie(encodedCookie(linuxDoOAuthRedirectCookie, "/dashboard"))
		req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-ld-1"))
		req.AddCookie(subsiteCookie)
		c.Request = req
		return rec, c
	}

	t.Run("subsite email verify ON with main site OFF MUST enforce choice gate (no bypass)", func(t *testing.T) {
		h, client, tenant := newSubsiteEmailVerifyOAuthTestEnv(t, false, false, true, false, linuxDoCfg)
		rec, c := buildCallbackReq(t, h, tenant)

		h.LinuxDoOAuthCallback(c)
		require.Equal(t, http.StatusFound, rec.Code)

		// Must NOT bypass email verification and auto-create a synthetic user!
		userCount, err := service.CountUsersSQL(context.Background(), client)
		require.NoError(t, err)
		require.Zero(t, userCount, "subsite with EmailVerifyEnabled=true must not auto-register synthetic LinuxDo user")

		sessionCookie := findCookie(rec.Result().Cookies(), oauthPendingSessionCookieName)
		require.NotNil(t, sessionCookie)
		session, err := service.GetPendingAuthSessionByToken(context.Background(), client, decodeCookieValueForTest(t, sessionCookie.Value))
		require.NoError(t, err)
		completion := handlerMustType[map[string]any](t, session.LocalFlowState[oauthCompletionResponseKey])
		require.Equal(t, "create_account_required", completion["step"])
		require.Equal(t, "email_verification_required", completion["choice_reason"])
	})

	t.Run("subsite email verify OFF with main site ON MUST NOT lock out subsite registration", func(t *testing.T) {
		h, client, tenant := newSubsiteEmailVerifyOAuthTestEnv(t, true, false, false, true, linuxDoCfg)
		rec, c := buildCallbackReq(t, h, tenant)

		h.LinuxDoOAuthCallback(c)
		require.Equal(t, http.StatusFound, rec.Code)

		// Must evaluate subsite policy (false), allowing direct registration without main-site lockout.
		userCount, err := service.CountUsersSQL(context.Background(), client)
		require.NoError(t, err)
		require.Equal(t, 1, userCount, "subsite with EmailVerifyEnabled=false must not be locked out by main-site email_verify_enabled=true")
	})
}

func TestCompleteLegacyPendingOAuthRegistrationUsesSubsiteContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	seedLegacySubsiteSession := func(t *testing.T, client *dbent.Client, token string) *service.PendingAuthSession {
		t.Helper()
		session, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
			SessionToken:      token,
			Intent:            oauthIntentLogin,
			ProviderType:      "linuxdo",
			ProviderKey:       "linuxdo:subsite:1",
			ProviderSubject:   testStrPtr("9002"),
			ResolvedEmail:     "linuxdo-9002@linuxdo-connect.invalid",
			BrowserSessionKey: "browser-legacy-1",
			RedirectTo:        "/dashboard",
			UpstreamIdentityClaims: map[string]any{
				"username": "legacy_sub_user",
			},
			LocalFlowState: map[string]any{
				oauthCompletionResponseKey: map[string]any{"redirect": "/dashboard"},
				oauthSubsiteIDStateKey:     "1",
				oauthSubsiteDomainStateKey: "sub1.example.test",
			},
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		})
		require.NoError(t, err)
		return session
	}

	callComplete := func(h *AuthHandler, token string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "https://main.example.test/api/v1/auth/oauth/linuxdo/complete-registration", bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
		req.Host = "main.example.test"
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(encodedCookie(oauthPendingSessionCookieName, token))
		req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-legacy-1"))
		c.Request = req
		h.CompleteLinuxDoOAuthRegistration(c)
		return rec
	}

	t.Run("subsite email verify ON with main site OFF returns email_verification_required pending session", func(t *testing.T) {
		h, client, _ := newSubsiteEmailVerifyOAuthTestEnv(t, false, false, true, false, config.LinuxDoConnectConfig{})
		session := seedLegacySubsiteSession(t, client, "legacy-sub-verify-on")

		rec := callComplete(h, session.SessionToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		body := decodeJSONBody(t, rec)
		require.Equal(t, "pending_session", body["auth_result"])
		require.Equal(t, oauthPendingChoiceStep, body["step"])
		require.Equal(t, "email_verification_required", body["choice_reason"])

		userCount, err := service.CountUsersSQL(ctx, client)
		require.NoError(t, err)
		require.Zero(t, userCount)
	})

	t.Run("subsite email verify OFF with main site ON completes registration via subsite regCtx", func(t *testing.T) {
		h, client, _ := newSubsiteEmailVerifyOAuthTestEnv(t, true, false, false, true, config.LinuxDoConnectConfig{})
		session := seedLegacySubsiteSession(t, client, "legacy-sub-verify-off")

		rec := callComplete(h, session.SessionToken)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		body := decodeJSONBody(t, rec)
		require.NotEqual(t, oauthPendingChoiceStep, body["step"], "main-site email_verify_enabled=true must not lock out subsite")

		userCount, err := service.CountUsersSQL(ctx, client)
		require.NoError(t, err)
		require.Equal(t, 1, userCount)
	})

	t.Run("subsite email verify OFF with backend mode ON skips main email verify gate and enforces backend mode via regCtx", func(t *testing.T) {
		h, client, _ := newSubsiteEmailVerifyOAuthTestEnv(t, true, true, false, true, config.LinuxDoConnectConfig{})
		session := seedLegacySubsiteSession(t, client, "legacy-sub-backend-mode")

		rec := callComplete(h, session.SessionToken)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		body := decodeJSONBody(t, rec)
		require.Equal(t, "BACKEND_MODE_ADMIN_ONLY", body["reason"])
	})
}
