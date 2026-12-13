//go:build unit

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

type wlSettingRepoStub struct {
	SettingRepository
	values map[string]string
}

func (r *wlSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

func (r *wlSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

type wlSecurityReaderStub struct {
	SubsiteSecurityReader
	sec *SubsitePublicSecurity
	err error
}

func (s *wlSecurityReaderStub) GetPublicSecurity(_ context.Context, _ int64) (*SubsitePublicSecurity, error) {
	return s.sec, s.err
}

type wlModerationSubsiteRepo struct {
	SubsiteRepository
	subsite      *Subsite
	userSubsite  map[int64]int64
	groupConfigs []SubsiteGroupConfig
}

func (r *wlModerationSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if r.subsite != nil && r.subsite.ID == id {
		cp := *r.subsite
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *wlModerationSubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if sid, ok := r.userSubsite[userID]; ok {
		v := sid
		return &v, nil
	}
	return nil, nil
}

func (r *wlModerationSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return append([]SubsiteGroupConfig(nil), r.groupConfigs...), nil
}

func (r *wlModerationSubsiteRepo) ListEnabledGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return append([]SubsiteGroupConfig(nil), r.groupConfigs...), nil
}

func (r *wlModerationSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *wlModerationSubsiteRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return []SubsiteDistributableGroup{
		{
			ID:                   9,
			Name:                 "MainSite-Internal-Claude",
			Status:               StatusActive,
			SubsiteDistributable: true,
			RateMultiplier:       1.0,
			FloorRateMultiplier:  1.0,
		},
	}, nil
}

func TestSubsiteWhiteLabel_PasskeyDisabledOnActiveSubsite(t *testing.T) {
	cfg := &config.Config{
		WebAuthn: config.WebAuthnConfig{
			Enabled:       true,
			RPDisplayName: "Main Brand",
			RPID:          "main.example.com",
			RPOrigins:     []string{"https://main.example.com", "https://sub.main.example.com"},
		},
	}
	settingSvc := NewSettingService(&wlSettingRepoStub{
		values: map[string]string{SettingKeyPasskeyEnabled: "true"},
	}, cfg)

	// Main site keeps passkey enabled.
	enabledMain, err := settingSvc.PasskeyEnabled(context.Background())
	require.NoError(t, err)
	require.True(t, enabledMain)

	// Active subsite (even a subdomain matching RPID) must keep global PasskeyEnabled
	// intact (preventing 2FA factor downgrades for admins/main-site users) while
	// marking PasskeyUsableForRequest strictly false so zero main-site rpId is emitted.
	subCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
		ID:           55,
		Status:       SubsiteStatusActive,
		Domain:       "sub.main.example.com",
		DomainStatus: SubsiteDomainStatusActive,
	})
	enabledSub, err := settingSvc.PasskeyEnabled(subCtx)
	require.NoError(t, err)
	require.True(t, enabledSub)

	usableSub, err := settingSvc.PasskeyUsableForRequest(subCtx, "sub.main.example.com", "https://sub.main.example.com")
	require.NoError(t, err)
	require.False(t, usableSub)

	// APIKeyVerificationService passkey methods fail closed on active subsite.
	verSvc := &APIKeyVerificationService{}
	_, _, err = verSvc.BeginPasskeyVerification(subCtx, 10)
	require.ErrorIs(t, err, ErrAPIKeyFactorUnavailable)
	_, err = verSvc.FinishPasskeyVerification(subCtx, 10, "tok", httptest.NewRequest(http.MethodPost, "/", nil))
	require.ErrorIs(t, err, ErrAPIKeyFactorUnavailable)
}

