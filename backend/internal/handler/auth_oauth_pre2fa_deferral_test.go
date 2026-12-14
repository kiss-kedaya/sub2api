//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

type stubDingTalkAttrDefRepo struct {
	defs map[string]*service.UserAttributeDefinition
}

func (r *stubDingTalkAttrDefRepo) Create(context.Context, *service.UserAttributeDefinition) error {
	return nil
}
func (r *stubDingTalkAttrDefRepo) GetByID(_ context.Context, id int64) (*service.UserAttributeDefinition, error) {
	for _, d := range r.defs {
		if d.ID == id {
			cp := *d
			return &cp, nil
		}
	}
	return nil, service.ErrAttributeDefinitionNotFound
}
func (r *stubDingTalkAttrDefRepo) GetByKey(_ context.Context, key string) (*service.UserAttributeDefinition, error) {
	d, ok := r.defs[key]
	if !ok {
		return nil, service.ErrAttributeDefinitionNotFound
	}
	cp := *d
	return &cp, nil
}
func (r *stubDingTalkAttrDefRepo) Update(context.Context, *service.UserAttributeDefinition) error {
	return nil
}
func (r *stubDingTalkAttrDefRepo) Delete(context.Context, int64) error { return nil }
func (r *stubDingTalkAttrDefRepo) List(context.Context, bool) ([]service.UserAttributeDefinition, error) {
	out := make([]service.UserAttributeDefinition, 0, len(r.defs))
	for _, d := range r.defs {
		out = append(out, *d)
	}
	return out, nil
}
func (r *stubDingTalkAttrDefRepo) UpdateDisplayOrders(context.Context, map[int64]int) error {
	return nil
}
func (r *stubDingTalkAttrDefRepo) ExistsByKey(_ context.Context, key string) (bool, error) {
	_, ok := r.defs[key]
	return ok, nil
}

type recordingDingTalkAttrValueRepo struct {
	mu              sync.Mutex
	upserts         map[int64]map[int64]string
	calls           int
	lastTenantSubID int64
}

func (r *recordingDingTalkAttrValueRepo) GetByUserID(context.Context, int64) ([]service.UserAttributeValue, error) {
	return nil, nil
}
func (r *recordingDingTalkAttrValueRepo) GetByUserIDs(context.Context, []int64) ([]service.UserAttributeValue, error) {
	return nil, nil
}
func (r *recordingDingTalkAttrValueRepo) UpsertBatch(ctx context.Context, userID int64, values []service.UpdateUserAttributeInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil {
		r.lastTenantSubID = tenant.ID
	}
	if r.upserts == nil {
		r.upserts = make(map[int64]map[int64]string)
	}
	if r.upserts[userID] == nil {
		r.upserts[userID] = make(map[int64]string)
	}
	for _, v := range values {
		r.upserts[userID][v.AttributeID] = v.Value
	}
	r.calls++
	return nil
}
func (r *recordingDingTalkAttrValueRepo) DeleteByAttributeID(context.Context, int64) error {
	return nil
}
func (r *recordingDingTalkAttrValueRepo) DeleteByUserID(context.Context, int64) error { return nil }

func (r *recordingDingTalkAttrValueRepo) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *recordingDingTalkAttrValueRepo) tenantSubsiteID() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastTenantSubID
}

func (r *recordingDingTalkAttrValueRepo) value(userID, attrID int64) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.upserts == nil || r.upserts[userID] == nil {
		return ""
	}
	return r.upserts[userID][attrID]
}

