//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type failingPublicSecurityReader struct {
	SubsiteSecurityReader
	pub *SubsitePublicSecurity
	err error
}

func (f *failingPublicSecurityReader) GetPublicSecurity(_ context.Context, _ int64) (*SubsitePublicSecurity, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.pub, nil
}

func TestSettingService_GetPublicSettings_SubsiteOAuth6ProviderMatrixAndFailClosed(t *testing.T) {
	ctx := context.Background()
	platformSettings := map[string]string{
		SettingKeyFrontendURL:                 "https://main.example.test",
		SettingKeySiteName:                    "Main Platform",
		SettingKeyGitHubOAuthEnabled:          "true",
		SettingKeyGitHubOAuthClientID:         "plat-gh-id",
		SettingKeyGitHubOAuthClientSecret:     "plat-gh-sec",
		SettingKeyGoogleOAuthEnabled:          "true",
		SettingKeyGoogleOAuthClientID:         "plat-gg-id",
		SettingKeyGoogleOAuthClientSecret:     "plat-gg-sec",
		SettingKeyLinuxDoConnectEnabled:       "true",
		SettingKeyLinuxDoConnectClientID:      "plat-ld-id",
		SettingKeyLinuxDoConnectClientSecret:  "plat-ld-sec",
		SettingKeyWeChatConnectEnabled:        "true",
		SettingKeyWeChatConnectOpenEnabled:    "true",
		SettingKeyWeChatConnectMPEnabled:      "true",
		SettingKeyWeChatConnectOpenAppID:      "plat-wx-open-id",
		SettingKeyWeChatConnectOpenAppSecret:  "plat-wx-open-sec",
		SettingKeyWeChatConnectMPAppID:        "plat-wx-mp-id",
		SettingKeyWeChatConnectMPAppSecret:    "plat-wx-mp-sec",
		SettingKeyDingTalkConnectEnabled:      "true",
		SettingKeyDingTalkConnectClientID:     "plat-dt-id",
		SettingKeyDingTalkConnectClientSecret: "plat-dt-sec",
	}

	cfg := &config.Config{
		Totp: config.TotpConfig{
			EncryptionKey:           "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			EncryptionKeyConfigured: true,
		},
		OIDC: config.OIDCConnectConfig{
			Enabled:      true,
			ProviderName: "Platform SSO",
			ClientID:     "plat-oidc-id",
			ClientSecret: "plat-oidc-sec",
			IssuerURL:    "https://sso.platform.example.test",
			AuthorizeURL: "https://sso.platform.example.test/authorize",
			TokenURL:     "https://sso.platform.example.test/token",
			UserInfoURL:  "https://sso.platform.example.test/userinfo",
			JWKSURL:      "https://sso.platform.example.test/jwks",
		},
	}

	secRepo := newStubSubsiteSecurityRepo()
	subRepo := &secAuditCaptureRepo{
		subsites: map[int64]*Subsite{
			10: {ID: 10, OwnerUserID: 500, Status: SubsiteStatusActive, SiteName: "Sub Ten"},
		},
		domains: map[int64]string{
			10: "sub10.example.test",
		},
	}
	subSvc := NewSubsiteService(subRepo, cfg, nil, nil, nil, nil)
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	settingSvc := NewSettingService(&settingRepoStub{values: platformSettings}, cfg)
	settingSvc.SetSubsiteSecurityReader(secSvc)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           10,
		OwnerUserID:  500,
		Status:       SubsiteStatusActive,
		Domain:       "sub10.example.test",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "Sub Ten",
	})

	// 1. Default (no config saved -> all disabled, never inherit main-site OAuth by default)
	pub, err := settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, pub.GitHubOAuthEnabled)
	require.False(t, pub.GoogleOAuthEnabled)
	require.False(t, pub.LinuxDoOAuthEnabled)
	require.False(t, pub.OIDCOAuthEnabled)
	require.Empty(t, pub.OIDCOAuthProviderName)
	require.False(t, pub.WeChatOAuthEnabled)
	require.False(t, pub.WeChatOAuthOpenEnabled)
	require.False(t, pub.WeChatOAuthMPEnabled)
	require.False(t, pub.WeChatOAuthMobileEnabled)
	require.False(t, pub.DingTalkOAuthEnabled)
	require.Empty(t, pub.OAuthBrokerOrigin)
	require.Empty(t, pub.OAuthCustomProviders)

	// 2. Mixed: github=custom, google=disabled, linuxdo=inherit_platform, oidc=custom(subsite name), wechat=custom(open only), dingtalk=disabled
	_, err = secSvc.UpdateOAuthConfig(ctx, 10, 500, map[string]SubsiteOAuthProviderUpdateInput{
		SubsiteOAuthProviderGitHub: {
			Mode:         SubsiteOAuthModeCustom,
			ClientID:     "sub-gh-id",
			ClientSecret: "sub-gh-secret",
		},
		SubsiteOAuthProviderGoogle: {
			Mode: SubsiteOAuthModeDisabled,
		},
		SubsiteOAuthProviderLinuxDo: {
			Mode: SubsiteOAuthModeInheritPlatform,
		},
		SubsiteOAuthProviderOIDC: {
			Mode:         SubsiteOAuthModeCustom,
			ProviderName: "SubTen Okta",
			ClientID:     "sub-oidc-id",
			ClientSecret: "sub-oidc-sec",
			Scopes:       "openid email profile",
			IssuerURL:    "https://idp.sub10.example.test",
			AuthorizeURL: "https://idp.sub10.example.test/authorize",
			TokenURL:     "https://idp.sub10.example.test/token",
			UserInfoURL:  "https://idp.sub10.example.test/userinfo",
			JWKSURL:      "https://idp.sub10.example.test/jwks",
		},
		SubsiteOAuthProviderWeChat: {
			Mode:          SubsiteOAuthModeCustom,
			OpenEnabled:   true,
			OpenAppID:     "sub-wx-open-id",
			OpenAppSecret: "sub-wx-open-sec",
			MPEnabled:     false,
		},
		SubsiteOAuthProviderDingTalk: {
			Mode: SubsiteOAuthModeDisabled,
		},
	}, "198.51.100.2")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	pub, err = settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.True(t, pub.GitHubOAuthEnabled)
	require.False(t, pub.GoogleOAuthEnabled)
	require.True(t, pub.LinuxDoOAuthEnabled)
	require.True(t, pub.OIDCOAuthEnabled)
	require.Equal(t, "SubTen Okta", pub.OIDCOAuthProviderName)
	require.True(t, pub.WeChatOAuthEnabled)
	require.True(t, pub.WeChatOAuthOpenEnabled)
	require.False(t, pub.WeChatOAuthMPEnabled)
	require.False(t, pub.WeChatOAuthMobileEnabled)
	require.False(t, pub.DingTalkOAuthEnabled)
	require.Equal(t, "https://main.example.test", pub.OAuthBrokerOrigin)
	require.ElementsMatch(t, []string{"github", "oidc", "wechat"}, pub.OAuthProviders)
	require.Nil(t, pub.OAuthCustomProviders)

	injAny, err := settingSvc.GetPublicSettingsForInjection(subCtx)
	require.NoError(t, err)
	inj := mustType[*PublicSettingsInjectionPayload](t, injAny)
	require.ElementsMatch(t, []string{"github", "oidc", "wechat"}, inj.OAuthProviders)
	require.Nil(t, inj.OAuthCustomProviders)
	require.Equal(t, "SubTen Okta", inj.OIDCOAuthProviderName)
	require.False(t, inj.GoogleOAuthEnabled)

	// 3. When NO provider uses inherit_platform (switch linuxdo -> disabled), OAuthBrokerOrigin is cleared
	_, err = secSvc.UpdateOAuthConfig(ctx, 10, 500, map[string]SubsiteOAuthProviderUpdateInput{
		SubsiteOAuthProviderLinuxDo: {Mode: SubsiteOAuthModeDisabled},
	}, "198.51.100.2")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	pub, err = settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, pub.LinuxDoOAuthEnabled)
	require.Empty(t, pub.OAuthBrokerOrigin)
	require.ElementsMatch(t, []string{"github", "oidc", "wechat"}, pub.OAuthProviders)
	require.Nil(t, pub.OAuthCustomProviders)

	// 4. Super-admin disables all OAuth -> all flags false, OAuthBrokerOrigin empty, OAuthProviders nil
	_, err = secSvc.AdminResetOrDisableSecurity(ctx, 10, 1, SubsiteSecurityScopeOAuth, SubsiteSecurityAdminActionDisable, "policy violation", "198.51.100.99")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	pub, err = settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, pub.GitHubOAuthEnabled)
	require.False(t, pub.GoogleOAuthEnabled)
	require.False(t, pub.LinuxDoOAuthEnabled)
	require.False(t, pub.OIDCOAuthEnabled)
	require.False(t, pub.WeChatOAuthEnabled)
	require.False(t, pub.WeChatOAuthOpenEnabled)
	require.False(t, pub.WeChatOAuthMPEnabled)
	require.False(t, pub.DingTalkOAuthEnabled)
	require.Empty(t, pub.OAuthBrokerOrigin)
	require.Nil(t, pub.OAuthProviders)
	require.Nil(t, pub.OAuthCustomProviders)

	injAny, err = settingSvc.GetPublicSettingsForInjection(subCtx)
	require.NoError(t, err)
	inj = mustType[*PublicSettingsInjectionPayload](t, injAny)
	require.False(t, inj.GitHubOAuthEnabled)
	require.Empty(t, inj.OAuthBrokerOrigin)
	require.Nil(t, inj.OAuthProviders)
	require.Nil(t, inj.OAuthCustomProviders)

	// 5. Incomplete custom provider (Ready=false) is NOT advertised as enabled or in OAuthProviders;
	// and reader error fails closed.
	settingSvc.SetSubsiteSecurityReader(&failingPublicSecurityReader{
		pub: &SubsitePublicSecurity{
			OAuthProviders: map[string]SubsitePublicOAuthProvider{
				SubsiteOAuthProviderGitHub: {Mode: SubsiteOAuthModeCustom, Ready: false},
			},
		},
	})
	pub, err = settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, pub.GitHubOAuthEnabled)
	require.Empty(t, pub.OAuthProviders)
	require.Empty(t, pub.OAuthCustomProviders)

	settingSvc.SetSubsiteSecurityReader(&failingPublicSecurityReader{err: errors.New("db down")})
	pub, err = settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, pub.GitHubOAuthEnabled)
	require.False(t, pub.OIDCOAuthEnabled)
	require.Empty(t, pub.OAuthBrokerOrigin)
	require.Nil(t, pub.OAuthProviders)
	require.Nil(t, pub.OAuthCustomProviders)
}

