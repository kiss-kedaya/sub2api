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
