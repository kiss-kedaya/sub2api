//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestSettingService_GetPublicSettings_SubsiteCaptchaDefaultOffAndCustomOverlay(t *testing.T) {
	ctx := context.Background()
	platformSettings := map[string]string{
		SettingKeyTurnstileEnabled:      "true",
		SettingKeyTurnstileSiteKey:      "platform-turnstile-site",
		SettingKeyTencentCaptchaEnabled: "true",
		SettingKeyTencentCaptchaAppID:   "999999999",
		SettingKeyTencentCaptchaRegion:  TencentCaptchaRegionINTL,
		SettingKeyAliyunCaptchaEnabled:  "true",
		SettingKeyAliyunCaptchaSceneID:  "platform-scene",
		SettingKeyAliyunCaptchaPrefix:   "platform-prefix",
		SettingKeyAliyunCaptchaRegion:   AliyunCaptchaRegionSGP,
		SettingKeySiteName:              "Main Platform",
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
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	settingSvc := NewSettingService(&settingRepoStub{values: platformSettings}, &config.Config{})
	settingSvc.SetSubsiteSecurityReader(secSvc)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           10,
		Status:       SubsiteStatusActive,
		Domain:       "sub10.example.test",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "Sub Ten",
	})

	// 1. Main site keeps platform captcha fields.
	mainPub, err := settingSvc.GetPublicSettings(ctx)
	require.NoError(t, err)
	require.True(t, mainPub.TurnstileEnabled)
	require.Equal(t, "platform-turnstile-site", mainPub.TurnstileSiteKey)
	require.True(t, mainPub.TencentCaptchaEnabled)
	require.True(t, mainPub.AliyunCaptchaEnabled)

	// 2. Active subsite with no config defaults ALL captcha fields to off/empty (in both GetPublicSettings & injection).
	subPub, err := settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, subPub.TurnstileEnabled)
	require.Empty(t, subPub.TurnstileSiteKey)
	require.False(t, subPub.TencentCaptchaEnabled)
	require.Empty(t, subPub.TencentCaptchaAppID)
	require.False(t, subPub.AliyunCaptchaEnabled)
	require.Empty(t, subPub.AliyunCaptchaSceneID)
	require.Empty(t, subPub.AliyunCaptchaPrefix)

	injAny, err := settingSvc.GetPublicSettingsForInjection(subCtx)
	require.NoError(t, err)
	inj, ok := injAny.(*PublicSettingsInjectionPayload)
	require.True(t, ok)
	require.False(t, inj.TurnstileEnabled)
	require.Empty(t, inj.TurnstileSiteKey)
	require.False(t, inj.TencentCaptchaEnabled)
	require.False(t, inj.AliyunCaptchaEnabled)

	// 3. Subsite configures custom Aliyun captcha -> only Aliyun is enabled with subsite keys.
	_, err = secSvc.UpdateCaptchaConfig(ctx, 10, 500, SubsiteCaptchaUpdateInput{
		CaptchaProvider:       SubsiteCaptchaProviderAliyun,
		AliyunSceneID:         "sub10-scene",
		AliyunPrefix:          "sub10-prefix",
		AliyunRegion:          AliyunCaptchaRegionSGP,
		AliyunAccessKeyID:     "sub10-ak",
		AliyunAccessKeySecret: "sub10-sk",
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	subPub, err = settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, subPub.TurnstileEnabled)
	require.False(t, subPub.TencentCaptchaEnabled)
	require.True(t, subPub.AliyunCaptchaEnabled)
	require.Equal(t, "sub10-scene", subPub.AliyunCaptchaSceneID)
	require.Equal(t, "sub10-prefix", subPub.AliyunCaptchaPrefix)
	require.Equal(t, AliyunCaptchaRegionSGP, subPub.AliyunCaptchaRegion)

	// 4. Super-admin disables captcha -> public settings immediately reflect off.
	_, err = secSvc.AdminResetOrDisableSecurity(ctx, 10, 1, SubsiteSecurityScopeCaptcha, SubsiteSecurityAdminActionDisable, "abuse", "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	subPub, err = settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, subPub.AliyunCaptchaEnabled)
	require.Empty(t, subPub.AliyunCaptchaSceneID)
}

func TestSettingService_SubsiteWhiteLabelIsolation_EndpointsSiteNameAndAPIBaseURL(t *testing.T) {
	ctx := context.Background()
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeySiteName:        "Main Platform Secret Brand",
			SettingKeyAPIBaseURL:      "https://main.example.com",
			SettingKeyCustomEndpoints: `[{"name":"LA Edge","endpoint":"https://edge.main.example.com","min_recharge":0}]`,
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	subBlankNameCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           22,
		Status:       SubsiteStatusActive,
		Domain:       "partner.example.net",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "   ",
	})

	// Subsite with blank SiteName must fall back to its own domain, never main site's SiteName.
	pub, err := svc.GetPublicSettings(subBlankNameCtx)
	require.NoError(t, err)
	require.Equal(t, "partner.example.net", pub.SiteName)
	require.Equal(t, "https://partner.example.net", pub.APIBaseURL)
	require.Equal(t, "[]", pub.CustomEndpoints)
	require.Equal(t, "partner.example.net", svc.GetSiteName(subBlankNameCtx))

	// Active subsite never inherits main-site custom endpoints.
	raw, err := svc.GetConfiguredCustomEndpoints(subBlankNameCtx)
	require.NoError(t, err)
	require.Equal(t, "[]", raw)

	// Subsite with blank Domain and blank SiteName must still clear main-site APIBaseURL and SiteName.
	subNoDomainCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           23,
		Status:       SubsiteStatusActive,
		Domain:       "",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "",
	})
	pubNoDomain, err := svc.GetPublicSettings(subNoDomainCtx)
	require.NoError(t, err)
	require.Empty(t, pubNoDomain.APIBaseURL)
	require.NotEqual(t, "Main Platform Secret Brand", pubNoDomain.SiteName)
	require.NotEqual(t, "Main Platform Secret Brand", svc.GetSiteName(subNoDomainCtx))

	// Main site retains its configured custom endpoints and branding.
	mainRaw, err := svc.GetConfiguredCustomEndpoints(ctx)
	require.NoError(t, err)
	require.Contains(t, mainRaw, "edge.main.example.com")
	require.Equal(t, "Main Platform Secret Brand", svc.GetSiteName(ctx))
}

