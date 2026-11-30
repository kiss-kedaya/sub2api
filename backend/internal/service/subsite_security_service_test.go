//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

type stubSubsiteSecurityRepo struct {
	mu      sync.Mutex
	configs map[int64]*SubsiteSecurityConfig
	err     error
}

func newStubSubsiteSecurityRepo() *stubSubsiteSecurityRepo {
	return &stubSubsiteSecurityRepo{
		configs: make(map[int64]*SubsiteSecurityConfig),
	}
}

func (r *stubSubsiteSecurityRepo) GetBySubsiteID(_ context.Context, subsiteID int64) (*SubsiteSecurityConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	cfg, ok := r.configs[subsiteID]
	if !ok || cfg == nil {
		return nil, ErrSubsiteSecurityNotFound
	}
	return CloneSubsiteSecurityConfig(cfg), nil
}

func (r *stubSubsiteSecurityRepo) Upsert(_ context.Context, cfg *SubsiteSecurityConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.configs[cfg.SubsiteID] = CloneSubsiteSecurityConfig(cfg)
	return nil
}

func (r *stubSubsiteSecurityRepo) AdminResetOrDisable(_ context.Context, subsiteID, adminUserID int64, scope, mode, reason string) (*SubsiteSecurityConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	cur := r.configs[subsiteID]
	if cur == nil {
		cur = defaultSubsiteSecurityConfig(subsiteID)
	} else {
		cur = CloneSubsiteSecurityConfig(cur)
	}
	disableFlag := mode == SubsiteSecurityAdminActionDisable
	if scope == SubsiteSecurityScopeAll || scope == SubsiteSecurityScopeCaptcha {
		cur.CaptchaProvider = SubsiteCaptchaProviderDisabled
		cur.CaptchaPublic = SubsiteCaptchaPublicConfig{}
		cur.CaptchaSecrets = SubsiteCaptchaSecrets{}
		cur.AdminDisabledCaptcha = disableFlag
	}
	if scope == SubsiteSecurityScopeAll || scope == SubsiteSecurityScopeOAuth {
		cur.OAuthConfigs = map[string]SubsiteOAuthProviderConfig{}
		cur.OAuthSecrets = map[string]SubsiteOAuthProviderSecret{}
		cur.AdminDisabledOAuth = disableFlag
	}
	if scope == SubsiteSecurityScopeAll || scope == SubsiteSecurityScopeSMTP {
		cur.SMTPMode = SubsiteSMTPModeInheritPlatform
		cur.SMTPHost = ""
		cur.SMTPPort = 587
		cur.SMTPUsername = ""
		cur.SMTPFromEmail = ""
		cur.SMTPFromName = ""
		cur.SMTPUseTLS = true
		cur.SMTPPassword = ""
		cur.AdminDisabledSMTP = disableFlag
	}
	cur.AdminResetReason = reason
	aid := adminUserID
	cur.AdminUpdatedBy = &aid
	r.configs[subsiteID] = CloneSubsiteSecurityConfig(cur)
	return cur, nil
}

type secAuditCaptureRepo struct {
	SubsiteRepository
	mu        sync.Mutex
	subsites  map[int64]*Subsite
	domains   map[int64]string
	auditLogs []SubsiteAuditLog
}

func (r *secAuditCaptureRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *secAuditCaptureRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.domains[subsiteID]; ok {
		return d, nil
	}
	return "", ErrSubsiteDomainNotFound
}

func (r *secAuditCaptureRepo) CreateAuditLog(_ context.Context, log *SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditLogs = append(r.auditLogs, *log)
	return nil
}

type fakeAliyunVerifier struct {
	err error
}

func (f *fakeAliyunVerifier) VerifyCaptcha(_ context.Context, _ AliyunCaptchaCredentials, _ string) (*AliyunCaptchaVerifyResult, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &AliyunCaptchaVerifyResult{VerifyResult: false, VerifyCode: "F001"}, nil
}