func TestSettingService_SubsiteOAuthConfigResolutionAndWeChatPayIsolation(t *testing.T) {
	t.Cleanup(SetAdminOutboundAllowPrivateForTest(true))
	ctx := context.Background()

	platformSettings := map[string]string{
		SettingKeyFrontendURL:                 "https://main.example.test",
		SettingKeyGitHubOAuthEnabled:          "true",
		SettingKeyGitHubOAuthClientID:         "plat-gh-id",
		SettingKeyGitHubOAuthClientSecret:     "plat-gh-sec",
		SettingKeyGoogleOAuthEnabled:          "true",
		SettingKeyGoogleOAuthClientID:         "plat-gg-id",
		SettingKeyGoogleOAuthClientSecret:     "plat-gg-sec",
		SettingKeyLinuxDoConnectEnabled:       "true",
		SettingKeyLinuxDoConnectClientID:      "plat-ld-id",
		SettingKeyLinuxDoConnectClientSecret:  "plat-ld-sec",
		SettingKeyWeChatConnectEnabled:        "true",
		SettingKeyWeChatConnectMPEnabled:      "true",
		SettingKeyWeChatConnectMPAppID:        "plat-wx-pay-mp-id",
		SettingKeyWeChatConnectMPAppSecret:    "plat-wx-pay-mp-secret",
		SettingKeyDingTalkConnectEnabled:      "true",
		SettingKeyDingTalkConnectClientID:     "plat-dt-id",
		SettingKeyDingTalkConnectClientSecret: "plat-dt-sec",
	}

	cfg := &config.Config{
		Totp: config.TotpConfig{
			EncryptionKey:           "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			EncryptionKeyConfigured: true,
		},
	}

	secRepo := newStubSubsiteSecurityRepo()
	subRepo := &secAuditCaptureRepo{
		subsites: map[int64]*Subsite{
			20: {ID: 20, OwnerUserID: 600, Status: SubsiteStatusActive, SiteName: "Sub Twenty"},
		},
		domains: map[int64]string{
			20: "sub20.example.test",
		},
	}
	subSvc := NewSubsiteService(subRepo, cfg, nil, nil, nil, nil)
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	settingSvc := NewSettingService(&settingRepoStub{values: platformSettings}, cfg)
	settingSvc.SetSubsiteSecurityReader(secSvc)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           20,
		OwnerUserID:  600,
		Status:       SubsiteStatusActive,
		Domain:       "sub20.example.test",
		DomainStatus: SubsiteDomainStatusActive,
	})

	_, err := secSvc.UpdateOAuthConfig(ctx, 20, 600, map[string]SubsiteOAuthProviderUpdateInput{
		SubsiteOAuthProviderGitHub: {
			Mode:         SubsiteOAuthModeCustom,
			ClientID:     "sub20-gh-id",
			ClientSecret: "sub20-gh-sec",
			Scopes:       "read:user user:email",
		},
		SubsiteOAuthProviderGoogle: {
			Mode: SubsiteOAuthModeInheritPlatform,
		},
		SubsiteOAuthProviderLinuxDo: {
			Mode:         SubsiteOAuthModeCustom,
			ClientID:     "sub20-ld-id",
			ClientSecret: "sub20-ld-sec",
		},
		SubsiteOAuthProviderOIDC: {
			Mode:         SubsiteOAuthModeCustom,
			ProviderName: "Sub20 IdP",
			ClientID:     "sub20-oidc-id",
			ClientSecret: "sub20-oidc-sec",
			Scopes:       "openid email profile",
			IssuerURL:    "https://idp.sub20.example.test",
			AuthorizeURL: "https://idp.sub20.example.test/authorize",
			TokenURL:     "https://idp.sub20.example.test/token",
			UserInfoURL:  "https://idp.sub20.example.test/userinfo",
			JWKSURL:      "https://idp.sub20.example.test/jwks",
		},
		SubsiteOAuthProviderWeChat: {
			Mode: SubsiteOAuthModeDisabled,
		},
		SubsiteOAuthProviderDingTalk: {
			Mode:         SubsiteOAuthModeCustom,
			ClientID:     "sub20-dt-id",
			ClientSecret: "sub20-dt-sec",
		},
	}, "198.51.100.3")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	// 1. Custom configs force subsite domain RedirectURL & relative FrontendRedirectURL
	ghCfg, err := settingSvc.GetEmailOAuthProviderConfig(subCtx, "github")
	require.NoError(t, err)
	require.Equal(t, "sub20-gh-id", ghCfg.ClientID)
	require.Equal(t, "sub20-gh-sec", ghCfg.ClientSecret)
	require.Equal(t, "https://sub20.example.test/api/v1/auth/oauth/github/callback", ghCfg.RedirectURL)
	require.Equal(t, defaultGitHubOAuthFrontend, ghCfg.FrontendRedirectURL)

	ldCfg, err := settingSvc.GetLinuxDoConnectOAuthConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "sub20-ld-id", ldCfg.ClientID)
	require.Equal(t, "https://sub20.example.test/api/v1/auth/oauth/linuxdo/callback", ldCfg.RedirectURL)

	dtCfg, err := settingSvc.GetDingTalkConnectOAuthConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "sub20-dt-id", dtCfg.ClientID)
	require.Equal(t, "https://sub20.example.test/api/v1/auth/oauth/dingtalk/callback", dtCfg.RedirectURL)

	oidcCfg, err := settingSvc.GetOIDCConnectOAuthConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "Sub20 IdP", oidcCfg.ProviderName)
	require.Equal(t, "https://sub20.example.test/api/v1/auth/oauth/oidc/callback", oidcCfg.RedirectURL)

	// 2. inherit_platform on subsite direct call returns 400 OAUTH_BROKER_REQUIRED
	_, err = settingSvc.GetEmailOAuthProviderConfig(subCtx, "google")
	require.Error(t, err)
	require.Equal(t, 400, infraerrors.Code(err))
	require.Equal(t, "OAUTH_BROKER_REQUIRED", infraerrors.Reason(err))

	// 3. disabled on subsite returns 404 OAUTH_DISABLED
	_, err = settingSvc.GetWeChatConnectOAuthConfig(subCtx)
	require.Error(t, err)
	require.Equal(t, 404, infraerrors.Code(err))
	require.Equal(t, "OAUTH_DISABLED", infraerrors.Reason(err))

	// 4. WeChat Pay JSAPI isolation: GetPlatformWeChatConnectOAuthConfig ignores subsite disabled policy!
	payCfg, err := settingSvc.GetPlatformWeChatConnectOAuthConfig(subCtx)
	require.NoError(t, err)
	require.True(t, payCfg.MPEnabled)
	require.Equal(t, "plat-wx-pay-mp-id", payCfg.MPAppID)
	require.Equal(t, "plat-wx-pay-mp-secret", payCfg.MPAppSecret)

	// 5. Custom OIDC missing openid scope or unsafe private TokenURL is rejected
	SetAdminOutboundAllowPrivateForTest(false)
	secSvc.InvalidateLocalCache()
	stored, err := secRepo.GetBySubsiteID(ctx, 20)
	require.NoError(t, err)
	badOIDC := stored.OAuthConfigs[SubsiteOAuthProviderOIDC]
	badOIDC.IssuerURL = "https://1.1.1.1"
	badOIDC.AuthorizeURL = "https://1.1.1.1/authorize"
	badOIDC.TokenURL = "http://127.0.0.1:9999/token"
	badOIDC.UserInfoURL = "https://1.1.1.1/userinfo"
	badOIDC.JWKSURL = "https://1.1.1.1/jwks"
	stored.OAuthConfigs[SubsiteOAuthProviderOIDC] = badOIDC
	require.NoError(t, secRepo.Upsert(ctx, stored))
	secSvc.InvalidateLocalCache()

	_, err = settingSvc.GetOIDCConnectOAuthConfig(subCtx)
	require.Error(t, err)
	require.Equal(t, "OAUTH_CONFIG_INVALID", infraerrors.Reason(err))
	require.Contains(t, err.Error(), "token url invalid")

	SetAdminOutboundAllowPrivateForTest(true)
	badOIDC.TokenURL = "https://idp.sub20.example.test/token"
	badOIDC.Scopes = "email profile"
	stored.OAuthConfigs[SubsiteOAuthProviderOIDC] = badOIDC
	require.NoError(t, secRepo.Upsert(ctx, stored))
	secSvc.InvalidateLocalCache()

	_, err = settingSvc.GetOIDCConnectOAuthConfig(subCtx)
	require.Error(t, err)
	require.Equal(t, "OAUTH_CONFIG_INVALID", infraerrors.Reason(err))
}