func TestSettingService_SubsiteAPIBaseURLMatchesMainSitePathSuffix(t *testing.T) {
	ctx := context.Background()
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           31,
		Status:       SubsiteStatusActive,
		Domain:       "partner.example.net",
		DomainStatus: SubsiteDomainStatusActive,
		SiteName:     "Partner",
	})

	cases := []struct {
		name     string
		mainURL  string
		expected string
	}{
		{name: "main with /v1", mainURL: "https://main.example.com/v1", expected: "https://partner.example.net/v1"},
		{name: "main with trailing slash", mainURL: "https://main.example.com/v1/", expected: "https://partner.example.net/v1"},
		{name: "main scheme-less with /v1", mainURL: "main.example.com/v1", expected: "https://partner.example.net/v1"},
		{name: "main without path", mainURL: "https://main.example.com", expected: "https://partner.example.net"},
		{name: "main blank", mainURL: "", expected: "https://partner.example.net"},
		{name: "main unsafe traversal path ignored", mainURL: "https://main.example.com/../v1", expected: "https://partner.example.net"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &settingPublicRepoStub{
				values: map[string]string{
					SettingKeyAPIBaseURL: tc.mainURL,
				},
			}
			svc := NewSettingService(repo, &config.Config{})
			pub, err := svc.GetPublicSettings(subCtx)
			require.NoError(t, err)
			require.Equal(t, tc.expected, pub.APIBaseURL)

			injAny, err := svc.GetPublicSettingsForInjection(subCtx)
			require.NoError(t, err)
			inj, ok := injAny.(*PublicSettingsInjectionPayload)
			require.True(t, ok)
			require.Equal(t, tc.expected, inj.APIBaseURL)
		})
	}
}