func TestWeChatOAuthExistingIdentityDefersDBRepairUntilAfter2FA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	originalAccessTokenURL := wechatOAuthAccessTokenURL
	originalUserInfoURL := wechatOAuthUserInfoURL
	t.Cleanup(func() {
		wechatOAuthAccessTokenURL = originalAccessTokenURL
		wechatOAuthUserInfoURL = originalUserInfoURL
	})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/sns/oauth2/access_token"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"wx-tok","openid":"wx-openid-2fa","unionid":"wx-union-2fa","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"wx-openid-2fa","unionid":"wx-union-2fa","nickname":"WeChat 2FA","headimgurl":"https://cdn.example/wx-2fa.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	totpCache := &track1StatefulTotpCache{}
	settings := wechatOAuthTestSettings("open", "wx-open-app", "wx-open-secret", "/auth/wechat/callback")
	settings[service.SettingKeyTotpEnabled] = "true"
	settings[service.SettingKeyAuthSourceDefaultWeChatBalance] = "50"
	settings[service.SettingKeyAuthSourceDefaultWeChatGrantOnFirstBind] = "true"

	handler, client := newOAuthPendingFlowTestHandlerWithDependencies(t, oauthPendingFlowTestHandlerOptions{
		settingValues: settings,
		totpCache:     totpCache,
		totpEncryptor: oauthPendingFlowTotpEncryptorStub{},
	})
	t.Cleanup(func() { _ = client.Close() })

	ctx := context.Background()
	totpSecret := "JBSWY3DPEHPK3PXP"
	user, err := service.CreateUserSQL(ctx, client, &service.User{
		Email:               "wechat-2fa-legacy@example.com",
		Username:            "wx-2fa-user",
		PasswordHash:        "hash",
		Role:                service.RoleUser,
		Status:              service.StatusActive,
		Balance:             5.0,
		TotpEnabled:         true,
		TotpSecretEncrypted: service.UserPtr(totpSecret),
		TotpEnabledAt:       service.UserPtr(time.Now().UTC().Add(-time.Hour)),
	})
	require.NoError(t, err)

	legacyIdentity, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          user.ID,
		ProviderType:    "wechat",
		ProviderKey:     wechatOAuthProviderKey,
		ProviderSubject: testStrPtr("wx-openid-2fa"),
		Metadata:        map[string]any{"openid": "wx-openid-2fa"},
	})
	require.NoError(t, err)

	// Step 1: OAuth callback must NOT repair legacy identity or insert auth_identity_channels before 2FA.
	cbRec := httptest.NewRecorder()
	cbCtx, _ := gin.CreateTestContext(cbRec)
	cbReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=code-1&state=st-wx-2fa", nil)
	cbReq.Host = "api.example.com"
	cbReq.AddCookie(encodedCookie(wechatOAuthStateCookieName, "st-wx-2fa"))
	cbReq.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	cbReq.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	cbReq.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-wx-2fa"))
	cbCtx.Request = cbReq
	handler.WeChatOAuthCallback(cbCtx)
	require.Equal(t, http.StatusFound, cbRec.Code)

	sessionCookie := findCookie(cbRec.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessionCookie)

	_, err = service.GetAuthIdentityByProviderSubject(ctx, client, "wechat", wechatOAuthProviderKey, service.AuthSubjectMatch{Plaintext: "wx-union-2fa"})
	require.Error(t, err, "WeChat callback must NOT mutate legacy identity before 2FA")
	chCount, err := testCountAuthIdentityChannelsWhere(ctx, client, "provider_type = $1", "wechat")
	require.NoError(t, err)
	require.Zero(t, chCount, "WeChat callback must NOT create auth_identity_channels before 2FA")

	// Step 2: /oauth/pending/exchange triggers 2FA challenge and STILL must NOT mutate DB or consume session.
	exRec := httptest.NewRecorder()
	exCtx, _ := gin.CreateTestContext(exRec)
	exReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	exReq.AddCookie(sessionCookie)
	exReq.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-wx-2fa"))
	exCtx.Request = exReq
	handler.ExchangePendingOAuthCompletion(exCtx)

	require.Equal(t, http.StatusOK, exRec.Code, exRec.Body.String())
	exData := decodeJSONResponseData(t, exRec)
	require.Equal(t, true, exData["requires_2fa"])
	tempToken, _ := exData["temp_token"].(string)
	require.NotEmpty(t, tempToken)

	_, err = service.GetAuthIdentityByProviderSubject(ctx, client, "wechat", wechatOAuthProviderKey, service.AuthSubjectMatch{Plaintext: "wx-union-2fa"})
	require.Error(t, err, "pending/exchange 2FA challenge must NOT repair WeChat identity before 2FA passes")
	chCount, err = testCountAuthIdentityChannelsWhere(ctx, client, "provider_type = $1", "wechat")
	require.NoError(t, err)
	require.Zero(t, chCount)

	// Step 3: Completing TOTP 2FA repairs the legacy WeChat identity and creates the channel row,
	// without re-applying first-bind balance grants for an existing returning identity.
	code, err := totp.GenerateCode(totpSecret, time.Now().UTC())
	require.NoError(t, err)
	login2FABody, err := json.Marshal(map[string]any{
		"temp_token": tempToken,
		"totp_code":  code,
	})
	require.NoError(t, err)

	finRec := httptest.NewRecorder()
	finCtx, _ := gin.CreateTestContext(finRec)
	finReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa", bytes.NewReader(login2FABody))
	finReq.Header.Set("Content-Type", "application/json")
	finCtx.Request = finReq
	handler.Login2FA(finCtx)

	require.Equal(t, http.StatusOK, finRec.Code, finRec.Body.String())
	finData := decodeJSONResponseData(t, finRec)
	require.NotEmpty(t, finData["access_token"])

	repaired, err := service.GetAuthIdentityByProviderSubject(ctx, client, "wechat", wechatOAuthProviderKey, service.AuthSubjectMatch{Plaintext: "wx-union-2fa"})
	require.NoError(t, err)
	require.Equal(t, legacyIdentity.ID, repaired.ID)
	require.Equal(t, user.ID, repaired.UserID)

	channel, err := service.GetAuthIdentityChannelBySubject(ctx, client, "wechat", wechatOAuthProviderKey, "open", "wx-open-app", service.AuthSubjectMatch{Plaintext: "wx-openid-2fa"})
	require.NoError(t, err)
	require.Equal(t, repaired.ID, channel.IdentityID)

	reloadedUser, err := service.GetUserByIDSQL(ctx, client, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 5.0, reloadedUser.Balance, 0.0001, "existing WeChat login post-2FA repair must NOT re-grant first-bind balance")
}