func TestSubsiteWhiteLabel_SanitizeSubsiteLogoURLAndPublicSettings(t *testing.T) {
	mainURLs := []string{"https://main.example.com", "https://api.main.example.com/v1"}

	require.Equal(t, "", SanitizeSubsiteLogoURL("https://main.example.com/site-logo", mainURLs...))
	require.Equal(t, "", SanitizeSubsiteLogoURL("https://cdn.main.example.com/assets/logo.png", mainURLs...))
	require.Equal(t, "", SanitizeSubsiteLogoURL("http://MAIN.EXAMPLE.COM:8443/logo.png", mainURLs...))
	require.Equal(t, "https://partner.example.org/logo.png", SanitizeSubsiteLogoURL("https://partner.example.org/logo.png", mainURLs...))
	require.Equal(t, "data:image/png;base64,AAAA", SanitizeSubsiteLogoURL("data:image/png;base64,AAAA", mainURLs...))

	cfg := &config.Config{
		Server: config.ServerConfig{FrontendURL: "https://cfg-main.example.com"},
	}
	settingSvc := NewSettingService(&wlSettingRepoStub{
		values: map[string]string{
			SettingKeySiteName:    "Main Platform",
			SettingKeyFrontendURL: "https://main.example.com",
			SettingKeyAPIBaseURL:  "https://api.main.example.com",
		},
	}, cfg)

	subCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
		ID:           70,
		Status:       SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "Partner Hub",
		LogoURL:      "https://cfg-main.example.com/site-logo",
	})
	pub, _, err := settingSvc.GetPublicSettingsWithMeta(subCtx)
	require.NoError(t, err)
	require.Empty(t, pub.SiteLogo)
	require.Equal(t, "Partner Hub", pub.SiteName)
}

func TestSubsiteWhiteLabel_PaymentConfigPlansAndWeChatBypass(t *testing.T) {
	// 1. StripSubsitePaymentConfigBranding clears all main-site copy/images.
	cfg := &PaymentConfig{
		Enabled:           true,
		MinAmount:         10,
		ProductNamePrefix: "MainBrand ",
		ProductNameSuffix: " VIP",
		HelpText:          "Contact https://main.example.com/help",
		HelpImageURL:      "https://main.example.com/qr.png",
	}
	StripSubsitePaymentConfigBranding(cfg)
	require.True(t, cfg.Enabled)
	require.Equal(t, 10.0, cfg.MinAmount)
	require.Empty(t, cfg.ProductNamePrefix)
	require.Empty(t, cfg.ProductNameSuffix)
	require.Empty(t, cfg.HelpText)
	require.Empty(t, cfg.HelpImageURL)

	subCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
		ID:           71,
		Status:       SubsiteStatusActive,
		Domain:       "partner.example.org",
		DomainStatus: SubsiteDomainStatusActive,
	})

	// 2. ListPlansForSale returns empty slice on active subsite without hitting DB.
	pcs := &PaymentConfigService{}
	plans, err := pcs.ListPlansForSale(subCtx)
	require.NoError(t, err)
	require.Empty(t, plans)

	// 3. validateSubOrder rejects subscription checkout on active subsite with 404 PLAN_NOT_AVAILABLE.
	pos := &PaymentService{}
	_, err = pos.validateSubOrder(subCtx, CreateOrderRequest{OrderType: "subscription", PlanID: 99})
	require.Error(t, err)
	require.Equal(t, "PLAN_NOT_AVAILABLE", infraerrors.Reason(err))
	require.Equal(t, http.StatusNotFound, infraerrors.Code(err))

	// 4. WeChat payment OAuth prompt is suppressed on active subsite.
	resp, err := pos.maybeBuildWeChatOAuthRequiredResponseForSelection(subCtx, CreateOrderRequest{
		IsWeChatBrowser: true,
		PaymentType:     "wxpay",
	}, 10, 0, 10, nil)
	require.NoError(t, err)
	require.Nil(t, resp)

	// 5. isSubsiteWeChatPaymentBypass covers both subsite host and subsite-attributed user.
	subID := int64(71)
	require.True(t, isSubsiteWeChatPaymentBypass(subCtx, &User{ID: 1}))
	require.True(t, isSubsiteWeChatPaymentBypass(context.Background(), &User{ID: 2, SubsiteID: &subID}))
	require.False(t, isSubsiteWeChatPaymentBypass(context.Background(), &User{ID: 3}))
}

func TestSubsiteWhiteLabel_SanitizeProviderKeyForUser(t *testing.T) {
	require.Equal(t, "github", sanitizeProviderKeyForUser("github:subsite:77"))
	require.Equal(t, "oidc:https://idp.example.org", sanitizeProviderKeyForUser("oidc:subsite:77:https://idp.example.org"))
	require.Equal(t, "wechat", sanitizeProviderKeyForUser("wechat:subsite:12"))
	require.Equal(t, "github", sanitizeProviderKeyForUser("github"))
	require.Equal(t, "oidc:https://idp.example.org", sanitizeProviderKeyForUser("oidc:https://idp.example.org"))
}

