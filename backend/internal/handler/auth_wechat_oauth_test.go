//go:build unit

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/repository" //nolint:depguard // Exercise WeChat OAuth flow against real ent/sqlite repository implementations.
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestWeChatOAuthStartRedirectsAndSetsPendingCookies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler, client := newWeChatOAuthTestHandlerWithSettings(t, false, map[string]string{
		service.SettingKeyWeChatConnectEnabled:             "true",
		service.SettingKeyWeChatConnectAppID:               "wx-open-app",
		service.SettingKeyWeChatConnectAppSecret:           "wx-open-secret",
		service.SettingKeyWeChatConnectMode:                "open",
		service.SettingKeyWeChatConnectScopes:              "snsapi_login",
		service.SettingKeyWeChatConnectRedirectURL:         "https://api.example.com/api/v1/auth/oauth/wechat/callback",
		service.SettingKeyWeChatConnectFrontendRedirectURL: "/auth/wechat/callback",
	})
	defer func() { _ = client.Close() }()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/start?mode=open&redirect=/billing", nil)
	c.Request.Host = "api.example.com"

	handler.WeChatOAuthStart(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	location := recorder.Header().Get("Location")
	require.NotEmpty(t, location)
	require.Contains(t, location, "open.weixin.qq.com")
	require.Contains(t, location, "appid=wx-open-app")
	require.Contains(t, location, "scope=snsapi_login")

	cookies := recorder.Result().Cookies()
	require.NotEmpty(t, findCookie(cookies, wechatOAuthStateCookieName))
	require.NotEmpty(t, findCookie(cookies, wechatOAuthRedirectCookieName))
	require.NotEmpty(t, findCookie(cookies, wechatOAuthModeCookieName))
	require.NotEmpty(t, findCookie(cookies, oauthPendingBrowserCookieName))
}

func TestWeChatOAuthStart_AllowsOpenModeWhenBothCapabilitiesEnabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler, client := newWeChatOAuthTestHandlerWithSettings(t, false, map[string]string{
		service.SettingKeyWeChatConnectEnabled:             "true",
		service.SettingKeyWeChatConnectAppID:               "wx-shared-app",
		service.SettingKeyWeChatConnectAppSecret:           "wx-shared-secret",
		service.SettingKeyWeChatConnectMode:                "mp",
		service.SettingKeyWeChatConnectScopes:              "snsapi_base",
		service.SettingKeyWeChatConnectOpenEnabled:         "true",
		service.SettingKeyWeChatConnectMPEnabled:           "true",
		service.SettingKeyWeChatConnectRedirectURL:         "https://api.example.com/api/v1/auth/oauth/wechat/callback",
		service.SettingKeyWeChatConnectFrontendRedirectURL: "/auth/wechat/callback",
	})
	defer func() { _ = client.Close() }()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/start?mode=open&redirect=/billing", nil)
	c.Request.Host = "api.example.com"

	handler.WeChatOAuthStart(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	location := recorder.Header().Get("Location")
	require.NotEmpty(t, location)
	require.Contains(t, location, "open.weixin.qq.com")
	require.Contains(t, location, "connect/qrconnect")
	require.Contains(t, location, "scope=snsapi_login")
}

func TestWeChatOAuthCallbackCreatesPendingSessionForUnifiedFlow(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","unionid":"union-456","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","unionid":"union-456","nickname":"WeChat Nick","headimgurl":"https://cdn.example/avatar.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandler(t, false)
	defer func() { _ = client.Close() }()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
	req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	c.Request = req

	handler.WeChatOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	require.Equal(t, "/auth/wechat/callback", recorder.Header().Get("Location"))

	sessionCookie := findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessionCookie)

	ctx := context.Background()
	session, err := service.GetPendingAuthSessionByToken(ctx, client, decodeCookieValueForTest(t, sessionCookie.Value))
	require.NoError(t, err)
	require.Equal(t, "wechat", session.ProviderType)
	require.Equal(t, "wechat-main", session.ProviderKey)
	require.True(t, service.IsAuthSubjectSealed(service.AuthSubjectPlaintext(session.ProviderSubject)))
	require.Equal(t, "union-456", service.PendingAuthSubjectPlaintext(service.AuthSubjectPlaintext(session.ProviderSubject)))
	require.Equal(t, "wechat-union-456@wechat-connect.invalid", session.ResolvedEmail)
	require.Equal(t, "WeChat Nick", session.UpstreamIdentityClaims["suggested_display_name"])
	require.Equal(t, "https://cdn.example/avatar.png", session.UpstreamIdentityClaims["suggested_avatar_url"])
	// subject 派生的 claims 已清洗：只保留 hash 前缀，不再明文落库。
	for _, sensitive := range []string{"subject", "unionid", "openid", "channel_subject"} {
		require.NotContains(t, session.UpstreamIdentityClaims, sensitive)
	}
	require.NotEmpty(t, session.UpstreamIdentityClaims["channel_subject_hash"])
}

func TestWeChatOAuthCallbackFallsBackToOpenIDWhenUnionIDMissingInSingleChannelMode(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","nickname":"WeChat Nick","headimgurl":"https://cdn.example/avatar.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandlerWithSettings(t, false, wechatOAuthTestSettings("open", "wx-open-app", "wx-open-secret", "https://app.example.com/auth/wechat/callback"))
	defer func() { _ = client.Close() }()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
	req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	c.Request = req

	handler.WeChatOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	require.Equal(t, "https://app.example.com/auth/wechat/callback", recorder.Header().Get("Location"))

	sessionCookie := findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessionCookie)

	session, err := service.GetPendingAuthSessionByToken(context.Background(), client, decodeCookieValueForTest(t, sessionCookie.Value))
	require.NoError(t, err)
	require.Equal(t, oauthIntentLogin, session.Intent)
	require.True(t, service.IsAuthSubjectSealed(service.AuthSubjectPlaintext(session.ProviderSubject)))
	require.Equal(t, "openid-123", service.PendingAuthSubjectPlaintext(service.AuthSubjectPlaintext(session.ProviderSubject)))
	require.Equal(t, wechatSyntheticEmail("openid-123"), session.ResolvedEmail)

	completion := handlerMustType[map[string]any](t, session.LocalFlowState[oauthCompletionResponseKey])
	require.Equal(t, oauthPendingChoiceStep, completion["step"])
	require.Equal(t, "third_party_signup", completion["choice_reason"])
}

func TestWeChatOAuthCallbackCreatesLoginPendingSessionForExistingIdentityUserWithoutStoredTokens(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","unionid":"union-456","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","unionid":"union-456","nickname":"WeChat Display","headimgurl":"https://cdn.example/wechat-login.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandlerWithSettings(t, false, wechatOAuthTestSettings("open", "wx-open-app", "wx-open-secret", "https://app.example.com/auth/wechat/callback"))
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	existingUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: wechatSyntheticEmail("union-456"), Username: "wechat-existing-user", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)
	_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          existingUser.ID,
		ProviderType:    "wechat",
		ProviderKey:     wechatOAuthProviderKey,
		ProviderSubject: testStrPtr("union-456"),
		Metadata:        map[string]any{"username": "wechat-existing-user"},
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
	req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	c.Request = req

	handler.WeChatOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	require.Equal(t, "https://app.example.com/auth/wechat/callback", recorder.Header().Get("Location"))

	sessionCookie := findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessionCookie)

	session, err := service.GetPendingAuthSessionByToken(ctx, client, decodeCookieValueForTest(t, sessionCookie.Value))
	require.NoError(t, err)
	require.Equal(t, oauthIntentLogin, session.Intent)
	require.NotNil(t, session.TargetUserID)
	require.Equal(t, existingUser.ID, *session.TargetUserID)
	require.Equal(t, existingUser.Email, session.ResolvedEmail)

	completion := handlerMustType[map[string]any](t, session.LocalFlowState[oauthCompletionResponseKey])
	require.Equal(t, "/dashboard", completion["redirect"])
	_, hasAccessToken := completion["access_token"]
	require.False(t, hasAccessToken)
	_, hasRefreshToken := completion["refresh_token"]
	require.False(t, hasRefreshToken)
}

func TestWeChatOAuthCallbackRejectsDisabledExistingIdentityUser(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-disabled","unionid":"union-disabled","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-disabled","unionid":"union-disabled","nickname":"Disabled WeChat","headimgurl":"https://cdn.example/disabled.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandler(t, false)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	existingUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: wechatSyntheticEmail("union-disabled"), Username: "disabled-user", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusDisabled})
	require.NoError(t, err)
	_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          existingUser.ID,
		ProviderType:    "wechat",
		ProviderKey:     wechatOAuthProviderKey,
		ProviderSubject: testStrPtr("union-disabled"),
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-disabled", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-disabled"))
	req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-disabled"))
	c.Request = req

	handler.WeChatOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	require.Nil(t, findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName))
	assertOAuthRedirectError(t, recorder.Header().Get("Location"), "session_error", "USER_NOT_ACTIVE")

	count, err := testCountPendingAuthSessions(ctx, client)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestWeChatPaymentOAuthCallbackRedirectsWithOpaqueResumeToken(t *testing.T) {
	originalAccessTokenURL := wechatOAuthAccessTokenURL
	t.Cleanup(func() {
		wechatOAuthAccessTokenURL = originalAccessTokenURL
	})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/sns/oauth2/access_token") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","scope":"snsapi_base"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"

	handler, client := newWeChatOAuthTestHandlerWithSettings(t, false, wechatOAuthTestSettings("mp", "wx-mp-app", "wx-mp-secret", "/auth/wechat/callback"))
	defer func() { _ = client.Close() }()
	handler.cfg.Totp.EncryptionKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	handler.cfg.Totp.EncryptionKeyConfigured = true

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/callback?code=wechat-code&state=state-123", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatPaymentOAuthStateName, "state-123"))
	req.AddCookie(encodedCookie(wechatPaymentOAuthRedirect, "/purchase?from=wechat"))
	req.AddCookie(encodedCookie(wechatPaymentOAuthContextName, `{"payment_type":"wxpay","amount":"12.5","order_type":"subscription","plan_id":7}`))
	req.AddCookie(encodedCookie(wechatPaymentOAuthScope, "snsapi_base"))
	c.Request = req

	handler.WeChatPaymentOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	location := recorder.Header().Get("Location")
	parsed, err := url.Parse(location)
	require.NoError(t, err)
	fragment, err := url.ParseQuery(parsed.Fragment)
	require.NoError(t, err)
	require.Equal(t, "/purchase?from=wechat", fragment.Get("redirect"))
	require.NotEmpty(t, fragment.Get("wechat_resume_token"))
	require.Empty(t, fragment.Get("openid"))
	require.Empty(t, fragment.Get("payment_type"))
	require.Empty(t, fragment.Get("amount"))
	require.Empty(t, fragment.Get("order_type"))
	require.Empty(t, fragment.Get("plan_id"))

	claims, err := handler.wechatPaymentResumeService().ParseWeChatPaymentResumeToken(fragment.Get("wechat_resume_token"))
	require.NoError(t, err)
	require.Equal(t, "openid-123", claims.OpenID)
	require.Equal(t, payment.TypeWxpay, claims.PaymentType)
	require.Equal(t, "12.5", claims.Amount)
	require.Equal(t, payment.OrderTypeSubscription, claims.OrderType)
	require.EqualValues(t, 7, claims.PlanID)
	require.Equal(t, "/purchase?from=wechat", claims.RedirectTo)
}