func TestDingTalkOAuthExistingIdentityDefersSyncUntilAfter2FAAndSanitizesRedirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.0/oauth2/userAccessToken":
			_, _ = w.Write([]byte(`{"accessToken":"dt-user-tok","corpId":"ding-corp-1"}`))
		case "/v1.0/contact/users/me":
			_, _ = w.Write([]byte(`{"unionId":"dt-union-2fa","nick":"CorpNick"}`))
		case "/v1.0/oauth2/accessToken":
			_, _ = w.Write([]byte(`{"accessToken":"dt-app-tok","expireIn":7200}`))
		case "/gettoken":
			_, _ = w.Write([]byte(`{"errcode":0,"access_token":"dt-app-tok","expires_in":7200}`))
		case "/topapi/user/getbyunionid":
			_, _ = w.Write([]byte(`{"errcode":0,"result":{"userid":"dt-staff-1"}}`))
		case "/topapi/v2/user/get":
			_, _ = w.Write([]byte(`{"errcode":0,"result":{"userid":"dt-staff-1","name":"Alice Corp","email":"alice@corp.test","dept_id_list":[1]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	runScenario := func(t *testing.T, enable2FA bool) {
		t.Helper()
		totpCache := &track1StatefulTotpCache{}
		attrDefRepo := &stubDingTalkAttrDefRepo{
			defs: map[string]*service.UserAttributeDefinition{
				"dingtalk_name":  {ID: 101, Key: "dingtalk_name", Name: "DingTalk Name", Enabled: true},
				"dingtalk_email": {ID: 102, Key: "dingtalk_email", Name: "DingTalk Email", Enabled: true},
			},
		}
		attrValRepo := &recordingDingTalkAttrValueRepo{}
		attrSvc := service.NewUserAttributeService(attrDefRepo, attrValRepo)

		handler, client := newOAuthPendingFlowTestHandlerWithDependencies(t, oauthPendingFlowTestHandlerOptions{
			settingValues: map[string]string{
				service.SettingKeyTotpEnabled:                               "true",
				service.SettingKeyDingTalkConnectEnabled:                    "true",
				service.SettingKeyDingTalkConnectClientID:                   "dt-client-id",
				service.SettingKeyDingTalkConnectClientSecret:               "dt-client-secret",
				service.SettingKeyDingTalkConnectCorpRestrictionPolicy:      "internal_only",
				service.SettingKeyDingTalkConnectInternalCorpID:             "ding-corp-1",
				service.SettingKeyDingTalkConnectSyncDisplayName:            "true",
				service.SettingKeyDingTalkConnectSyncCorpEmail:              "true",
				service.SettingKeyDingTalkConnectSyncDept:                   "false",
				service.SettingKeyAuthSourceDefaultDingTalkBalance:          "80",
				service.SettingKeyAuthSourceDefaultDingTalkGrantOnFirstBind: "true",
			},
			totpCache:     totpCache,
			totpEncryptor: oauthPendingFlowTotpEncryptorStub{},
		})
		t.Cleanup(func() { _ = client.Close() })
		handler.userAttributeService = attrSvc
		handler.cfg = &config.Config{
			JWT: config.JWTConfig{Secret: "test-secret", ExpireHour: 1, AccessTokenExpireMinutes: 60, RefreshTokenExpireDays: 7},
			DingTalk: config.DingTalkConnectConfig{
				Enabled:                true,
				ClientID:               "dt-client-id",
				ClientSecret:           "dt-client-secret",
				DingTalkAppKind:        "internal_app",
				AppType:                "internal",
				CorpRestrictionPolicy:  "internal_only",
				InternalCorpID:         "ding-corp-1",
				SyncDisplayName:        true,
				SyncCorpEmail:          true,
				SyncDisplayNameAttrKey: "dingtalk_name",
				SyncCorpEmailAttrKey:   "dingtalk_email",
				AuthorizeURL:           "https://login.dingtalk.com/oauth2/auth",
				TokenURL:               upstream.URL + "/v1.0/oauth2/userAccessToken",
				UserInfoURL:            upstream.URL + "/v1.0/contact/users/me",
				RedirectURL:            "https://api.example.com/api/v1/auth/oauth/dingtalk/callback",
				FrontendRedirectURL:    "/auth/dingtalk/callback",
			},
		}
		// Override settingSvc with a stub that supplies custom TokenURL/UserInfoURL from cfg.
		handler.settingSvc = service.NewSettingService(&oauthPendingFlowSettingRepoStub{
			values: map[string]string{
				service.SettingKeyTotpEnabled:                               "true",
				service.SettingKeyDingTalkConnectEnabled:                    "true",
				service.SettingKeyDingTalkConnectClientID:                   "dt-client-id",
				service.SettingKeyDingTalkConnectClientSecret:               "dt-client-secret",
				service.SettingKeyDingTalkConnectCorpRestrictionPolicy:      "internal_only",
				service.SettingKeyDingTalkConnectInternalCorpID:             "ding-corp-1",
				service.SettingKeyDingTalkConnectSyncDisplayName:            "true",
				service.SettingKeyDingTalkConnectSyncCorpEmail:              "true",
				service.SettingKeyDingTalkConnectSyncDept:                   "false",
				service.SettingKeyAuthSourceDefaultDingTalkBalance:          "80",
				service.SettingKeyAuthSourceDefaultDingTalkGrantOnFirstBind: "true",
			},
		}, handler.cfg)
		handler.totpService = service.NewTotpService(
			&oauthPendingFlowUserRepo{client: client},
			oauthPendingFlowTotpEncryptorStub{},
			totpCache,
			handler.settingSvc,
			nil,
			nil,
		)

		ctx := context.Background()
		totpSecret := "JBSWY3DPEHPK3PXP"
		userIn := &service.User{
			Email:        "dt-user@corp.test",
			Username:     "dt-existing",
			PasswordHash: "hash",
			Role:         service.RoleUser,
			Status:       service.StatusActive,
			Balance:      7.0,
		}
		if enable2FA {
			userIn.TotpEnabled = true
			userIn.TotpSecretEncrypted = service.UserPtr(totpSecret)
			userIn.TotpEnabledAt = service.UserPtr(time.Now().UTC().Add(-time.Hour))
		}
		user, err := service.CreateUserSQL(ctx, client, userIn)
		require.NoError(t, err)

		_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
			UserID:          user.ID,
			ProviderType:    "dingtalk",
			ProviderKey:     "dingtalk",
			ProviderSubject: testStrPtr("dt-union-2fa"),
		})
		require.NoError(t, err)

		// Step 1: Callback with malicious raw redirect cookie -> must sanitize redirect AND NOT sync attributes.
		cbRec := httptest.NewRecorder()
		cbCtx, _ := gin.CreateTestContext(cbRec)
		cbReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/dingtalk/callback?code=dt-code&state=st-dt-1", nil)
		cbReq.Host = "api.example.com"
		cbReq.AddCookie(encodedCookie(dingTalkOAuthStateCookieName, "st-dt-1"))
		cbReq.AddCookie(encodedCookie(dingTalkOAuthRedirectCookie, "https://evil.example/phish"))
		cbReq.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-dt-1"))
		cbCtx.Request = cbReq
		handler.DingTalkOAuthCallback(cbCtx)

		require.Equal(t, http.StatusFound, cbRec.Code)
		sessionCookie := findCookie(cbRec.Result().Cookies(), oauthPendingSessionCookieName)
		require.NotNil(t, sessionCookie)

		pendingSession, err := service.GetPendingAuthSessionByToken(ctx, client, decodeCookieValueForTest(t, sessionCookie.Value))
		require.NoError(t, err)
		require.Equal(t, dingTalkOAuthDefaultRedirectTo, pendingSession.RedirectTo, "malicious DingTalk redirect cookie must be sanitized to default")

		// Give any accidental async goroutine a moment and verify ZERO attribute sync writes happened.
		time.Sleep(40 * time.Millisecond)
		require.Zero(t, attrValRepo.callCount(), "DingTalk callback must NOT run attribute sync before exchange/2FA")

		// Step 2: Exchange pending session.
		exRec := httptest.NewRecorder()
		exCtx, _ := gin.CreateTestContext(exRec)
		exReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
		exReq.AddCookie(sessionCookie)
		exReq.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-dt-1"))
		exCtx.Request = exReq
		handler.ExchangePendingOAuthCompletion(exCtx)

		require.Equal(t, http.StatusOK, exRec.Code, exRec.Body.String())
		exData := decodeJSONResponseData(t, exRec)

		if enable2FA {
			require.Equal(t, true, exData["requires_2fa"])
			tempToken, _ := exData["temp_token"].(string)
			require.NotEmpty(t, tempToken)

			time.Sleep(40 * time.Millisecond)
			require.Zero(t, attrValRepo.callCount(), "DingTalk attribute sync must NOT run before 2FA completes")

			code, err := totp.GenerateCode(totpSecret, time.Now().UTC())
			require.NoError(t, err)
			login2FABody, err := json.Marshal(map[string]any{
				"temp_token": tempToken,
				"totp_code":  code,
			})
			require.NoError(t, err)

			finRec := httptest.NewRecorder()
			finCtx, _ := gin.CreateTestContext(finRec)
			finReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login/2fa", bytes.NewReader(login2FABody))
			finReq.Header.Set("Content-Type", "application/json")
			finCtx.Request = finReq
			handler.Login2FA(finCtx)
			require.Equal(t, http.StatusOK, finRec.Code, finRec.Body.String())
		} else {
			require.NotEmpty(t, exData["access_token"])
		}

		// After authentication succeeds (post-2FA or 0-factor exchange), DingTalk async sync MUST run.
		require.Eventually(t, func() bool {
			return attrValRepo.value(user.ID, 101) == "Alice Corp" &&
				attrValRepo.value(user.ID, 102) == "alice@corp.test"
		}, 2*time.Second, 10*time.Millisecond, "DingTalk attribute sync must execute after authentication succeeds")

		reloadedUser, err := service.GetUserByIDSQL(ctx, client, user.ID)
		require.NoError(t, err)
		require.InDelta(t, 7.0, reloadedUser.Balance, 0.0001, "existing DingTalk login must NOT re-grant first-bind balance")
	}

	t.Run("with 2FA enabled defers sync until Login2FA succeeds", func(t *testing.T) {
		runScenario(t, true)
	})
	t.Run("without 2FA defers sync from callback to ExchangePendingOAuthCompletion", func(t *testing.T) {
		runScenario(t, false)
	})
}

func TestDingTalkPendingSyncUsesPlatformConfigForInheritedSubsiteAndPreservesTenantCtx(t *testing.T) {
	cfg := &config.Config{
		DingTalk: config.DingTalkConnectConfig{
			Enabled:                true,
			ClientID:               "plat-dt-id",
			ClientSecret:           "plat-dt-sec",
			DingTalkAppKind:        "internal_app",
			AppType:                "internal",
			CorpRestrictionPolicy:  "internal_only",
			InternalCorpID:         "ding-corp-1",
			SyncDisplayName:        true,
			SyncCorpEmail:          true,
			SyncDisplayNameAttrKey: "dingtalk_name",
			SyncCorpEmailAttrKey:   "dingtalk_email",
			AuthorizeURL:           "https://login.dingtalk.com/oauth2/auth",
			TokenURL:               "https://api.dingtalk.com/v1.0/oauth2/userAccessToken",
			UserInfoURL:            "https://api.dingtalk.com/v1.0/contact/users/me",
			RedirectURL:            "https://main.example.test/api/v1/auth/oauth/dingtalk/callback",
			FrontendRedirectURL:    "/auth/dingtalk/callback",
		},
	}

	buildEnv := func(t *testing.T, subsiteMode string) (*AuthHandler, *recordingDingTalkAttrValueRepo, context.Context) {
		t.Helper()
		settingSvc := service.NewSettingService(&handlerSubsiteSettingRepo{
			values: map[string]string{
				service.SettingKeyDingTalkConnectEnabled:               "true",
				service.SettingKeyDingTalkConnectClientID:              "plat-dt-id",
				service.SettingKeyDingTalkConnectClientSecret:          "plat-dt-sec",
				service.SettingKeyDingTalkConnectCorpRestrictionPolicy: "internal_only",
				service.SettingKeyDingTalkConnectInternalCorpID:        "ding-corp-1",
				service.SettingKeyDingTalkConnectSyncDisplayName:       "true",
				service.SettingKeyDingTalkConnectSyncCorpEmail:         "true",
				service.SettingKeyDingTalkConnectSyncDept:              "false",
			},
		}, cfg)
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
			SubsiteID: 1,
			OAuthConfigs: map[string]service.SubsiteOAuthProviderConfig{
				service.SubsiteOAuthProviderDingTalk: {Mode: subsiteMode},
			},
		}
		secSvc := service.NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
		settingSvc.SetSubsiteSecurityReader(secSvc)

		attrDefRepo := &stubDingTalkAttrDefRepo{
			defs: map[string]*service.UserAttributeDefinition{
				"dingtalk_name":  {ID: 201, Key: "dingtalk_name", Name: "DingTalk Name", Enabled: true},
				"dingtalk_email": {ID: 202, Key: "dingtalk_email", Name: "DingTalk Email", Enabled: true},
			},
		}
		attrValRepo := &recordingDingTalkAttrValueRepo{}
		attrSvc := service.NewUserAttributeService(attrDefRepo, attrValRepo)

		h := &AuthHandler{
			cfg:                  cfg,
			settingSvc:           settingSvc,
			userAttributeService: attrSvc,
		}
		tenant := &service.SubsiteTenant{
			ID:           1,
			OwnerUserID:  10,
			Status:       service.SubsiteStatusActive,
			Domain:       "sub1.example.test",
			DomainStatus: service.SubsiteDomainStatusActive,
		}
		return h, attrValRepo, service.WithSubsiteTenant(context.Background(), tenant)
	}

	session := &service.PendingAuthSession{
		ProviderType: "dingtalk",
		UpstreamIdentityClaims: map[string]any{
			"username": "Inherited Alice",
			"email":    "inherited@corp.test",
		},
	}

	t.Run("inherit_platform subsite loads platform config and preserves tenant ctx for attribute sync", func(t *testing.T) {
		h, attrValRepo, tenantCtx := buildEnv(t, service.SubsiteOAuthModeInheritPlatform)
		h.maybeSyncDingTalkAfterLogin(tenantCtx, session, 42)

		require.Eventually(t, func() bool {
			return attrValRepo.value(42, 201) == "Inherited Alice" &&
				attrValRepo.value(42, 202) == "inherited@corp.test"
		}, 2*time.Second, 10*time.Millisecond, "inherited subsite must load platform DingTalk config and run sync")
		require.Equal(t, int64(1), attrValRepo.tenantSubsiteID(), "attribute sync must keep validated subsite tenant context")
	})

	t.Run("disabled subsite DingTalk mode fails closed without syncing", func(t *testing.T) {
		h, attrValRepo, tenantCtx := buildEnv(t, service.SubsiteOAuthModeDisabled)
		h.maybeSyncDingTalkAfterLogin(tenantCtx, session, 42)

		time.Sleep(40 * time.Millisecond)
		require.Zero(t, attrValRepo.callCount(), "disabled subsite DingTalk mode must not fall back to platform config")
	})
}