func newTestSubsiteSecurityService() (*SubsiteSecurityService, *stubSubsiteSecurityRepo, *secAuditCaptureRepo, *SubsiteService) {
	secRepo := newStubSubsiteSecurityRepo()
	subRepo := &secAuditCaptureRepo{
		subsites: map[int64]*Subsite{
			1: {ID: 1, OwnerUserID: 100, Status: SubsiteStatusActive, SiteName: "Sub One"},
		},
		domains: map[int64]string{
			1: "sub1.example.test",
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	turnstileSvc := NewTurnstileService(nil, &turnstileVerifierSpy{})
	aliyunSvc := NewAliyunCaptchaService(nil, &fakeAliyunVerifier{})
	emailSvc := NewEmailService(nil, nil)
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, turnstileSvc, aliyunSvc, emailSvc)
	subSvc.OnInvalidate(secSvc.InvalidateLocalCache)
	return secSvc, secRepo, subRepo, subSvc
}

func TestSubsiteSecurityService_RedactedDTOAndAuditNeverLeakSecrets(t *testing.T) {
	ctx := context.Background()
	secSvc, _, subRepo, _ := newTestSubsiteSecurityService()

	turnstileSecret := "turnstile-secret-never-return-raw"
	githubSecret := "github-secret-never-return-raw"
	smtpPass := "smtp-pass-never-return-raw"

	_, err := secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:    SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "site-key-1",
		TurnstileSecretKey: turnstileSecret,
	}, "203.0.113.5")
	require.NoError(t, err)

	_, err = secSvc.UpdateOAuthConfig(ctx, 1, 100, map[string]SubsiteOAuthProviderUpdateInput{
		"github": {
			Mode:         SubsiteOAuthModeCustom,
			ClientID:     "gh-id-1",
			ClientSecret: githubSecret,
		},
	}, "203.0.113.5")
	require.NoError(t, err)

	dto, err := secSvc.UpdateSMTPConfig(ctx, 1, 100, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "smtp.example.com",
		SMTPPort:      587,
		SMTPUsername:  "mailer",
		SMTPFromEmail: "noreply@sub1.example.test",
		SMTPFromName:  "Sub One",
		SMTPUseTLS:    true,
		SMTPPassword:  smtpPass,
	}, "203.0.113.5")
	require.NoError(t, err)

	// Re-fetch DTO via GET path
	got, err := secSvc.GetSecurityConfigDTO(ctx, 1)
	require.NoError(t, err)
	require.True(t, got.TurnstileSecretKeyConfigured)
	require.True(t, got.OAuthProviders["github"].ClientSecretConfigured)
	require.Equal(t, "https://sub1.example.test/api/v1/auth/oauth/github/callback", got.OAuthProviders["github"].CallbackURL)
	require.True(t, got.SMTPPasswordConfigured)
	require.Equal(t, dto.SMTPPasswordConfigured, got.SMTPPasswordConfigured)

	rawDTO, err := json.Marshal(got)
	require.NoError(t, err)
	rawAudit, err := json.Marshal(subRepo.auditLogs)
	require.NoError(t, err)

	for _, secret := range []string{turnstileSecret, githubSecret, smtpPass} {
		require.NotContains(t, string(rawDTO), secret)
		require.NotContains(t, string(rawAudit), secret)
	}
}