func TestEnsureSubsiteAllowsUser_ForbidsAdminOnSubsiteAndAllowsRegularOrMainSite(t *testing.T) {
	ctx := context.Background()
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           30,
		Status:       SubsiteStatusActive,
		Domain:       "sub30.example.test",
		DomainStatus: SubsiteDomainStatusActive,
	})
	sub30ID := int64(30)
	sub99ID := int64(99)
	admin := &User{ID: 1, Email: "root@example.com", Role: RoleAdmin, Status: StatusActive}
	mainUser := &User{ID: 2, Email: "main@example.com", Role: RoleUser, Status: StatusActive}
	otherSubUser := &User{ID: 3, Email: "sub99@example.com", Role: RoleUser, Status: StatusActive, SubsiteID: &sub99ID}
	sub30User := &User{ID: 4, Email: "sub30@example.com", Role: RoleUser, Status: StatusActive, SubsiteID: &sub30ID}

	err := EnsureSubsiteAllowsUser(subCtx, admin)
	require.ErrorIs(t, err, ErrAdminSubsiteLoginForbidden)
	require.Equal(t, 403, infraerrors.Code(err))
	require.Equal(t, "ACCOUNT_LOGIN_FORBIDDEN", infraerrors.Reason(err))

	err = EnsureSubsiteAllowsUser(subCtx, mainUser)
	require.ErrorIs(t, err, ErrSubsiteMainAccountLoginForbidden)
	require.Equal(t, 403, infraerrors.Code(err))
	require.Equal(t, "INVALID_CREDENTIALS", infraerrors.Reason(err))

	err = EnsureSubsiteAllowsUser(subCtx, otherSubUser)
	require.ErrorIs(t, err, ErrSubsiteCrossTenantLoginForbidden)
	require.Equal(t, 403, infraerrors.Code(err))
	require.Equal(t, "INVALID_CREDENTIALS", infraerrors.Reason(err))

	require.NoError(t, EnsureSubsiteAllowsUser(subCtx, sub30User))
	require.NoError(t, EnsureSubsiteAllowsUser(ctx, admin))
	require.NoError(t, EnsureSubsiteAllowsUser(ctx, mainUser))
	require.NoError(t, EnsureSubsiteAllowsUser(ctx, sub30User))

	// Defense-in-depth inside AuthService.GenerateTokenPairForSession
	cfg := &config.Config{}
	cfg.JWT.Secret = "test-jwt-secret-32bytes-long!!!"
	cfg.JWT.AccessTokenExpireMinutes = 60
	authSvc := NewAuthService(nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	_, err = authSvc.GenerateTokenPairForSession(subCtx, admin, "sid-1", time.Now())
	require.ErrorIs(t, err, ErrAdminSubsiteLoginForbidden)
	_, err = authSvc.GenerateTokenPairForSession(subCtx, mainUser, "sid-2", time.Now())
	require.ErrorIs(t, err, ErrSubsiteMainAccountLoginForbidden)
	_, err = authSvc.GenerateTokenPairForSession(subCtx, otherSubUser, "sid-3", time.Now())
	require.ErrorIs(t, err, ErrSubsiteCrossTenantLoginForbidden)
}