func TestSubsiteWhiteLabel_NeutralizedErrorCodesAndCodexDescriptions(t *testing.T) {
	require.Equal(t, "TEAM_GROUP_NOT_SUPPORTED", infraerrors.Reason(ErrTeamSelfOperatedNotSupported))
	require.NotContains(t, strings.ToLower(ErrTeamSelfOperatedNotSupported.Error()), "subsite")
	require.NotContains(t, strings.ToLower(ErrTeamSelfOperatedNotSupported.Error()), "self-operated")

	require.Equal(t, "REDEEM_CODE_SITE_MISMATCH", infraerrors.Reason(ErrRedeemCodeSubsiteMismatch))
	require.NotContains(t, strings.ToLower(ErrRedeemCodeSubsiteMismatch.Error()), "subsite")

	for _, modelID := range []string{
		"custom-model-xyz",
		"deepseek-4-pro",
		"grok-4",
		"claude-sonnet-4-6",
		"gpt-5.6-sol",
	} {
		desc := newConfiguredCodexModelDescriptor(modelID)
		require.NotContains(t, strings.ToLower(desc.Description), "sub2api", "model=%s", modelID)
	}
}

func TestSubsiteWhiteLabel_ContentModerationEmailLogOverlay(t *testing.T) {
	subRepo := &wlModerationSubsiteRepo{
		subsite: &Subsite{
			ID:          15,
			OwnerUserID: 100,
			Status:      SubsiteStatusActive,
			SiteName:    "Partner Hub",
		},
		userSubsite: map[int64]int64{42: 15},
		groupConfigs: []SubsiteGroupConfig{
			{SubsiteID: 15, GroupID: 9, Enabled: true, DisplayName: "Partner Claude Pro"},
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	emailSvc := &email.EmailService{}
	WireEmailSubsiteService(emailSvc, subSvc)
	modSvc := &ContentModerationService{emailService: emailSvc}

	uid := int64(42)
	gid := int64(9)
	orig := &ContentModerationLog{
		ID:        1,
		UserID:    &uid,
		GroupID:   &gid,
		GroupName: "MainSite-Internal-Claude",
	}

	overlaid := modSvc.emailLogForUser(context.Background(), uid, orig)
	require.NotNil(t, overlaid)
	require.Equal(t, "Partner Claude Pro", overlaid.GroupName)
	// Original log object must remain untouched for audit persistence.
	require.Equal(t, "MainSite-Internal-Claude", orig.GroupName)
}

func TestSubsiteWhiteLabel_SubsiteAllowsBrokerExchange(t *testing.T) {
	settingSvc := NewSettingService(&wlSettingRepoStub{values: map[string]string{}}, nil)
	require.False(t, settingSvc.HasSubsiteSecurityReader())

	// Custom-only or disabled OAuth -> broker exchange NOT allowed.
	settingSvc.SetSubsiteSecurityReader(&wlSecurityReaderStub{
		sec: &SubsitePublicSecurity{
			OAuthProviders: map[string]SubsitePublicOAuthProvider{
				SubsiteOAuthProviderGitHub: {Mode: SubsiteOAuthModeCustom, Ready: true},
				SubsiteOAuthProviderGoogle: {Mode: SubsiteOAuthModeDisabled},
			},
		},
	})
	require.True(t, settingSvc.HasSubsiteSecurityReader())
	require.False(t, settingSvc.SubsiteAllowsBrokerExchange(context.Background(), 10))

	// Admin-disabled OAuth -> NOT allowed even if provider mode is inherit_platform.
	settingSvc.SetSubsiteSecurityReader(&wlSecurityReaderStub{
		sec: &SubsitePublicSecurity{
			AdminDisabledOAuth: true,
			OAuthProviders: map[string]SubsitePublicOAuthProvider{
				SubsiteOAuthProviderLinuxDo: {Mode: SubsiteOAuthModeInheritPlatform},
			},
		},
	})
	require.False(t, settingSvc.SubsiteAllowsBrokerExchange(context.Background(), 10))

	// Active inherit_platform provider -> allowed.
	settingSvc.SetSubsiteSecurityReader(&wlSecurityReaderStub{
		sec: &SubsitePublicSecurity{
			OAuthProviders: map[string]SubsitePublicOAuthProvider{
				SubsiteOAuthProviderLinuxDo: {Mode: SubsiteOAuthModeInheritPlatform},
			},
		},
	})
	require.True(t, settingSvc.SubsiteAllowsBrokerExchange(context.Background(), 10))
}