func TestSubsiteSecurityService_CaptchaOriginChangeWipesSecrets(t *testing.T) {
	ctx := context.Background()
	secSvc, secRepo, _, _ := newTestSubsiteSecurityService()

	// 1. Turnstile: site_key change without new secret must NOT reuse old secret.
	_, err := secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:    SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "site-key-1",
		TurnstileSecretKey: "turnstile-secret-1",
	}, "203.0.113.5")
	require.NoError(t, err)

	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:  SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey: "site-key-2",
	}, "203.0.113.5")
	require.ErrorIs(t, err, ErrSubsiteCaptchaConfigInvalid)

	// 2. Switching to Tencent wipes Turnstile secret; changing region/app_id wipes Tencent secrets.
	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:       SubsiteCaptchaProviderTencent,
		TencentAppID:          "2001001",
		TencentRegion:         TencentCaptchaRegionCN,
		TencentAppSecretKey:   "tc-app-secret-1",
		TencentCloudSecretID:  "tc-cloud-id-1",
		TencentCloudSecretKey: "tc-cloud-key-1",
	}, "203.0.113.5")
	require.NoError(t, err)
	saved := secRepo.configs[1]
	require.Empty(t, saved.CaptchaSecrets.TurnstileSecretKey)

	// Changing region without replacing secrets must fail (cannot reuse old secrets).
	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider: SubsiteCaptchaProviderTencent,
		TencentAppID:    "2001001",
		TencentRegion:   TencentCaptchaRegionINTL,
	}, "203.0.113.5")
	require.ErrorIs(t, err, ErrSubsiteCaptchaConfigInvalid)

	// 3. Aliyun: scene_id/prefix/region/access_key_id change wipes secret.
	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:       SubsiteCaptchaProviderAliyun,
		AliyunSceneID:         "scene-1",
		AliyunPrefix:          "prefix-1",
		AliyunRegion:          AliyunCaptchaRegionCN,
		AliyunAccessKeyID:     "aliyun-ak-1",
		AliyunAccessKeySecret: "aliyun-sk-1",
	}, "203.0.113.5")
	require.NoError(t, err)
	saved = secRepo.configs[1]
	require.Empty(t, saved.CaptchaSecrets.TencentAppSecretKey)

	// Changing prefix without new AccessKeySecret must reject (old SK wiped).
	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider: SubsiteCaptchaProviderAliyun,
		AliyunSceneID:   "scene-1",
		AliyunPrefix:    "prefix-2",
		AliyunRegion:    AliyunCaptchaRegionCN,
	}, "203.0.113.5")
	require.ErrorIs(t, err, ErrSubsiteCaptchaConfigInvalid)

	// Changing scene_id without new AccessKeyID must reject (old AK & SK wiped).
	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:       SubsiteCaptchaProviderAliyun,
		AliyunSceneID:         "scene-2",
		AliyunPrefix:          "prefix-1",
		AliyunRegion:          AliyunCaptchaRegionCN,
		AliyunAccessKeySecret: "aliyun-sk-new",
	}, "203.0.113.5")
	require.ErrorIs(t, err, ErrSubsiteCaptchaConfigInvalid)

	// Switching to disabled wipes all secrets.
	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider: SubsiteCaptchaProviderDisabled,
	}, "203.0.113.5")
	require.NoError(t, err)
	require.True(t, secRepo.configs[1].CaptchaSecrets.IsEmpty())
}