func TestSubsiteOIDC_ValidateIDTokenFalseResolvesUserInfoOrRejects(t *testing.T) {
	ctx := context.Background()
	restore := SetAdminOutboundAllowPrivateForTest(true)
	defer restore()

	var includeUserInfo bool
	idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/openid-configuration" {
			meta := map[string]string{
				"authorization_endpoint": "https://idp.example.test/authorize",
				"token_endpoint":         "https://idp.example.test/token",
			}
			if includeUserInfo {
				meta["userinfo_endpoint"] = "https://idp.example.test/userinfo"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(meta)
			return
		}
		http.NotFound(w, r)
	}))
	defer idpSrv.Close()

	cfg := &config.Config{
		Totp: config.TotpConfig{
			EncryptionKey:           "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			EncryptionKeyConfigured: true,
		},
	}
	secRepo := newStubSubsiteSecurityRepo()
	subRepo := &secAuditCaptureRepo{
		subsites: map[int64]*Subsite{21: {ID: 21, OwnerUserID: 601, Status: SubsiteStatusActive, SiteName: "Sub21"}},
		domains:  map[int64]string{21: "sub21.example.test"},
	}
	subSvc := NewSubsiteService(subRepo, cfg, nil, nil, nil, nil)
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	settingSvc := NewSettingService(&settingRepoStub{values: map[string]string{}}, cfg)
	settingSvc.SetSubsiteSecurityReader(secSvc)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: 21, OwnerUserID: 601, Status: SubsiteStatusActive, Domain: "sub21.example.test", DomainStatus: SubsiteDomainStatusActive,
	})
	validateIDToken := false

	_, err := secSvc.UpdateOAuthConfig(ctx, 21, 601, map[string]SubsiteOAuthProviderUpdateInput{
		SubsiteOAuthProviderOIDC: {
			Mode:            SubsiteOAuthModeCustom,
			ClientID:        "oidc-21",
			ClientSecret:    "sec-21",
			IssuerURL:       idpSrv.URL,
			DiscoveryURL:    idpSrv.URL + "/.well-known/openid-configuration",
			AuthorizeURL:    idpSrv.URL + "/authorize",
			TokenURL:        idpSrv.URL + "/token",
			ValidateIDToken: &validateIDToken,
		},
	}, "198.51.100.1")
	require.NoError(t, err)

	// 1. Discovery returns empty userinfo_endpoint while ValidateIDToken=false -> MUST reject before login.
	includeUserInfo = false
	secSvc.InvalidateLocalCache()
	_, err = settingSvc.GetOIDCConnectOAuthConfig(subCtx)
	require.Error(t, err)
	require.Equal(t, "OAUTH_CONFIG_INVALID", infraerrors.Reason(err))
	require.Contains(t, err.Error(), "userinfo")

	// 2. Discovery returns userinfo_endpoint while ValidateIDToken=false -> resolves UserInfoURL and succeeds.
	includeUserInfo = true
	secSvc.InvalidateLocalCache()
	resolved, err := settingSvc.GetOIDCConnectOAuthConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "https://idp.example.test/userinfo", resolved.UserInfoURL)
}