func TestWeChatPaymentOAuthCallbackUsesExplicitPaymentResumeSigningKeyWhenMixedKeysConfigured(t *testing.T) {
	originalAccessTokenURL := wechatOAuthAccessTokenURL
	t.Cleanup(func() {
		wechatOAuthAccessTokenURL = originalAccessTokenURL
	})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/sns/oauth2/access_token") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-mixed-key","scope":"snsapi_base"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"

	handler, client := newWeChatOAuthTestHandlerWithSettings(t, false, wechatOAuthTestSettings("mp", "wx-mp-app", "wx-mp-secret", "/auth/wechat/callback"))
	defer func() { _ = client.Close() }()

	legacyKeyHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	explicitSigningKey := "explicit-payment-resume-signing-key"
	t.Setenv("PAYMENT_RESUME_SIGNING_KEY", explicitSigningKey)
	handler.cfg.Totp.EncryptionKey = legacyKeyHex
	handler.cfg.Totp.EncryptionKeyConfigured = true

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/payment/callback?code=wechat-code&state=state-mixed", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatPaymentOAuthStateName, "state-mixed"))
	req.AddCookie(encodedCookie(wechatPaymentOAuthRedirect, "/purchase?from=wechat"))
	req.AddCookie(encodedCookie(wechatPaymentOAuthContextName, `{"payment_type":"wxpay","amount":"18.8","order_type":"subscription","plan_id":9}`))
	req.AddCookie(encodedCookie(wechatPaymentOAuthScope, "snsapi_base"))
	c.Request = req

	handler.WeChatPaymentOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	location := recorder.Header().Get("Location")
	parsed, err := url.Parse(location)
	require.NoError(t, err)
	fragment, err := url.ParseQuery(parsed.Fragment)
	require.NoError(t, err)

	token := fragment.Get("wechat_resume_token")
	require.NotEmpty(t, token)

	claims, err := service.NewPaymentResumeService([]byte(explicitSigningKey)).ParseWeChatPaymentResumeToken(token)
	require.NoError(t, err)
	require.Equal(t, "openid-mixed-key", claims.OpenID)
	require.Equal(t, payment.TypeWxpay, claims.PaymentType)
	require.Equal(t, "18.8", claims.Amount)
	require.Equal(t, payment.OrderTypeSubscription, claims.OrderType)
	require.EqualValues(t, 9, claims.PlanID)
	require.Equal(t, "/purchase?from=wechat", claims.RedirectTo)

	_, err = service.NewPaymentResumeService([]byte("0123456789abcdef0123456789abcdef")).ParseWeChatPaymentResumeToken(token)
	require.Error(t, err)
}