func TestSubsiteSecurityService_OAuthOriginChangeWipesSecretsAndBlocksSSRF(t *testing.T) {
	ctx := context.Background()
	restoreAdminOutbound := SetAdminOutboundAllowPrivateForTest(false)
	defer restoreAdminOutbound()
	restoreResolver := urlvalidator.SetResolveOutboundHostForTest(func(_ context.Context, host string) ([]netip.Addr, error) {
		if strings.Contains(host, "private") {
			return []netip.Addr{netip.MustParseAddr("10.0.0.10")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	defer restoreResolver()

	secSvc, secRepo, _, _ := newTestSubsiteSecurityService()

	// OIDC with client_secret_post
	_, err := secSvc.UpdateOAuthConfig(ctx, 1, 100, map[string]SubsiteOAuthProviderUpdateInput{
		"oidc": {
			Mode:            SubsiteOAuthModeCustom,
			ClientID:        "oidc-client-1",
			ClientSecret:    "oidc-secret-1",
			IssuerURL:       "https://idp.example.com",
			TokenAuthMethod: "client_secret_post",
		},
		"wechat": {
			Mode:          SubsiteOAuthModeCustom,
			OpenEnabled:   true,
			OpenAppID:     "wx-open-1",
			OpenAppSecret: "wx-open-sec-1",
			MPEnabled:     true,
			MPAppID:       "wx-mp-1",
			MPAppSecret:   "wx-mp-sec-1",
		},
	}, "203.0.113.5")
	require.NoError(t, err)

	// Changing OIDC issuer_url with token_auth_method=none without new secret MUST wipe old secret!
	_, err = secSvc.UpdateOAuthConfig(ctx, 1, 100, map[string]SubsiteOAuthProviderUpdateInput{
		"oidc": {
			Mode:            SubsiteOAuthModeCustom,
			ClientID:        "oidc-client-1",
			IssuerURL:       "https://idp-v2.example.com",
			TokenAuthMethod: "none",
		},
	}, "203.0.113.5")
	require.NoError(t, err)
	require.Empty(t, secRepo.configs[1].OAuthSecrets["oidc"].ClientSecret)

	// SSRF OIDC issuer rejected
	_, err = secSvc.UpdateOAuthConfig(ctx, 1, 100, map[string]SubsiteOAuthProviderUpdateInput{
		"oidc": {
			Mode:            SubsiteOAuthModeCustom,
			ClientID:        "oidc-client-1",
			ClientSecret:    "oidc-secret-1",
			IssuerURL:       "https://private.internal.example",
			TokenAuthMethod: "client_secret_post",
		},
	}, "203.0.113.5")
	require.ErrorIs(t, err, ErrSubsiteOAuthConfigInvalid)

	// Disabling WeChat MP wipes MP secret while keeping Open secret
	_, err = secSvc.UpdateOAuthConfig(ctx, 1, 100, map[string]SubsiteOAuthProviderUpdateInput{
		"wechat": {
			Mode:        SubsiteOAuthModeCustom,
			OpenEnabled: true,
			OpenAppID:   "wx-open-1",
			MPEnabled:   false,
		},
	}, "203.0.113.5")
	require.NoError(t, err)
	require.Equal(t, "wx-open-sec-1", secRepo.configs[1].OAuthSecrets["wechat"].OpenAppSecret)
	require.Empty(t, secRepo.configs[1].OAuthSecrets["wechat"].MPAppSecret)

	// Switching WeChat to inherit_platform wipes remaining secrets
	_, err = secSvc.UpdateOAuthConfig(ctx, 1, 100, map[string]SubsiteOAuthProviderUpdateInput{
		"wechat": {Mode: SubsiteOAuthModeInheritPlatform},
	}, "203.0.113.5")
	require.NoError(t, err)
	require.True(t, secRepo.configs[1].OAuthSecrets["wechat"].IsEmpty())
}

func TestSubsiteSecurityService_SMTPOriginChangeAndTestHostMismatchRefusesSavedPassword(t *testing.T) {
	ctx := context.Background()
	secSvc, secRepo, _, _ := newTestSubsiteSecurityService()

	_, err := secSvc.UpdateSMTPConfig(ctx, 1, 100, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "smtp.good.example",
		SMTPPort:      587,
		SMTPUsername:  "mailer",
		SMTPFromEmail: "noreply@sub1.example.test",
		SMTPFromName:  "Sub One",
		SMTPUseTLS:    true,
		SMTPPassword:  "saved-smtp-secret",
	}, "203.0.113.5")
	require.NoError(t, err)

	// UpdateSMTPConfig: changing host/port/username/use_tls without new password rejects.
	for _, mut := range []SubsiteSMTPUpdateInput{
		{SMTPMode: SubsiteSMTPModeCustom, SMTPHost: "smtp.other.example", SMTPPort: 587, SMTPUsername: "mailer", SMTPFromEmail: "noreply@sub1.example.test", SMTPUseTLS: true},
		{SMTPMode: SubsiteSMTPModeCustom, SMTPHost: "smtp.good.example", SMTPPort: 465, SMTPUsername: "mailer", SMTPFromEmail: "noreply@sub1.example.test", SMTPUseTLS: true},
		{SMTPMode: SubsiteSMTPModeCustom, SMTPHost: "smtp.good.example", SMTPPort: 587, SMTPUsername: "other", SMTPFromEmail: "noreply@sub1.example.test", SMTPUseTLS: true},
		{SMTPMode: SubsiteSMTPModeCustom, SMTPHost: "smtp.good.example", SMTPPort: 587, SMTPUsername: "mailer", SMTPFromEmail: "noreply@sub1.example.test", SMTPUseTLS: false},
	} {
		_, err := secSvc.UpdateSMTPConfig(ctx, 1, 100, mut, "203.0.113.5")
		require.ErrorIs(t, err, ErrSubsiteSMTPPasswordRequired)
	}

	// TestSMTPConfig: changing host/port/username without supplying password MUST refuse saved password!
	err = secSvc.TestSMTPConfig(ctx, 1, SubsiteSMTPTestInput{
		SMTPHost:      "smtp.attacker.example",
		SMTPPort:      587,
		SMTPUsername:  "mailer",
		SMTPFromEmail: "noreply@sub1.example.test",
		SMTPUseTLS:    true,
	})
	require.ErrorIs(t, err, ErrSubsiteSMTPPasswordRequired)

	err = secSvc.TestSMTPConfig(ctx, 1, SubsiteSMTPTestInput{
		SMTPHost:      "smtp.good.example",
		SMTPPort:      465,
		SMTPUsername:  "mailer",
		SMTPFromEmail: "noreply@sub1.example.test",
		SMTPUseTLS:    true,
	})
	require.ErrorIs(t, err, ErrSubsiteSMTPPasswordRequired)

	err = secSvc.TestSMTPConfig(ctx, 1, SubsiteSMTPTestInput{
		SMTPHost:      "smtp.good.example",
		SMTPPort:      587,
		SMTPUsername:  "other-user",
		SMTPFromEmail: "noreply@sub1.example.test",
		SMTPUseTLS:    true,
	})
	require.ErrorIs(t, err, ErrSubsiteSMTPPasswordRequired)

	// Switching away from custom wipes stored password.
	_, err = secSvc.UpdateSMTPConfig(ctx, 1, 100, SubsiteSMTPUpdateInput{
		SMTPMode: SubsiteSMTPModeInheritPlatform,
	}, "203.0.113.5")
	require.NoError(t, err)
	require.Empty(t, secRepo.configs[1].SMTPPassword)
}

func TestSubsiteSecurityService_AdminResetAndDisableLocksOwnerAndInvalidatesCaches(t *testing.T) {
	ctx := context.Background()
	secSvc, secRepo, _, subSvc := newTestSubsiteSecurityService()
	invalidations := 0
	subSvc.OnInvalidate(func() { invalidations++ })

	_, err := secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:    SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "site-key-1",
		TurnstileSecretKey: "turnstile-secret-1",
	}, "203.0.113.5")
	require.NoError(t, err)
	beforeInvalidations := invalidations

	// Admin disable locks captcha & wipes secrets
	dto, err := secSvc.AdminResetOrDisableSecurity(ctx, 1, 1, SubsiteSecurityScopeCaptcha, SubsiteSecurityAdminActionDisable, "policy violation", "198.51.100.1")
	require.NoError(t, err)
	require.True(t, dto.AdminDisabledCaptcha)
	require.Equal(t, SubsiteCaptchaProviderDisabled, dto.CaptchaProvider)
	require.Empty(t, secRepo.configs[1].CaptchaSecrets.TurnstileSecretKey)
	require.Greater(t, invalidations, beforeInvalidations)

	// Owner cannot re-enable while admin_disabled_captcha is true
	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:    SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "site-key-2",
		TurnstileSecretKey: "turnstile-secret-2",
	}, "203.0.113.5")
	require.ErrorIs(t, err, ErrSubsiteSecurityAdminDisabled)

	// Admin reset clears lock and allows owner again
	dto, err = secSvc.AdminResetOrDisableSecurity(ctx, 1, 1, SubsiteSecurityScopeCaptcha, SubsiteSecurityAdminActionReset, "cleared by admin", "198.51.100.1")
	require.NoError(t, err)
	require.False(t, dto.AdminDisabledCaptcha)

	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:    SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "site-key-2",
		TurnstileSecretKey: "turnstile-secret-2",
	}, "203.0.113.5")
	require.NoError(t, err)
}

var _ = errors.New