func TestWeChatOAuthCallbackBindUsesUnionCanonicalIdentityAcrossChannels(t *testing.T) {
	testCases := []struct {
		name      string
		mode      string
		appID     string
		appSecret string
		openID    string
	}{
		{
			name:      "open",
			mode:      "open",
			appID:     "wx-open-app",
			appSecret: "wx-open-secret",
			openID:    "openid-open-123",
		},
		{
			name:      "mp",
			mode:      "mp",
			appID:     "wx-mp-app",
			appSecret: "wx-mp-secret",
			openID:    "openid-mp-123",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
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
					_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"` + tc.openID + `","unionid":"union-456","scope":"snsapi_login"}`))
				case strings.Contains(r.URL.Path, "/sns/userinfo"):
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"openid":"` + tc.openID + `","unionid":"union-456","nickname":"Bind Nick","headimgurl":"https://cdn.example/bind.png"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
			wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

			handler, client := newWeChatOAuthTestHandlerWithSettings(t, false, wechatOAuthTestSettings(tc.mode, tc.appID, tc.appSecret, "/auth/wechat/callback"))
			defer func() { _ = client.Close() }()

			currentUser, err := service.CreateUserSQL(context.Background(), client, &service.User{Email: "current@example.com", Username: "current-user", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
			require.NoError(t, err)

			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
			req.Host = "api.example.com"
			req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
			req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
			req.AddCookie(encodedCookie(wechatOAuthIntentCookieName, wechatOAuthIntentBind))
			req.AddCookie(encodedCookie(wechatOAuthModeCookieName, tc.mode))
			req.AddCookie(encodedCookie(wechatOAuthBindUserCookieName, buildEncodedOAuthBindUserCookie(t, currentUser.ID, "test-secret")))
			req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
			c.Request = req

			handler.WeChatOAuthCallback(c)

			require.Equal(t, http.StatusFound, recorder.Code)
			require.Equal(t, "/auth/wechat/callback", recorder.Header().Get("Location"))

			sessionCookie := findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName)
			require.NotNil(t, sessionCookie)

			session, err := service.GetPendingAuthSessionByToken(context.Background(), client, decodeCookieValueForTest(t, sessionCookie.Value))
			require.NoError(t, err)
			require.Equal(t, wechatOAuthIntentBind, session.Intent)
			require.NotNil(t, session.TargetUserID)
			require.Equal(t, currentUser.ID, *session.TargetUserID)
			require.Equal(t, currentUser.Email, session.ResolvedEmail)
			require.True(t, service.IsAuthSubjectSealed(service.AuthSubjectPlaintext(session.ProviderSubject)))
			require.Equal(t, "union-456", service.PendingAuthSubjectPlaintext(service.AuthSubjectPlaintext(session.ProviderSubject)))
			for _, sensitive := range []string{"subject", "unionid", "openid", "channel_subject"} {
				require.NotContains(t, session.UpstreamIdentityClaims, sensitive)
			}
			require.Equal(t, tc.mode, session.UpstreamIdentityClaims["channel"])
			require.Equal(t, tc.appID, session.UpstreamIdentityClaims["channel_app_id"])
			require.NotEmpty(t, session.UpstreamIdentityClaims["channel_subject_hash"])

			completionResponse := handlerMustType[map[string]any](t, session.LocalFlowState[oauthCompletionResponseKey])
			require.Equal(t, "/dashboard", completionResponse["redirect"])
			_, hasAccessToken := completionResponse["access_token"]
			require.False(t, hasAccessToken)
		})
	}
}

func TestWeChatOAuthCallbackBindRejectsCanonicalOwnershipConflict(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","unionid":"union-456","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","unionid":"union-456","nickname":"Conflict Nick","headimgurl":"https://cdn.example/conflict.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandler(t, false)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	owner, err := service.CreateUserSQL(ctx, client, &service.User{Email: "owner@example.com", Username: "owner", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	currentUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: "current@example.com", Username: "current", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          owner.ID,
		ProviderType:    "wechat",
		ProviderKey:     wechatOAuthProviderKey,
		ProviderSubject: testStrPtr("union-456"),
		Metadata:        map[string]any{"unionid": "union-456"},
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
	req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	req.AddCookie(encodedCookie(wechatOAuthIntentCookieName, wechatOAuthIntentBind))
	req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	req.AddCookie(encodedCookie(wechatOAuthBindUserCookieName, buildEncodedOAuthBindUserCookie(t, currentUser.ID, "test-secret")))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	c.Request = req

	handler.WeChatOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	require.Nil(t, findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName))
	assertOAuthRedirectError(t, recorder.Header().Get("Location"), "ownership_conflict", "AUTH_IDENTITY_OWNERSHIP_CONFLICT")

	count, err := testCountPendingAuthSessions(ctx, client)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestWeChatOAuthCallbackBindRejectsChannelOwnershipConflict(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","unionid":"union-456","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","unionid":"union-456","nickname":"Conflict Nick","headimgurl":"https://cdn.example/conflict.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandler(t, false)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	owner, err := service.CreateUserSQL(ctx, client, &service.User{Email: "owner@example.com", Username: "owner", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	currentUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: "current@example.com", Username: "current", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	ownerIdentity, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          owner.ID,
		ProviderType:    "wechat",
		ProviderKey:     wechatOAuthProviderKey,
		ProviderSubject: testStrPtr("union-owner"),
		Metadata:        map[string]any{"unionid": "union-owner"},
	})
	require.NoError(t, err)

	_, err = service.CreateAuthIdentityChannel(ctx, client, &service.AuthIdentityChannel{
		IdentityID:     ownerIdentity.ID,
		ProviderType:   "wechat",
		ProviderKey:    wechatOAuthProviderKey,
		Channel:        "open",
		ChannelAppID:   "wx-open-app",
		ChannelSubject: testStrPtr("openid-123"),
		Metadata:       map[string]any{"openid": "openid-123"},
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
	req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	req.AddCookie(encodedCookie(wechatOAuthIntentCookieName, wechatOAuthIntentBind))
	req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	req.AddCookie(encodedCookie(wechatOAuthBindUserCookieName, buildEncodedOAuthBindUserCookie(t, currentUser.ID, "test-secret")))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	c.Request = req

	handler.WeChatOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	require.Nil(t, findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName))
	assertOAuthRedirectError(t, recorder.Header().Get("Location"), "ownership_conflict", "AUTH_IDENTITY_CHANNEL_OWNERSHIP_CONFLICT")

	count, err := testCountPendingAuthSessions(ctx, client)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestWeChatOAuthCallbackBindRejectsLegacyProviderKeyOwnershipConflict(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","unionid":"union-456","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","unionid":"union-456","nickname":"Conflict Nick","headimgurl":"https://cdn.example/conflict.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandler(t, false)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	owner, err := service.CreateUserSQL(ctx, client, &service.User{Email: "owner@example.com", Username: "owner", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	currentUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: "current@example.com", Username: "current", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          owner.ID,
		ProviderType:    "wechat",
		ProviderKey:     wechatOAuthLegacyProviderKey,
		ProviderSubject: testStrPtr("union-456"),
		Metadata:        map[string]any{"unionid": "union-456"},
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
	req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	req.AddCookie(encodedCookie(wechatOAuthIntentCookieName, wechatOAuthIntentBind))
	req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	req.AddCookie(encodedCookie(wechatOAuthBindUserCookieName, buildEncodedOAuthBindUserCookie(t, currentUser.ID, "test-secret")))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	c.Request = req

	handler.WeChatOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	require.Nil(t, findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName))
	assertOAuthRedirectError(t, recorder.Header().Get("Location"), "ownership_conflict", "AUTH_IDENTITY_OWNERSHIP_CONFLICT")

	count, err := testCountPendingAuthSessions(ctx, client)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestCompleteWeChatOAuthRegistrationAfterInvitationPendingSessionReturnsPendingSession(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","unionid":"union-456","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","unionid":"union-456","nickname":"WeChat Display","headimgurl":"https://cdn.example/wechat.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandler(t, true)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	redeemRepo := repository.NewRedeemCodeRepository(client)
	require.NoError(t, redeemRepo.Create(ctx, &service.RedeemCode{
		Code:   "invite-1",
		Type:   service.RedeemTypeInvitation,
		Status: service.StatusUnused,
	}))

	callbackRecorder := httptest.NewRecorder()
	callbackCtx, _ := gin.CreateTestContext(callbackRecorder)
	callbackReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
	callbackReq.Host = "api.example.com"
	callbackReq.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
	callbackReq.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	callbackReq.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	callbackReq.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	callbackCtx.Request = callbackReq

	handler.WeChatOAuthCallback(callbackCtx)

	require.Equal(t, http.StatusFound, callbackRecorder.Code)
	require.Equal(t, "/auth/wechat/callback", callbackRecorder.Header().Get("Location"))

	sessionCookie := findCookie(callbackRecorder.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessionCookie)
	sessionToken := decodeCookieValueForTest(t, sessionCookie.Value)

	pendingSession, err := service.GetPendingAuthSessionByToken(ctx, client, sessionToken)
	require.NoError(t, err)
	require.Equal(t, oauthPendingChoiceStep, handlerMustType[map[string]any](t, pendingSession.LocalFlowState[oauthCompletionResponseKey])["step"])

	body := bytes.NewBufferString(`{"invitation_code":"invite-1","adopt_display_name":true,"adopt_avatar":true}`)
	completeRecorder := httptest.NewRecorder()
	completeCtx, _ := gin.CreateTestContext(completeRecorder)
	completeReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration", body)
	completeReq.Header.Set("Content-Type", "application/json")
	completeReq.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sessionToken)})
	completeReq.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("browser-123")})
	completeCtx.Request = completeReq

	handler.CompleteWeChatOAuthRegistration(completeCtx)

	require.Equal(t, http.StatusOK, completeRecorder.Code)
	responseData := decodeJSONBody(t, completeRecorder)
	require.Equal(t, "pending_session", responseData["auth_result"])
	require.Equal(t, oauthPendingChoiceStep, responseData["step"])
	require.Equal(t, true, responseData["adoption_required"])
	require.Empty(t, responseData["access_token"])

	consumed, err := service.GetPendingAuthSessionByID(ctx, client, pendingSession.ID)
	require.NoError(t, err)
	require.Nil(t, consumed.ConsumedAt)

	userCount, err := service.CountUsersSQL(ctx, client)
	require.NoError(t, err)
	require.Zero(t, userCount)

	identityCount, err := testCountAuthIdentitiesWhere(ctx, client, "provider_type = $1 AND provider_key = $2 AND provider_subject = $3", "wechat", "wechat-main", "union-456")
	require.NoError(t, err)
	require.Zero(t, identityCount)

	channelCount, err := testCountAuthIdentityChannelsWhere(ctx, client, "provider_type = $1 AND provider_key = $2 AND channel = $3 AND channel_app_id = $4 AND channel_subject = $5", "wechat", "wechat-main", "open", "wx-open-app", "openid-123")
	require.NoError(t, err)
	require.Zero(t, channelCount)

	decisionCount, err := testCountIdentityAdoptionDecisionsWhere(ctx, client, "pending_auth_session_id = $1", pendingSession.ID)
	require.NoError(t, err)
	require.Zero(t, decisionCount)
}

func TestCompleteWeChatOAuthRegistrationBindsIdentityWithoutAdoptionFlags(t *testing.T) {
	handler, client := newOAuthPendingFlowTestHandler(t, false)
	ctx := context.Background()

	session, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
		SessionToken:      "wechat-complete-no-adoption-session",
		Intent:            "login",
		ProviderType:      "wechat",
		ProviderKey:       wechatOAuthProviderKey,
		ProviderSubject:   testStrPtr("wechat-subject-no-adoption"),
		ResolvedEmail:     "wechat-subject-no-adoption@wechat-connect.invalid",
		BrowserSessionKey: "wechat-browser-no-adoption",
		UpstreamIdentityClaims: map[string]any{
			"username":               "wechat_user",
			"suggested_display_name": "WeChat Legacy",
			"suggested_avatar_url":   "https://cdn.example/wechat-legacy.png",
			"mode":                   "open",
			"channel":                "open",
			"channel_app_id":         "wx-open-app",
			"channel_subject":        "openid-legacy",
		},
		ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	})
	require.NoError(t, err)

	body := bytes.NewBufferString(`{"invitation_code":"invite-1"}`)
	recorder := httptest.NewRecorder()
	completeCtx, _ := gin.CreateTestContext(recorder)
	completeReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration", body)
	completeReq.Header.Set("Content-Type", "application/json")
	completeReq.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(session.SessionToken)})
	completeReq.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-browser-no-adoption")})
	completeCtx.Request = completeReq

	handler.CompleteWeChatOAuthRegistration(completeCtx)

	require.Equal(t, http.StatusOK, recorder.Code)
	responseData := decodeJSONBody(t, recorder)
	require.NotEmpty(t, responseData["access_token"])
	require.NotEmpty(t, responseData["refresh_token"])

	userEntity, err := service.GetUserByExactEmailSQL(ctx, client, session.ResolvedEmail)
	require.NoError(t, err)
	require.Equal(t, "wechat_user", userEntity.Username)

	identity, err := service.GetAuthIdentityByProviderSubject(ctx, client, "wechat", wechatOAuthProviderKey, service.AuthSubjectMatch{Plaintext: "wechat-subject-no-adoption"})
	require.NoError(t, err)
	require.Equal(t, userEntity.ID, identity.UserID)

	decision, err := service.GetIdentityAdoptionDecisionBySessionID(ctx, client, session.ID)
	require.NoError(t, err)
	require.NotNil(t, decision.IdentityID)
	require.Equal(t, identity.ID, *decision.IdentityID)
	require.False(t, decision.AdoptDisplayName)
	require.False(t, decision.AdoptAvatar)
}

func TestWeChatOAuthCallbackRepairsLegacyOpenIDOnlyIdentity(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","unionid":"union-456","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","unionid":"union-456","nickname":"Legacy WeChat","headimgurl":"https://cdn.example/legacy.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandler(t, false)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	legacyUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: "legacy@example.com", Username: "legacy-user", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	legacyIdentity, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          legacyUser.ID,
		ProviderType:    "wechat",
		ProviderKey:     wechatOAuthProviderKey,
		ProviderSubject: testStrPtr("openid-123"),
		Metadata:        map[string]any{"openid": "openid-123"},
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
	req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	c.Request = req

	handler.WeChatOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	require.Equal(t, "/auth/wechat/callback", recorder.Header().Get("Location"))

	sessionCookie := findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessionCookie)

	session, err := service.GetPendingAuthSessionByToken(ctx, client, decodeCookieValueForTest(t, sessionCookie.Value))
	require.NoError(t, err)
	require.NotNil(t, session.TargetUserID)
	require.Equal(t, legacyUser.ID, *session.TargetUserID)
	require.Equal(t, legacyUser.Email, session.ResolvedEmail)

	// Security invariant (P2-1): callback MUST NOT mutate auth_identities / auth_identity_channels
	// before ExchangePendingOAuthCompletion evaluates 2FA.
	_, err = service.GetAuthIdentityByProviderSubject(ctx, client, "wechat", wechatOAuthProviderKey, service.AuthSubjectMatch{Plaintext: "union-456"})
	require.Error(t, err, "legacy identity must not be repaired before exchange/2FA")
	channelCountBefore, err := testCountAuthIdentityChannelsWhere(ctx, client, "provider_type = $1 AND provider_key = $2", "wechat", wechatOAuthProviderKey)
	require.NoError(t, err)
	require.Zero(t, channelCountBefore)

	exRecorder := httptest.NewRecorder()
	exCtx, _ := gin.CreateTestContext(exRecorder)
	exReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	exReq.AddCookie(sessionCookie)
	exReq.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	exCtx.Request = exReq
	handler.ExchangePendingOAuthCompletion(exCtx)
	require.Equal(t, http.StatusOK, exRecorder.Code, exRecorder.Body.String())

	repairedIdentity, err := service.GetAuthIdentityByProviderSubject(ctx, client, "wechat", wechatOAuthProviderKey, service.AuthSubjectMatch{Plaintext: "union-456"})
	require.NoError(t, err)
	require.Equal(t, legacyIdentity.ID, repairedIdentity.ID)
	require.Equal(t, legacyUser.ID, repairedIdentity.UserID)

	openIDIdentityCount, err := testCountAuthIdentitiesWhere(ctx, client, "provider_type = $1 AND provider_key = $2 AND provider_subject = $3", "wechat", wechatOAuthProviderKey, "openid-123")
	require.NoError(t, err)
	require.Zero(t, openIDIdentityCount)

	channel, err := service.GetAuthIdentityChannelBySubject(ctx, client, "wechat", wechatOAuthProviderKey, "open", "wx-open-app", service.AuthSubjectMatch{Plaintext: "openid-123"})
	require.NoError(t, err)
	require.Equal(t, repairedIdentity.ID, channel.IdentityID)
}

func TestCompleteWeChatOAuthRegistrationRejectsAdoptExistingUserSession(t *testing.T) {
	handler, client := newWeChatOAuthTestHandler(t, false)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	existingUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: "owner@example.com", Username: "owner-user", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	session, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
		SessionToken:      "wechat-complete-invalid-session",
		Intent:            "adopt_existing_user_by_email",
		ProviderType:      "wechat",
		ProviderKey:       "wechat-main",
		ProviderSubject:   testStrPtr("union-invalid-1"),
		TargetUserID:      testInt64Ptr(existingUser.ID),
		ResolvedEmail:     existingUser.Email,
		BrowserSessionKey: "wechat-invalid-browser",
		UpstreamIdentityClaims: map[string]any{
			"username": "wechat_user",
		},
		LocalFlowState: map[string]any{
			oauthCompletionResponseKey: map[string]any{
				"step": "bind_login_required",
			},
		},
		ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	})
	require.NoError(t, err)

	body := bytes.NewBufferString(`{"invitation_code":"invite-1"}`)
	recorder := httptest.NewRecorder()
	completeCtx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration", body)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(session.SessionToken)})
	req.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-invalid-browser")})
	completeCtx.Request = req

	handler.CompleteWeChatOAuthRegistration(completeCtx)

	require.Equal(t, http.StatusBadRequest, recorder.Code)

	storedSession, err := service.GetPendingAuthSessionByID(ctx, client, session.ID)
	require.NoError(t, err)
	require.Nil(t, storedSession.ConsumedAt)
}

func TestCompleteWeChatOAuthRegistrationReturnsPendingSessionWhenChoiceStillRequired(t *testing.T) {
	handler, client := newWeChatOAuthTestHandler(t, false)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	session, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
		SessionToken:      "wechat-complete-choice-session",
		Intent:            "login",
		ProviderType:      "wechat",
		ProviderKey:       "wechat-main",
		ProviderSubject:   testStrPtr("wechat-choice-subject-1"),
		ResolvedEmail:     "wechat-choice-subject-1@wechat-connect.invalid",
		BrowserSessionKey: "wechat-choice-browser",
		UpstreamIdentityClaims: map[string]any{
			"username": "wechat_user",
		},
		LocalFlowState: map[string]any{
			oauthCompletionResponseKey: map[string]any{
				"step":                  oauthPendingChoiceStep,
				"redirect":              "/dashboard",
				"email":                 "fresh@example.com",
				"resolved_email":        "fresh@example.com",
				"force_email_on_signup": true,
			},
		},
		ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	})
	require.NoError(t, err)

	body := bytes.NewBufferString(`{"invitation_code":"invite-1"}`)
	recorder := httptest.NewRecorder()
	completeCtx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration", body)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(session.SessionToken)})
	req.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-choice-browser")})
	completeCtx.Request = req

	handler.CompleteWeChatOAuthRegistration(completeCtx)

	require.Equal(t, http.StatusOK, recorder.Code)
	responseData := decodeJSONBody(t, recorder)
	require.Equal(t, "pending_session", responseData["auth_result"])
	require.Equal(t, oauthPendingChoiceStep, responseData["step"])
	require.Equal(t, true, responseData["force_email_on_signup"])
	require.Empty(t, responseData["access_token"])

	userCount, err := service.CountUsersSQL(ctx, client)
	require.NoError(t, err)
	require.Zero(t, userCount)

	storedSession, err := service.GetPendingAuthSessionByID(ctx, client, session.ID)
	require.NoError(t, err)
	require.Nil(t, storedSession.ConsumedAt)
}

func TestWeChatOAuthCallbackRepairsLegacyProviderKeyCanonicalIdentity(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","unionid":"union-456","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","unionid":"union-456","nickname":"Legacy Canonical","headimgurl":"https://cdn.example/legacy-canonical.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	handler, client := newWeChatOAuthTestHandler(t, false)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	legacyUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: "legacy@example.com", Username: "legacy-user", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	legacyIdentity, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
		UserID:          legacyUser.ID,
		ProviderType:    "wechat",
		ProviderKey:     wechatOAuthLegacyProviderKey,
		ProviderSubject: testStrPtr("union-456"),
		Metadata:        map[string]any{"unionid": "union-456"},
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
	req.Host = "api.example.com"
	req.AddCookie(encodedCookie(wechatOAuthStateCookieName, "state-123"))
	req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
	req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
	req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	c.Request = req

	handler.WeChatOAuthCallback(c)

	require.Equal(t, http.StatusFound, recorder.Code)
	require.Equal(t, "/auth/wechat/callback", recorder.Header().Get("Location"))

	sessionCookie := findCookie(recorder.Result().Cookies(), oauthPendingSessionCookieName)
	require.NotNil(t, sessionCookie)

	session, err := service.GetPendingAuthSessionByToken(ctx, client, decodeCookieValueForTest(t, sessionCookie.Value))
	require.NoError(t, err)
	require.NotNil(t, session.TargetUserID)
	require.Equal(t, legacyUser.ID, *session.TargetUserID)
	require.Equal(t, legacyUser.Email, session.ResolvedEmail)

	// Security invariant (P2-1): callback MUST NOT mutate legacy provider_key or insert channels
	// before ExchangePendingOAuthCompletion evaluates 2FA.
	_, err = service.GetAuthIdentityByProviderSubject(ctx, client, "wechat", wechatOAuthProviderKey, service.AuthSubjectMatch{Plaintext: "union-456"})
	require.Error(t, err, "legacy provider_key must not be repaired before exchange/2FA")
	channelCountBefore, err := testCountAuthIdentityChannelsWhere(ctx, client, "provider_type = $1 AND provider_key = $2", "wechat", wechatOAuthProviderKey)
	require.NoError(t, err)
	require.Zero(t, channelCountBefore)

	exRecorder := httptest.NewRecorder()
	exCtx, _ := gin.CreateTestContext(exRecorder)
	exReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/pending/exchange", nil)
	exReq.AddCookie(sessionCookie)
	exReq.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
	exCtx.Request = exReq
	handler.ExchangePendingOAuthCompletion(exCtx)
	require.Equal(t, http.StatusOK, exRecorder.Code, exRecorder.Body.String())

	repairedIdentity, err := service.GetAuthIdentityByProviderSubject(ctx, client, "wechat", wechatOAuthProviderKey, service.AuthSubjectMatch{Plaintext: "union-456"})
	require.NoError(t, err)
	require.Equal(t, legacyIdentity.ID, repairedIdentity.ID)
	require.Equal(t, legacyUser.ID, repairedIdentity.UserID)

	legacyIdentityCount, err := testCountAuthIdentitiesWhere(ctx, client, "provider_type = $1 AND provider_key = $2 AND provider_subject = $3", "wechat", wechatOAuthLegacyProviderKey, "union-456")
	require.NoError(t, err)
	require.Zero(t, legacyIdentityCount)

	channel, err := service.GetAuthIdentityChannelBySubject(ctx, client, "wechat", wechatOAuthProviderKey, "open", "wx-open-app", service.AuthSubjectMatch{Plaintext: "openid-123"})
	require.NoError(t, err)
	require.Equal(t, repairedIdentity.ID, channel.IdentityID)
}

func newWeChatOAuthTestHandler(t *testing.T, invitationEnabled bool) (*AuthHandler, *dbent.Client) {
	return newWeChatOAuthTestHandlerWithSettings(t, invitationEnabled, nil)
}

func wechatOAuthTestSettings(mode, appID, secret, frontendRedirect string) map[string]string {
	return map[string]string{
		service.SettingKeyWeChatConnectEnabled:             "true",
		service.SettingKeyWeChatConnectAppID:               appID,
		service.SettingKeyWeChatConnectAppSecret:           secret,
		service.SettingKeyWeChatConnectMode:                mode,
		service.SettingKeyWeChatConnectScopes:              service.DefaultWeChatConnectScopesForMode(mode),
		service.SettingKeyWeChatConnectRedirectURL:         "https://api.example.com/api/v1/auth/oauth/wechat/callback",
		service.SettingKeyWeChatConnectFrontendRedirectURL: frontendRedirect,
	}
}

func newWeChatOAuthTestHandlerWithSettings(t *testing.T, invitationEnabled bool, extraSettings map[string]string) (*AuthHandler, *dbent.Client) {
	t.Helper()
	t.Cleanup(service.SetAdminOutboundAllowPrivateForTest(true))

	db, err := sql.Open("sqlite", "file:auth_wechat_oauth?mode=memory&cache=shared")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	require.NoError(t, service.EnsureAuthIdentitySQLiteTables(context.Background(), db))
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

	// 微信流程用例覆盖阶段 A 的旧行为（pending 封存 + identity 双写明文），
	// 阶段 B 保留在过渡开关后面；默认只写 hash 的行为由
	// auth_identity_subject_hash_test.go 覆盖。
	service.ConfigureAuthSubjectPlaintextDualWrite(true)
	t.Cleanup(func() { service.ConfigureAuthSubjectPlaintextDualWrite(false) })

	// redeem_code_hashes 是迁移 328 新增的原生 DDL 表，enttest 只建 schema 里的表。
	ensureRedeemCodeHashLedgerTable(t, db)

	userRepo := &oauthPendingFlowUserRepo{client: client}
	redeemRepo := repository.NewRedeemCodeRepository(client)
	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-secret",
			ExpireHour:               1,
			AccessTokenExpireMinutes: 60,
			RefreshTokenExpireDays:   7,
		},
		Default: config.DefaultConfig{
			UserBalance:     0,
			UserConcurrency: 1,
		},
	}
	values := map[string]string{
		service.SettingKeyRegistrationEnabled:   "true",
		service.SettingKeyInvitationCodeEnabled: boolSettingValue(invitationEnabled),
	}
	for key, value := range wechatOAuthTestSettings("open", "wx-open-app", "wx-open-secret", "/auth/wechat/callback") {
		values[key] = value
	}
	for key, value := range extraSettings {
		values[key] = value
	}
	settingSvc := service.NewSettingService(&wechatOAuthSettingRepoStub{values: values}, cfg)

	authSvc := service.NewAuthService(
		client,
		userRepo,
		redeemRepo,
		&wechatOAuthRefreshTokenCacheStub{},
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

	return &AuthHandler{
		authService: authSvc,
		userService: userSvc,
		settingSvc:  settingSvc,
		totpService: totpSvc,
		cfg:         cfg,
	}, client
}

type wechatOAuthSettingRepoStub struct {
	values map[string]string
}

func (s *wechatOAuthSettingRepoStub) Get(context.Context, string) (*service.Setting, error) {
	return nil, service.ErrSettingNotFound
}

func (s *wechatOAuthSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	value, ok := s.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return value, nil
}

func (s *wechatOAuthSettingRepoStub) Set(context.Context, string, string) error {
	return nil
}

func (s *wechatOAuthSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	result := make(map[string]string, len(keys))
	for _, key := range keys {
		if value, ok := s.values[key]; ok {
			result[key] = value
		}
	}
	return result, nil
}

func (s *wechatOAuthSettingRepoStub) SetMultiple(context.Context, map[string]string) error {
	return nil
}

func (s *wechatOAuthSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	result := make(map[string]string, len(s.values))
	for key, value := range s.values {
		result[key] = value
	}
	return result, nil
}

func (s *wechatOAuthSettingRepoStub) Delete(context.Context, string) error {
	return nil
}

type wechatOAuthRefreshTokenCacheStub struct{}

func (s *wechatOAuthRefreshTokenCacheStub) StoreRefreshToken(context.Context, string, *service.RefreshTokenData, time.Duration) error {
	return nil
}

func (s *wechatOAuthRefreshTokenCacheStub) GetRefreshToken(context.Context, string) (*service.RefreshTokenData, error) {
	return nil, service.ErrRefreshTokenNotFound
}

func (s *wechatOAuthRefreshTokenCacheStub) DeleteRefreshToken(context.Context, string) error {
	return nil
}

func (s *wechatOAuthRefreshTokenCacheStub) DeleteUserRefreshTokens(context.Context, int64) error {
	return nil
}

func (s *wechatOAuthRefreshTokenCacheStub) DeleteTokenFamily(context.Context, string) error {
	return nil
}

func (s *wechatOAuthRefreshTokenCacheStub) AddToUserTokenSet(context.Context, int64, string, time.Duration) error {
	return nil
}

func (s *wechatOAuthRefreshTokenCacheStub) AddToFamilyTokenSet(context.Context, string, string, time.Duration) error {
	return nil
}

func (s *wechatOAuthRefreshTokenCacheStub) GetUserTokenHashes(context.Context, int64) ([]string, error) {
	return nil, nil
}

func (s *wechatOAuthRefreshTokenCacheStub) GetFamilyTokenHashes(context.Context, string) ([]string, error) {
	return nil, nil
}

func (s *wechatOAuthRefreshTokenCacheStub) IsTokenInFamily(context.Context, string, string) (bool, error) {
	return false, nil
}

func TestWeChatResolveOAuthAbsoluteURLHardening(t *testing.T) {
	t.Parallel()

	const cbPath = "/api/v1/auth/oauth/wechat/callback"

	makeCtx := func(host, remoteAddr, xfHost, xfProto string) *gin.Context {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/v1/auth/oauth/wechat/start", nil)
		req.Host = host
		req.RemoteAddr = remoteAddr
		if xfHost != "" {
			req.Header.Set("X-Forwarded-Host", xfHost)
		}
		if xfProto != "" {
			req.Header.Set("X-Forwarded-Proto", xfProto)
		}
		c.Request = req
		return c
	}

	trustedCfg := &config.Config{
		Server: config.ServerConfig{
			TrustedProxiesConfigured: true,
			TrustedProxies:           []string{"127.0.0.1/32"},
		},
	}

	// Configured frontend_url wins over api_base_url and all request headers.
	cSpoofed := makeCtx("internal.local", "127.0.0.1:1234", "evil.example", "http")
	require.Equal(t, "https://app.example.com"+cbPath,
		resolveWeChatOAuthAbsoluteURLWithConfig("https://app.example.com", "https://api.example.com/v1", cSpoofed, trustedCfg, cbPath))

	// api_base_url with /v1 suffix does not duplicate into /v1/api/v1/...
	require.Equal(t, "https://app.example.com"+cbPath,
		resolveWeChatOAuthAbsoluteURLWithConfig("", "https://app.example.com/v1", cSpoofed, trustedCfg, cbPath))

	// Untrusted peer cannot spoof X-Forwarded-Host or X-Forwarded-Proto.
	cUntrusted := makeCtx("app.example.com", "203.0.113.9:443", "evil.example", "https")
	require.Equal(t, "http://app.example.com"+cbPath,
		resolveWeChatOAuthAbsoluteURLWithConfig("", "", cUntrusted, trustedCfg, cbPath))

	// Trusted peer with comma / invalid host syntax falls back to validated r.Host.
	cBadXFH := makeCtx("app.example.com", "127.0.0.1:1234", "evil.example, app.example.com", "https")
	require.Equal(t, "https://app.example.com"+cbPath,
		resolveWeChatOAuthAbsoluteURLWithConfig("", "", cBadXFH, trustedCfg, cbPath))
	cSlashXFH := makeCtx("app.example.com", "127.0.0.1:1234", `evil.example\bad`, "https")
	require.Equal(t, "https://app.example.com"+cbPath,
		resolveWeChatOAuthAbsoluteURLWithConfig("", "", cSlashXFH, trustedCfg, cbPath))

	// Trusted peer honors X-Forwarded-Proto on fallback, but intentionally
	// ignores X-Forwarded-Host in favor of validated r.Host.
	cValidTrusted := makeCtx("127.0.0.1:8080", "127.0.0.1:1234", "auth.app.example.com", "https")
	require.Equal(t, "https://127.0.0.1:8080"+cbPath,
		resolveWeChatOAuthAbsoluteURLWithConfig("", "", cValidTrusted, trustedCfg, cbPath))
	cDirectPort := makeCtx("app.example.com:17777", "127.0.0.1:1234", "evil.example", "https")
	require.Equal(t, "https://app.example.com:17777"+cbPath,
		resolveWeChatOAuthAbsoluteURLWithConfig("", "", cDirectPort, trustedCfg, cbPath))

	// Malformed DB frontend_url falls through to cfg.Server.FrontendURL rather than dropping it.
	settingRepo := &wechatOAuthSettingRepoStub{
		values: map[string]string{
			service.SettingKeyFrontendURL: "javascript:alert(1)",
			service.SettingKeyAPIBaseURL:  "https://api.example.com/v1",
		},
	}
	hFallback := &AuthHandler{
		settingSvc: service.NewSettingService(settingRepo, &config.Config{}),
		cfg: &config.Config{
			Server: config.ServerConfig{FrontendURL: "https://cfg-frontend.example.com"},
		},
	}
	require.Equal(t, "https://cfg-frontend.example.com"+cbPath,
		hFallback.resolveWeChatOAuthCallbackURL(context.Background(), cSpoofed, cbPath))

	// Redirect path normalizer rejects ASCII tab, control chars, and backslashes.
	for _, bad := range []string{`/\evil.example`, "/\t/evil.example", "/\x00/evil.example", "//evil.example"} {
		require.Equal(t, wechatPaymentOAuthDefaultTo, normalizeWeChatPaymentRedirectPath(bad), "bad=%q", bad)
	}
}

func TestCompleteWeChatOAuthRegistration_IsolatesTenantsFromSyntheticEmailCollision(t *testing.T) {
	handler, client := newOAuthPendingFlowTestHandler(t, false)
	defer func() { _ = client.Close() }()
	ctx := context.Background()

	// Setup subsite 42 + 43 tenant service.
	sub42Tenant := &service.SubsiteTenant{
		ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub42-wx.example.test", DomainStatus: service.SubsiteDomainStatusActive,
	}
	subRepo := &handlerSecuritySubsiteRepo{
		stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{
				42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
				43: {ID: 43, OwnerUserID: 11, Status: service.SubsiteStatusActive, SiteName: "Sub43"},
			},
			domains: map[string]*service.SubsiteDomain{
				"sub42-wx.example.test": {ID: 1, SubsiteID: 42, Domain: "sub42-wx.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
				"sub43-wx.example.test": {ID: 2, SubsiteID: 43, Domain: "sub43-wx.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
			},
		},
	}
	subSvc := service.NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	handler.authService.SetSubsiteService(subSvc)
	handler.SetSubsiteServices(subSvc, nil)

	// Existing main-site user with unscoped synthetic email for subject "shared-wx-subj".
	mainUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: wechatSyntheticEmail("shared-wx-subj"), Username: "main_wx_user", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
	require.NoError(t, err)

	// Case A: Pending registration session on subsite 42 with unscoped synthetic email in ResolvedEmail
	// MUST isolate into wechat-sub42-shared-wx-subj@wechat-connect.invalid and create a new SubsiteID=42 user,
	// never logging into or adopting the main-site user.
	sub42Ctx := service.WithSubsiteTenant(ctx, sub42Tenant)
	sessA, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
		SessionToken:      "wechat-sub42-isolate-a",
		Intent:            oauthIntentLogin,
		ProviderType:      "wechat",
		ProviderKey:       "wechat:subsite:42",
		ProviderSubject:   testStrPtr("shared-wx-subj"),
		ResolvedEmail:     wechatSyntheticEmail("shared-wx-subj"),
		BrowserSessionKey: "wechat-sub42-browser-a",
		UpstreamIdentityClaims: map[string]any{
			"username": "wx_sub42_user",
			"subject":  "shared-wx-subj",
		},
		LocalFlowState: map[string]any{
			oauthSubsiteIDStateKey:     "42",
			oauthSubsiteDomainStateKey: "sub42-wx.example.test",
		},
		ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	})
	require.NoError(t, err)

	wA := httptest.NewRecorder()
	cA, _ := gin.CreateTestContext(wA)
	reqA := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
		bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
	reqA.Host = "sub42-wx.example.test"
	reqA.Header.Set("Content-Type", "application/json")
	reqA.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sessA.SessionToken)})
	reqA.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-sub42-browser-a")})
	cA.Request = reqA.WithContext(sub42Ctx)
	handler.CompleteWeChatOAuthRegistration(cA)

	require.Equal(t, http.StatusOK, wA.Code, wA.Body.String())
	respA := decodeJSONBody(t, wA)
	require.NotEmpty(t, respA["access_token"])

	sub42User, err := service.GetUserByExactEmailSQL(ctx, client, wechatSyntheticEmailForContext(sub42Ctx, "shared-wx-subj"))
	require.NoError(t, err)
	require.NotEqual(t, mainUser.ID, sub42User.ID)
	require.NotNil(t, sub42User.SubsiteID)
	require.Equal(t, int64(42), *sub42User.SubsiteID)

	mainBoundCount, err := service.CountAuthIdentitiesByUserID(ctx, client, mainUser.ID, "")
	require.NoError(t, err)
	require.Zero(t, mainBoundCount, "main-site user MUST NOT be bound to subsite 42 WeChat identity")

	// Case B: If a pending registration session's scoped synthetic email already belongs to an existing user
	// on subsite 42 (and session.TargetUserID == nil), CompleteWeChatOAuthRegistration MUST reject with 409
	// rather than silently logging in or binding identity without authentication.
	sessB, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
		SessionToken:      "wechat-sub42-conflict-b",
		Intent:            oauthIntentLogin,
		ProviderType:      "wechat",
		ProviderKey:       "wechat:subsite:42",
		ProviderSubject:   testStrPtr("shared-wx-subj-b"),
		ResolvedEmail:     wechatSyntheticEmailForContext(sub42Ctx, "shared-wx-subj"),
		BrowserSessionKey: "wechat-sub42-browser-b",
		UpstreamIdentityClaims: map[string]any{
			"username": "wx_sub42_user_b",
			"subject":  "shared-wx-subj",
		},
		LocalFlowState: map[string]any{
			oauthSubsiteIDStateKey:     "42",
			oauthSubsiteDomainStateKey: "sub42-wx.example.test",
		},
		ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	})
	require.NoError(t, err)

	wB := httptest.NewRecorder()
	cB, _ := gin.CreateTestContext(wB)
	reqB := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
		bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
	reqB.Host = "sub42-wx.example.test"
	reqB.Header.Set("Content-Type", "application/json")
	reqB.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sessB.SessionToken)})
	reqB.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-sub42-browser-b")})
	cB.Request = reqB.WithContext(sub42Ctx)
	handler.CompleteWeChatOAuthRegistration(cB)

	require.Equal(t, http.StatusConflict, wB.Code, wB.Body.String())
	require.NotContains(t, wB.Body.String(), `"access_token"`)
}

func TestCompleteWeChatOAuthRegistration_RollsBackNewUserOnBindingFailureAndRetriesCleanly(t *testing.T) {
	setupSubsite42 := func(t *testing.T, handler *AuthHandler) (*service.SubsiteService, *service.SubsiteOAuthBrokerService, *service.SubsiteTenant) {
		t.Helper()
		sub42Tenant := &service.SubsiteTenant{
			ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub42-retry.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		}
		subRepo := &handlerSecuritySubsiteRepo{
			stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
				subsites: map[int64]*service.Subsite{
					42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
				},
				domains: map[string]*service.SubsiteDomain{
					"sub42-retry.example.test": {ID: 1, SubsiteID: 42, Domain: "sub42-retry.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
				},
			},
		}
		subSvc := service.NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
		broker := service.NewSubsiteOAuthBrokerService(&stubHandlerTicketStore{tickets: map[string]*service.SubsiteOAuthTicket{}}, subSvc)
		handler.authService.SetSubsiteService(subSvc)
		handler.SetSubsiteServices(subSvc, broker)
		return subSvc, broker, sub42Tenant
	}

	t.Run("same_origin_adoption_failure_rolls_back_and_retries", func(t *testing.T) {
		handler, client := newWeChatOAuthTestHandler(t, true)
		defer func() { _ = client.Close() }()
		ctx := context.Background()
		_, _, sub42Tenant := setupSubsite42(t, handler)
		sub42Ctx := service.WithSubsiteTenant(ctx, sub42Tenant)

		redeemRepo := repository.NewRedeemCodeRepository(client)
		require.NoError(t, redeemRepo.Create(ctx, &service.RedeemCode{
			Code:   "invite-wx-retry-same",
			Type:   service.RedeemTypeInvitation,
			Status: service.StatusUnused,
		}))

		sess, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
			SessionToken:      "wechat-retry-same-origin-sess",
			Intent:            oauthIntentLogin,
			ProviderType:      "wechat",
			ProviderKey:       "wechat:subsite:42",
			ProviderSubject:   testStrPtr("wx-retry-subj-1"),
			ResolvedEmail:     wechatSyntheticEmailForContext(sub42Ctx, "wx-retry-subj-1"),
			BrowserSessionKey: "wechat-retry-browser-1",
			UpstreamIdentityClaims: map[string]any{
				"username": "wx_retry_user_1",
				"subject":  "wx-retry-subj-1",
			},
			LocalFlowState: map[string]any{
				oauthSubsiteIDStateKey:     "42",
				oauthSubsiteDomainStateKey: "sub42-retry.example.test",
			},
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		})
		require.NoError(t, err)

		var failFirstCreate atomic.Bool
		failFirstCreate.Store(true)
		t.Cleanup(service.SetAuthIdentityCreateHookForTest(func(_ context.Context, _ *service.AuthIdentity) error {
			if failFirstCreate.Swap(false) {
				return errors.New("transient db error during identity bind")
			}
			return nil
		}))

		// First attempt fails during AuthIdentity creation.
		w1 := httptest.NewRecorder()
		c1, _ := gin.CreateTestContext(w1)
		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"invite-wx-retry-same"}`))
		req1.Host = "sub42-retry.example.test"
		req1.Header.Set("Content-Type", "application/json")
		req1.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sess.SessionToken)})
		req1.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-retry-browser-1")})
		c1.Request = req1.WithContext(sub42Ctx)
		handler.CompleteWeChatOAuthRegistration(c1)

		require.Equal(t, http.StatusInternalServerError, w1.Code, w1.Body.String())
		require.NotContains(t, w1.Body.String(), `"access_token"`)
		require.False(t, failFirstCreate.Load(), "transient bind failure hook should have fired")

		userCountAfterFail, err := service.CountUsersSQL(ctx, client)
		require.NoError(t, err)
		require.Zero(t, userCountAfterFail, "newly created user must be rolled back when binding fails")

		restoredInvite, err := redeemRepo.GetByCode(ctx, "invite-wx-retry-same")
		require.NoError(t, err)
		require.Equal(t, service.StatusUnused, restoredInvite.Status, "invitation code must be restored after rollback")

		storedSess, err := service.GetPendingAuthSessionByID(ctx, client, sess.ID)
		require.NoError(t, err)
		require.Nil(t, storedSess.ConsumedAt, "pending session must remain unconsumed for retry")

		// Retry succeeds cleanly and leaves exactly 1 user in DB.
		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"invite-wx-retry-same"}`))
		req2.Host = "sub42-retry.example.test"
		req2.Header.Set("Content-Type", "application/json")
		req2.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sess.SessionToken)})
		req2.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-retry-browser-1")})
		c2.Request = req2.WithContext(sub42Ctx)
		handler.CompleteWeChatOAuthRegistration(c2)

		require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
		resp2 := decodeJSONBody(t, w2)
		require.NotEmpty(t, resp2["access_token"])

		userCountAfterRetry, err := service.CountUsersSQL(ctx, client)
		require.NoError(t, err)
		require.Equal(t, 1, userCountAfterRetry)

		createdUser, err := service.GetOnlyUserSQL(ctx, client)
		require.NoError(t, err)
		require.NotNil(t, createdUser.SubsiteID)
		require.Equal(t, int64(42), *createdUser.SubsiteID)

		boundCount, err := service.CountAuthIdentitiesByUserID(ctx, client, createdUser.ID, "")
		require.NoError(t, err)
		require.Equal(t, 1, boundCount)
	})

	t.Run("cross_origin_subsite_handoff_failure_rolls_back_and_retries", func(t *testing.T) {
		handler, client := newOAuthPendingFlowTestHandler(t, false)
		defer func() { _ = client.Close() }()
		ctx := context.Background()
		_, _, sub42Tenant := setupSubsite42(t, handler)
		sub42Ctx := service.WithSubsiteTenant(ctx, sub42Tenant)

		sess, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
			SessionToken:      "wechat-retry-handoff-sess",
			Intent:            oauthIntentLogin,
			ProviderType:      "wechat",
			ProviderKey:       "wechat:subsite:42",
			ProviderSubject:   testStrPtr("wx-retry-handoff-subj"),
			ResolvedEmail:     wechatSyntheticEmailForContext(sub42Ctx, "wx-retry-handoff-subj"),
			BrowserSessionKey: "wechat-retry-handoff-browser",
			UpstreamIdentityClaims: map[string]any{
				"username": "wx_handoff_user",
				"subject":  "wx-retry-handoff-subj",
			},
			LocalFlowState: map[string]any{
				oauthSubsiteIDStateKey:     "42",
				oauthSubsiteDomainStateKey: "sub42-retry.example.test",
			},
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		})
		require.NoError(t, err)

		var failFirstCreate atomic.Bool
		failFirstCreate.Store(true)
		t.Cleanup(service.SetAuthIdentityCreateHookForTest(func(_ context.Context, _ *service.AuthIdentity) error {
			if failFirstCreate.Swap(false) {
				return errors.New("transient db error during handoff identity bind")
			}
			return nil
		}))

		// First attempt on broker origin (no SubsiteTenant on c.Request.Context) fails during binding.
		w1 := httptest.NewRecorder()
		c1, _ := gin.CreateTestContext(w1)
		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
		req1.Host = "main.example.test"
		req1.Header.Set("Content-Type", "application/json")
		req1.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sess.SessionToken)})
		req1.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-retry-handoff-browser")})
		c1.Request = req1
		handler.CompleteWeChatOAuthRegistration(c1)

		require.Equal(t, http.StatusInternalServerError, w1.Code, w1.Body.String())
		userCountAfterFail, err := service.CountUsersSQL(ctx, client)
		require.NoError(t, err)
		require.Zero(t, userCountAfterFail)

		// Retry on broker origin succeeds with subsite handoff ticket and exactly 1 user.
		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
		req2.Host = "main.example.test"
		req2.Header.Set("Content-Type", "application/json")
		req2.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sess.SessionToken)})
		req2.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-retry-handoff-browser")})
		c2.Request = req2
		handler.CompleteWeChatOAuthRegistration(c2)

		require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
		resp2 := decodeJSONBody(t, w2)
		require.NotEmpty(t, resp2["subsite_ticket"])
		require.Empty(t, resp2["access_token"])

		userCountAfterRetry, err := service.CountUsersSQL(ctx, client)
		require.NoError(t, err)
		require.Equal(t, 1, userCountAfterRetry)

		createdUser, err := service.GetOnlyUserSQL(ctx, client)
		require.NoError(t, err)
		identities, err := service.ListAuthIdentitiesByUserID(ctx, client, createdUser.ID)
		require.NoError(t, err)
		require.Len(t, identities, 1)
		require.Equal(t, "wechat:subsite:42", identities[0].ProviderKey)
	})

	t.Run("concurrent_create_race_loser_does_not_rollback_winner_user", func(t *testing.T) {
		tokenCache := &recordingWeChatRefreshTokenCacheStub{}
		handler, client := newOAuthPendingFlowTestHandlerWithDependencies(t, oauthPendingFlowTestHandlerOptions{
			refreshTokenCache: tokenCache,
		})
		defer func() { _ = client.Close() }()
		ctx := context.Background()
		_, _, sub42Tenant := setupSubsite42(t, handler)
		sub42Ctx := service.WithSubsiteTenant(ctx, sub42Tenant)

		scopedEmail := wechatSyntheticEmailForContext(sub42Ctx, "wx-race-subj")
		sess, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
			SessionToken:      "wechat-race-loser-sess",
			Intent:            oauthIntentLogin,
			ProviderType:      "wechat",
			ProviderKey:       "wechat:subsite:42",
			ProviderSubject:   testStrPtr("wx-race-subj"),
			ResolvedEmail:     scopedEmail,
			BrowserSessionKey: "wechat-race-browser",
			UpstreamIdentityClaims: map[string]any{
				"username": "wx_race_loser",
				"subject":  "wx-race-subj",
			},
			LocalFlowState: map[string]any{
				oauthSubsiteIDStateKey:     "42",
				oauthSubsiteDomainStateKey: "sub42-retry.example.test",
			},
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		})
		require.NoError(t, err)

		// Simulate a concurrent winner creating the user right as the loser attempts User.Create,
		// so LoginOrRegisterOAuthWithTokenPairAndPromoCodeWithCreated recovers the winner user
		// with createdByThisCall == false.
		var winnerCreated atomic.Bool
		var winnerID atomic.Int64
		t.Cleanup(service.SetUserCreateHookForTest(func(_ context.Context, _ *service.User) error {
			if winnerCreated.CompareAndSwap(false, true) {
				winner, wErr := service.CreateUserSQL(ctx, client, &service.User{Email: scopedEmail, Username: "wx_race_winner", PasswordHash: "winner-hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
				if wErr != nil {
					return wErr
				}
				winnerID.Store(winner.ID)
				return service.ErrEmailExists
			}
			return nil
		}))

		// Force binding failure after LoginOrRegisterOAuthWithTokenPairAndPromoCodeWithCreated returns.
		var failBind atomic.Bool
		failBind.Store(true)
		t.Cleanup(service.SetAuthIdentityCreateHookForTest(func(_ context.Context, _ *service.AuthIdentity) error {
			if failBind.Swap(false) {
				return errors.New("transient db error during loser identity bind")
			}
			return nil
		}))

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
		req.Host = "sub42-retry.example.test"
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sess.SessionToken)})
		req.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-race-browser")})
		c.Request = req.WithContext(sub42Ctx)
		handler.CompleteWeChatOAuthRegistration(c)

		require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), `"access_token"`)
		require.True(t, winnerCreated.Load(), "concurrent winner create simulation must have triggered")
		require.False(t, failBind.Load(), "binding failure hook must have fired")

		// Losing request's refresh token must be revoked, while the winner's user MUST NOT be deleted.
		require.NotEmpty(t, tokenCache.storedHashes)
		require.Equal(t, tokenCache.storedHashes, tokenCache.deletedHashes)

		remainingUsers, err := service.ListAllUsersSQL(ctx, client)
		require.NoError(t, err)
		require.Len(t, remainingUsers, 1, "losing request must not roll back competing winner's user")
		require.Equal(t, winnerID.Load(), remainingUsers[0].ID)
		require.Equal(t, "wx_race_winner", remainingUsers[0].Username)
	})

	t.Run("reuses_orphaned_same_tenant_unbound_synthetic_user", func(t *testing.T) {
		handler, client := newOAuthPendingFlowTestHandler(t, false)
		defer func() { _ = client.Close() }()
		ctx := context.Background()
		_, _, sub42Tenant := setupSubsite42(t, handler)
		sub42Ctx := service.WithSubsiteTenant(ctx, sub42Tenant)

		orphanEmail := wechatSyntheticEmailForContext(sub42Ctx, "wx-orphan-subj")
		orphanUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: orphanEmail, Username: "wx_orphan_user", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
		require.NoError(t, err)

		sess, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
			SessionToken:      "wechat-orphan-adopt-sess",
			Intent:            oauthIntentLogin,
			ProviderType:      "wechat",
			ProviderKey:       "wechat:subsite:42",
			ProviderSubject:   testStrPtr("wx-orphan-subj"),
			ResolvedEmail:     orphanEmail,
			BrowserSessionKey: "wechat-orphan-browser",
			UpstreamIdentityClaims: map[string]any{
				"username": "wx_orphan_user",
				"subject":  "wx-orphan-subj",
			},
			LocalFlowState: map[string]any{
				oauthSubsiteIDStateKey:     "42",
				oauthSubsiteDomainStateKey: "sub42-retry.example.test",
			},
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		})
		require.NoError(t, err)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
		req.Host = "sub42-retry.example.test"
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sess.SessionToken)})
		req.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-orphan-browser")})
		c.Request = req.WithContext(sub42Ctx)
		handler.CompleteWeChatOAuthRegistration(c)

		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		resp := decodeJSONBody(t, w)
		require.NotEmpty(t, resp["access_token"])

		userCount, err := service.CountUsersSQL(ctx, client)
		require.NoError(t, err)
		require.Equal(t, 1, userCount)

		identities, err := service.ListAuthIdentitiesByUserID(ctx, client, orphanUser.ID)
		require.NoError(t, err)
		require.Len(t, identities, 1)
		require.Equal(t, "wechat:subsite:42", identities[0].ProviderKey)
	})
}

func TestCompleteWeChatOAuthRegistration_PreservesConflictForCrossTenantOrBoundOrAdminSyntheticEmail(t *testing.T) {
	setupSubsite42 := func(t *testing.T, handler *AuthHandler) *service.SubsiteTenant {
		t.Helper()
		sub42Tenant := &service.SubsiteTenant{
			ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub42-conflict.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		}
		subRepo := &handlerSecuritySubsiteRepo{
			stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
				subsites: map[int64]*service.Subsite{
					42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
				},
				domains: map[string]*service.SubsiteDomain{
					"sub42-conflict.example.test": {ID: 1, SubsiteID: 42, Domain: "sub42-conflict.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
				},
			},
		}
		subSvc := service.NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
		handler.authService.SetSubsiteService(subSvc)
		handler.SetSubsiteServices(subSvc, nil)
		return sub42Tenant
	}

	t.Run("cross_tenant_synthetic_email_returns_409", func(t *testing.T) {
		handler, client := newOAuthPendingFlowTestHandler(t, false)
		defer func() { _ = client.Close() }()
		ctx := context.Background()
		sub42Tenant := setupSubsite42(t, handler)
		sub42Ctx := service.WithSubsiteTenant(ctx, sub42Tenant)

		// User belongs to subsite 43, even though email matches subsite 42 synthetic email pattern.
		scopedEmail := wechatSyntheticEmailForContext(sub42Ctx, "cross-tenant-subj")
		crossTenantUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: scopedEmail, Username: "cross_tenant_wx", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](43)})
		require.NoError(t, err)

		sess, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
			SessionToken:      "wechat-cross-tenant-sess",
			Intent:            oauthIntentLogin,
			ProviderType:      "wechat",
			ProviderKey:       "wechat:subsite:42",
			ProviderSubject:   testStrPtr("cross-tenant-subj"),
			ResolvedEmail:     scopedEmail,
			BrowserSessionKey: "wechat-cross-tenant-browser",
			UpstreamIdentityClaims: map[string]any{
				"username": "wx_sub42_attacker",
				"subject":  "cross-tenant-subj",
			},
			LocalFlowState: map[string]any{
				oauthSubsiteIDStateKey:     "42",
				oauthSubsiteDomainStateKey: "sub42-conflict.example.test",
			},
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		})
		require.NoError(t, err)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
		req.Host = "sub42-conflict.example.test"
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sess.SessionToken)})
		req.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-cross-tenant-browser")})
		c.Request = req.WithContext(sub42Ctx)
		handler.CompleteWeChatOAuthRegistration(c)

		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "AUTH_IDENTITY_OWNERSHIP_CONFLICT")
		require.NotContains(t, w.Body.String(), `"access_token"`)

		boundCount, err := service.CountAuthIdentitiesByUserID(ctx, client, crossTenantUser.ID, "")
		require.NoError(t, err)
		require.Zero(t, boundCount)
	})

	t.Run("same_tenant_synthetic_email_with_bound_identity_returns_409", func(t *testing.T) {
		handler, client := newOAuthPendingFlowTestHandler(t, false)
		defer func() { _ = client.Close() }()
		ctx := context.Background()
		sub42Tenant := setupSubsite42(t, handler)
		sub42Ctx := service.WithSubsiteTenant(ctx, sub42Tenant)

		scopedEmail := wechatSyntheticEmailForContext(sub42Ctx, "already-bound-subj")
		boundUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: scopedEmail, Username: "bound_sub42_user", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
		require.NoError(t, err)

		_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
			UserID:          boundUser.ID,
			ProviderType:    "oidc",
			ProviderKey:     "oidc:subsite:42",
			ProviderSubject: testStrPtr("other-oidc-subj"),
		})
		require.NoError(t, err)

		sess, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
			SessionToken:      "wechat-bound-conflict-sess",
			Intent:            oauthIntentLogin,
			ProviderType:      "wechat",
			ProviderKey:       "wechat:subsite:42",
			ProviderSubject:   testStrPtr("already-bound-subj"),
			ResolvedEmail:     scopedEmail,
			BrowserSessionKey: "wechat-bound-conflict-browser",
			UpstreamIdentityClaims: map[string]any{
				"username": "wx_bound_conflict",
				"subject":  "already-bound-subj",
			},
			LocalFlowState: map[string]any{
				oauthSubsiteIDStateKey:     "42",
				oauthSubsiteDomainStateKey: "sub42-conflict.example.test",
			},
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		})
		require.NoError(t, err)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
		req.Host = "sub42-conflict.example.test"
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sess.SessionToken)})
		req.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-bound-conflict-browser")})
		c.Request = req.WithContext(sub42Ctx)
		handler.CompleteWeChatOAuthRegistration(c)

		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "AUTH_IDENTITY_OWNERSHIP_CONFLICT")
		require.NotContains(t, w.Body.String(), `"access_token"`)
	})

	t.Run("same_tenant_admin_synthetic_email_returns_409", func(t *testing.T) {
		handler, client := newOAuthPendingFlowTestHandler(t, false)
		defer func() { _ = client.Close() }()
		ctx := context.Background()
		sub42Tenant := setupSubsite42(t, handler)
		sub42Ctx := service.WithSubsiteTenant(ctx, sub42Tenant)

		scopedEmail := wechatSyntheticEmailForContext(sub42Ctx, "admin-subj")
		_, err := service.CreateUserSQL(ctx, client, &service.User{Email: scopedEmail, Username: "sub42_admin_user", PasswordHash: "hash", Role: service.RoleAdmin, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
		require.NoError(t, err)

		sess, err := service.CreatePendingAuthSession(ctx, client, &service.PendingAuthSession{
			SessionToken:      "wechat-admin-conflict-sess",
			Intent:            oauthIntentLogin,
			ProviderType:      "wechat",
			ProviderKey:       "wechat:subsite:42",
			ProviderSubject:   testStrPtr("admin-subj"),
			ResolvedEmail:     scopedEmail,
			BrowserSessionKey: "wechat-admin-conflict-browser",
			UpstreamIdentityClaims: map[string]any{
				"username": "wx_admin_conflict",
				"subject":  "admin-subj",
			},
			LocalFlowState: map[string]any{
				oauthSubsiteIDStateKey:     "42",
				oauthSubsiteDomainStateKey: "sub42-conflict.example.test",
			},
			ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
		})
		require.NoError(t, err)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/oauth/wechat/complete-registration",
			bytes.NewBufferString(`{"invitation_code":"invite-1"}`))
		req.Host = "sub42-conflict.example.test"
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: oauthPendingSessionCookieName, Value: encodeCookieValue(sess.SessionToken)})
		req.AddCookie(&http.Cookie{Name: oauthPendingBrowserCookieName, Value: encodeCookieValue("wechat-admin-conflict-browser")})
		c.Request = req.WithContext(sub42Ctx)
		handler.CompleteWeChatOAuthRegistration(c)

		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "AUTH_IDENTITY_OWNERSHIP_CONFLICT")
		require.NotContains(t, w.Body.String(), `"access_token"`)
	})
}

type recordingWeChatRefreshTokenCacheStub struct {
	wechatOAuthRefreshTokenCacheStub
	mu            sync.Mutex
	storedHashes  []string
	deletedHashes []string
}

func (s *recordingWeChatRefreshTokenCacheStub) StoreRefreshToken(_ context.Context, tokenHash string, _ *service.RefreshTokenData, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.storedHashes = append(s.storedHashes, tokenHash)
	return nil
}

func (s *recordingWeChatRefreshTokenCacheStub) DeleteRefreshToken(_ context.Context, tokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletedHashes = append(s.deletedHashes, tokenHash)
	return nil
}

func TestWeChatOAuthCallbackBind_SameTenantLegacyOwnershipIsolation(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"access_token":"wechat-access","openid":"openid-123","unionid":"union-456","scope":"snsapi_login"}`))
		case strings.Contains(r.URL.Path, "/sns/userinfo"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"openid":"openid-123","unionid":"union-456","nickname":"Legacy Nick","headimgurl":"https://cdn.example/legacy.png"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	wechatOAuthAccessTokenURL = upstream.URL + "/sns/oauth2/access_token"
	wechatOAuthUserInfoURL = upstream.URL + "/sns/userinfo"

	setupSub42Handler := func(t *testing.T) (*AuthHandler, *dbent.Client, *service.SubsiteTenant) {
		t.Helper()
		handler, client := newWeChatOAuthTestHandler(t, false)
		sub42Tenant := &service.SubsiteTenant{
			ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, Domain: "sub42-bind.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		}
		subRepo := &handlerSecuritySubsiteRepo{
			stubHandlerSubsiteRepo: &stubHandlerSubsiteRepo{
				subsites: map[int64]*service.Subsite{
					42: {ID: 42, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Sub42"},
					43: {ID: 43, OwnerUserID: 11, Status: service.SubsiteStatusActive, SiteName: "Sub43"},
				},
				domains: map[string]*service.SubsiteDomain{
					"sub42-bind.example.test": {ID: 1, SubsiteID: 42, Domain: "sub42-bind.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
					"sub43-bind.example.test": {ID: 2, SubsiteID: 43, Domain: "sub43-bind.example.test", Status: service.SubsiteDomainStatusActive, IsPrimary: true},
				},
			},
		}
		subSvc := service.NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
		secSvc := service.NewSubsiteSecurityService(newHandlerStubSubsiteSecurityRepo(), subSvc, nil, nil, nil)
		_, secErr := secSvc.UpdateOAuthConfig(context.Background(), 42, 10, map[string]service.SubsiteOAuthProviderUpdateInput{
			service.SubsiteOAuthProviderWeChat: {Mode: service.SubsiteOAuthModeInheritPlatform},
		}, "127.0.0.1")
		require.NoError(t, secErr)
		handler.settingSvc.SetSubsiteSecurityReader(secSvc)
		handler.authService.SetSubsiteService(subSvc)
		handler.SetSubsiteServices(subSvc, nil)
		return handler, client, sub42Tenant
	}

	runSub42BindCallback := func(t *testing.T, handler *AuthHandler, sub42Tenant *service.SubsiteTenant, actorUserID int64) *httptest.ResponseRecorder {
		t.Helper()
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/wechat/callback?code=wechat-code&state=state-123", nil)
		req.Host = "main.example.test"
		stateVal := buildBoundOAuthStateCookieValue("wechat", "state-123", sub42Tenant, handler.oauthBindCookieSecret())
		req.AddCookie(encodedCookie(wechatOAuthStateCookieName, stateVal))
		req.AddCookie(encodedCookie(wechatOAuthRedirectCookieName, "/dashboard"))
		req.AddCookie(encodedCookie(wechatOAuthIntentCookieName, wechatOAuthIntentBind))
		req.AddCookie(encodedCookie(wechatOAuthModeCookieName, "open"))
		req.AddCookie(encodedCookie(wechatOAuthBindUserCookieName, buildEncodedOAuthBindUserCookie(t, actorUserID, handler.oauthBindCookieSecret())))
		req.AddCookie(encodedCookie(oauthPendingBrowserCookieName, "browser-123"))
		c.Request = req
		handler.WeChatOAuthCallback(c)
		return recorder
	}

	t.Run("same_tenant_legacy_identity_owner_blocks_other_user", func(t *testing.T) {
		handler, client, sub42Tenant := setupSub42Handler(t)
		defer func() { _ = client.Close() }()
		ctx := context.Background()

		owner, err := service.CreateUserSQL(ctx, client, &service.User{Email: "sub42-owner@example.com", Username: "sub42_owner", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
		require.NoError(t, err)

		other, err := service.CreateUserSQL(ctx, client, &service.User{Email: "sub42-other@example.com", Username: "sub42_other", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
		require.NoError(t, err)

		_, err = service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
			UserID:          owner.ID,
			ProviderType:    "wechat",
			ProviderKey:     wechatOAuthProviderKey,
			ProviderSubject: testStrPtr("union-456"),
		})
		require.NoError(t, err)

		rec := runSub42BindCallback(t, handler, sub42Tenant, other.ID)
		require.Equal(t, http.StatusFound, rec.Code)
		require.Nil(t, findCookie(rec.Result().Cookies(), oauthPendingSessionCookieName))
		assertOAuthRedirectError(t, rec.Header().Get("Location"), "ownership_conflict", "AUTH_IDENTITY_OWNERSHIP_CONFLICT")
	})

	t.Run("same_tenant_legacy_channel_owner_blocks_other_user", func(t *testing.T) {
		handler, client, sub42Tenant := setupSub42Handler(t)
		defer func() { _ = client.Close() }()
		ctx := context.Background()

		owner, err := service.CreateUserSQL(ctx, client, &service.User{Email: "sub42-ch-owner@example.com", Username: "sub42_ch_owner", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
		require.NoError(t, err)

		other, err := service.CreateUserSQL(ctx, client, &service.User{Email: "sub42-ch-other@example.com", Username: "sub42_ch_other", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
		require.NoError(t, err)

		ownerID, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
			UserID:          owner.ID,
			ProviderType:    "wechat",
			ProviderKey:     wechatOAuthProviderKey,
			ProviderSubject: testStrPtr("union-different"),
		})
		require.NoError(t, err)

		_, err = service.CreateAuthIdentityChannel(ctx, client, &service.AuthIdentityChannel{
			IdentityID:     ownerID.ID,
			ProviderType:   "wechat",
			ProviderKey:    wechatOAuthProviderKey,
			Channel:        "open",
			ChannelAppID:   "wx-open-app",
			ChannelSubject: testStrPtr("openid-123"),
		})
		require.NoError(t, err)

		rec := runSub42BindCallback(t, handler, sub42Tenant, other.ID)
		require.Equal(t, http.StatusFound, rec.Code)
		require.Nil(t, findCookie(rec.Result().Cookies(), oauthPendingSessionCookieName))
		assertOAuthRedirectError(t, rec.Header().Get("Location"), "ownership_conflict", "AUTH_IDENTITY_CHANNEL_OWNERSHIP_CONFLICT")
	})

	t.Run("cross_tenant_legacy_owner_does_not_block_subsite_bind", func(t *testing.T) {
		handler, client, sub42Tenant := setupSub42Handler(t)
		defer func() { _ = client.Close() }()
		ctx := context.Background()

		mainOwner, err := service.CreateUserSQL(ctx, client, &service.User{Email: "main-owner@example.com", Username: "main_owner", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive})
		require.NoError(t, err)

		sub43Owner, err := service.CreateUserSQL(ctx, client, &service.User{Email: "sub43-owner@example.com", Username: "sub43_owner", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](43)})
		require.NoError(t, err)

		sub42Actor, err := service.CreateUserSQL(ctx, client, &service.User{Email: "sub42-actor@example.com", Username: "sub42_actor", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
		require.NoError(t, err)

		for _, entry := range []struct {
			user        *service.User
			providerKey string
		}{
			{mainOwner, wechatOAuthProviderKey},
			{sub43Owner, wechatOAuthLegacyProviderKey},
		} {
			idRow, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
				UserID:          entry.user.ID,
				ProviderType:    "wechat",
				ProviderKey:     entry.providerKey,
				ProviderSubject: testStrPtr("union-456"),
			})
			require.NoError(t, err)
			_, err = service.CreateAuthIdentityChannel(ctx, client, &service.AuthIdentityChannel{
				IdentityID:     idRow.ID,
				ProviderType:   "wechat",
				ProviderKey:    entry.providerKey,
				Channel:        "open",
				ChannelAppID:   "wx-open-app",
				ChannelSubject: testStrPtr("openid-123"),
			})
			require.NoError(t, err)
		}

		rec := runSub42BindCallback(t, handler, sub42Tenant, sub42Actor.ID)
		require.Equal(t, http.StatusFound, rec.Code)
		require.Equal(t, "/auth/wechat/callback", rec.Header().Get("Location"))
		sessCookie := findCookie(rec.Result().Cookies(), oauthPendingSessionCookieName)
		require.NotNil(t, sessCookie)

		sess, err := service.GetPendingAuthSessionByToken(ctx, client, decodeCookieValueForTest(t, sessCookie.Value))
		require.NoError(t, err)
		require.Equal(t, "wechat:subsite:42", sess.ProviderKey)
		require.NotNil(t, sess.TargetUserID)
		require.Equal(t, sub42Actor.ID, *sess.TargetUserID)
	})

	t.Run("same_tenant_legacy_owner_can_rebind_own_identity", func(t *testing.T) {
		handler, client, sub42Tenant := setupSub42Handler(t)
		defer func() { _ = client.Close() }()
		ctx := context.Background()

		owner, err := service.CreateUserSQL(ctx, client, &service.User{Email: "sub42-self@example.com", Username: "sub42_self", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: service.UserPtr[int64](42)})
		require.NoError(t, err)

		idRow, err := service.CreateAuthIdentity(ctx, client, &service.AuthIdentity{
			UserID:          owner.ID,
			ProviderType:    "wechat",
			ProviderKey:     wechatOAuthProviderKey,
			ProviderSubject: testStrPtr("union-456"),
		})
		require.NoError(t, err)
		_, err = service.CreateAuthIdentityChannel(ctx, client, &service.AuthIdentityChannel{
			IdentityID:     idRow.ID,
			ProviderType:   "wechat",
			ProviderKey:    wechatOAuthProviderKey,
			Channel:        "open",
			ChannelAppID:   "wx-open-app",
			ChannelSubject: testStrPtr("openid-123"),
		})
		require.NoError(t, err)

		rec := runSub42BindCallback(t, handler, sub42Tenant, owner.ID)
		require.Equal(t, http.StatusFound, rec.Code)
		require.Equal(t, "/auth/wechat/callback", rec.Header().Get("Location"))
		sessCookie := findCookie(rec.Result().Cookies(), oauthPendingSessionCookieName)
		require.NotNil(t, sessCookie)

		sess, err := service.GetPendingAuthSessionByToken(ctx, client, decodeCookieValueForTest(t, sessCookie.Value))
		require.NoError(t, err)
		require.Equal(t, "wechat:subsite:42", sess.ProviderKey)
		require.NotNil(t, sess.TargetUserID)
		require.Equal(t, owner.ID, *sess.TargetUserID)
	})
}

func testCountAuthIdentityChannelsWhere(ctx context.Context, exec service.AuthIdentitySQLExecutor, where string, args ...any) (int, error) {
	if where == "" {
		return testQueryCount(ctx, exec, `SELECT COUNT(*) FROM auth_identity_channels`, args...)
	}
	return testQueryCount(ctx, exec, fmt.Sprintf(`SELECT COUNT(*) FROM auth_identity_channels WHERE %s`, where), args...)
}
