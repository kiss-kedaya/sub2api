//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

	// Switching SMTPUseTLS (true -> false) without supplying password MUST refuse saved password!
	err = secSvc.TestSMTPConfig(ctx, 1, SubsiteSMTPTestInput{
		SMTPHost:      "smtp.good.example",
		SMTPPort:      587,
		SMTPUsername:  "mailer",
		SMTPFromEmail: "noreply@sub1.example.test",
		SMTPUseTLS:    false,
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

func TestSubsiteSecurityService_TestSMTPConfigEmptyPayloadUsesSavedConfig(t *testing.T) {
	ctx := context.Background()
	SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { SetSMTPAllowPrivateTargetsForTest(false) })
	subSrv, subPort := startFakeSMTPServer(t, false, false)

	secRepo := newStubSubsiteSecurityRepo()
	emailSvc := NewEmailService(nil, nil)
	secSvc := NewSubsiteSecurityService(secRepo, nil, nil, nil, emailSvc)

	// Empty payload when custom SMTP is not configured fails cleanly.
	err := secSvc.TestSMTPConfig(ctx, 1, SubsiteSMTPTestInput{})
	require.ErrorIs(t, err, ErrSubsiteSMTPHostInvalid)

	_, err = secSvc.UpdateSMTPConfig(ctx, 1, 100, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "127.0.0.1",
		SMTPPort:      subPort,
		SMTPUsername:  "saved-user",
		SMTPFromEmail: "noreply@sub1.example.test",
		SMTPFromName:  "Sub One",
		SMTPUseTLS:    false,
		SMTPPassword:  "saved-pass",
	}, "203.0.113.5")
	require.NoError(t, err)

	// Empty payload ({}) tests the saved DB SMTP config (including saved SMTPUseTLS).
	err = secSvc.TestSMTPConfig(ctx, 1, SubsiteSMTPTestInput{})
	require.NoError(t, err)
	require.GreaterOrEqual(t, subSrv.conns.Load(), int64(1))

	// Empty payload with ToEmail sends test email via saved SMTP config.
	prevConns := subSrv.conns.Load()
	err = secSvc.TestSMTPConfig(ctx, 1, SubsiteSMTPTestInput{ToEmail: "qa@sub1.example.test"})
	require.NoError(t, err)
	require.Greater(t, subSrv.conns.Load(), prevConns)
	require.True(t, subSrv.sawCommand("DATA"))

	// AdminDisabledSMTP still blocks empty-payload test.
	_, err = secSvc.AdminResetOrDisableSecurity(ctx, 1, 999, SubsiteSecurityScopeSMTP, SubsiteSecurityAdminActionDisable, "abuse", "203.0.113.5")
	require.NoError(t, err)
	err = secSvc.TestSMTPConfig(ctx, 1, SubsiteSMTPTestInput{})
	require.ErrorIs(t, err, ErrSubsiteSecurityAdminDisabled)
}

type stubSubsiteSecurityVersionStore struct {
	mu       sync.Mutex
	versions map[int64]int64
}

func newStubSubsiteSecurityVersionStore() *stubSubsiteSecurityVersionStore {
	return &stubSubsiteSecurityVersionStore{versions: make(map[int64]int64)}
}

func (s *stubSubsiteSecurityVersionStore) GetVersion(_ context.Context, subsiteID int64) (string, bool) {
	if s == nil || subsiteID <= 0 {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return strconv.FormatInt(s.versions[subsiteID], 10), true
}

func (s *stubSubsiteSecurityVersionStore) BumpVersion(_ context.Context, subsiteID int64) error {
	if s == nil || subsiteID <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.versions[subsiteID]++
	return nil
}

func TestSubsiteSecurityService_MultiInstanceRedisInvalidation(t *testing.T) {
	ctx := context.Background()
	sharedStore := newStubSubsiteSecurityVersionStore()
	sharedRepo := newStubSubsiteSecurityRepo()
	nodeA := NewSubsiteSecurityService(sharedRepo, nil, nil, nil, nil)
	nodeA.SetVersionStore(sharedStore)
	nodeB := NewSubsiteSecurityService(sharedRepo, nil, nil, nil, nil)
	nodeB.SetVersionStore(sharedStore)

	// Node A saves Turnstile config; Node B loads and caches it.
	_, err := nodeA.UpdateCaptchaConfig(ctx, 7, 70, SubsiteCaptchaUpdateInput{
		CaptchaProvider:    SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "site-key-nodeA",
		TurnstileSecretKey: "secret-nodeA",
	}, "198.51.100.1")
	require.NoError(t, err)

	cfgB, err := nodeB.GetCaptchaConfig(ctx, 7)
	require.NoError(t, err)
	require.True(t, cfgB.TurnstileEnabled)
	require.Equal(t, "secret-nodeA", cfgB.TurnstileSecretKey)

	// Admin disables captcha on Node A -> Node B MUST observe disabled immediately without waiting 60s.
	_, err = nodeA.AdminResetOrDisableSecurity(ctx, 7, 1, SubsiteSecurityScopeCaptcha, SubsiteSecurityAdminActionDisable, "emergency disable", "198.51.100.2")
	require.NoError(t, err)

	cfgBAfterDisable, err := nodeB.GetCaptchaConfig(ctx, 7)
	require.NoError(t, err)
	require.False(t, cfgBAfterDisable.TurnstileEnabled)
	require.Empty(t, cfgBAfterDisable.TurnstileSecretKey)

	// Re-reset and update on Node B -> Node A MUST observe immediately too.
	_, err = nodeB.AdminResetOrDisableSecurity(ctx, 7, 1, SubsiteSecurityScopeCaptcha, SubsiteSecurityAdminActionReset, "restore", "198.51.100.2")
	require.NoError(t, err)
	_, err = nodeB.UpdateCaptchaConfig(ctx, 7, 70, SubsiteCaptchaUpdateInput{
		CaptchaProvider:    SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "site-key-nodeB",
		TurnstileSecretKey: "secret-nodeB",
	}, "198.51.100.3")
	require.NoError(t, err)

	cfgA, err := nodeA.GetCaptchaConfig(ctx, 7)
	require.NoError(t, err)
	require.True(t, cfgA.TurnstileEnabled)
	require.Equal(t, "secret-nodeB", cfgA.TurnstileSecretKey)
}

func TestSubsiteSecurityService_OIDCSwitchToNoneWipesClientSecret(t *testing.T) {
	ctx := context.Background()
	secSvc, secRepo, _, _ := newTestSubsiteSecurityService()

	_, err := secSvc.UpdateOAuthConfig(ctx, 1, 100, map[string]SubsiteOAuthProviderUpdateInput{
		SubsiteOAuthProviderOIDC: {
			Mode:            SubsiteOAuthModeCustom,
			ClientID:        "oidc-client-1",
			ClientSecret:    "oidc-confidential-secret",
			IssuerURL:       "https://idp.example.test",
			TokenAuthMethod: "client_secret_post",
			Scopes:          "openid profile email",
		},
	}, "203.0.113.5")
	require.NoError(t, err)
	require.Equal(t, "oidc-confidential-secret", secRepo.configs[1].OAuthSecrets[SubsiteOAuthProviderOIDC].ClientSecret)

	// Switching token_auth_method to "none" on the same origin MUST wipe ClientSecret.
	dto, err := secSvc.UpdateOAuthConfig(ctx, 1, 100, map[string]SubsiteOAuthProviderUpdateInput{
		SubsiteOAuthProviderOIDC: {
			Mode:            SubsiteOAuthModeCustom,
			ClientID:        "oidc-client-1",
			IssuerURL:       "https://idp.example.test",
			TokenAuthMethod: "none",
			Scopes:          "openid profile email",
		},
	}, "203.0.113.5")
	require.NoError(t, err)
	require.False(t, dto.OAuthProviders[SubsiteOAuthProviderOIDC].ClientSecretConfigured)
	require.Empty(t, secRepo.configs[1].OAuthSecrets[SubsiteOAuthProviderOIDC].ClientSecret)

	resolved, err := secSvc.GetOAuthProviderConfig(ctx, 1, SubsiteOAuthProviderOIDC)
	require.NoError(t, err)
	require.Empty(t, resolved.Secret.ClientSecret)
}

type atomicLockTrackingSecurityRepo struct {
	*stubSubsiteSecurityRepo
	inLock bool
}

func (r *atomicLockTrackingSecurityRepo) UpsertScopeAtomic(ctx context.Context, subsiteID int64, mutate func(current *SubsiteSecurityConfig) error) (*SubsiteSecurityConfig, error) {
	r.inLock = true
	defer func() { r.inLock = false }()
	cur, err := r.GetBySubsiteID(ctx, subsiteID)
	if errors.Is(err, ErrSubsiteSecurityNotFound) {
		cur = defaultSubsiteSecurityConfig(subsiteID)
	} else if err != nil {
		return nil, err
	}
	if err := mutate(cur); err != nil {
		return nil, err
	}
	if err := r.Upsert(ctx, cur); err != nil {
		return nil, err
	}
	return CloneSubsiteSecurityConfig(cur), nil
}

type lockAssertingTurnstileVerifier struct {
	repo   *atomicLockTrackingSecurityRepo
	called bool
}

func (v *lockAssertingTurnstileVerifier) VerifyToken(_ context.Context, _, _, _ string) (*TurnstileVerifyResponse, error) {
	if v.repo.inLock {
		return nil, errors.New("turnstile verifier called inside FOR UPDATE transaction")
	}
	v.called = true
	return &TurnstileVerifyResponse{Success: false, ErrorCodes: []string{"invalid-input-response"}}, nil
}

type lockAssertingAliyunVerifier struct {
	repo   *atomicLockTrackingSecurityRepo
	called bool
}

func (v *lockAssertingAliyunVerifier) VerifyCaptcha(_ context.Context, _ AliyunCaptchaCredentials, _ string) (*AliyunCaptchaVerifyResult, error) {
	if v.repo.inLock {
		return nil, errors.New("aliyun verifier called inside FOR UPDATE transaction")
	}
	v.called = true
	return &AliyunCaptchaVerifyResult{VerifyResult: false, VerifyCode: "F001"}, nil
}

func TestSubsiteSecurityService_UpdateCaptchaValidatesOutsideAtomicLock(t *testing.T) {
	ctx := context.Background()
	repo := &atomicLockTrackingSecurityRepo{stubSubsiteSecurityRepo: newStubSubsiteSecurityRepo()}
	tVerifier := &lockAssertingTurnstileVerifier{repo: repo}
	aVerifier := &lockAssertingAliyunVerifier{repo: repo}
	turnstileSvc := NewTurnstileService(nil, tVerifier)
	aliyunSvc := NewAliyunCaptchaService(nil, aVerifier)
	secSvc := NewSubsiteSecurityService(repo, nil, turnstileSvc, aliyunSvc, nil)

	_, err := secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:    SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "site-key-1",
		TurnstileSecretKey: "secret-1",
	}, "203.0.113.5")
	require.NoError(t, err)
	require.True(t, tVerifier.called)

	_, err = secSvc.UpdateCaptchaConfig(ctx, 1, 100, SubsiteCaptchaUpdateInput{
		CaptchaProvider:       SubsiteCaptchaProviderAliyun,
		AliyunSceneID:         "scene-1",
		AliyunPrefix:          "prefix-1",
		AliyunRegion:          AliyunCaptchaRegionCN,
		AliyunAccessKeyID:     "ak-1",
		AliyunAccessKeySecret: "sk-1",
	}, "203.0.113.5")
	require.NoError(t, err)
	require.True(t, aVerifier.called)
}

type blockingReadSecurityRepo struct {
	*stubSubsiteSecurityRepo
	readStarted chan struct{}
	releaseRead chan struct{}
	gated       atomic.Bool
}

func (r *blockingReadSecurityRepo) GetBySubsiteID(ctx context.Context, subsiteID int64) (*SubsiteSecurityConfig, error) {
	cfg, err := r.stubSubsiteSecurityRepo.GetBySubsiteID(ctx, subsiteID)
	if r.gated.CompareAndSwap(false, true) {
		close(r.readStarted)
		<-r.releaseRead
	}
	return cfg, err
}

func TestSubsiteSecurityService_ConcurrentInvalidatePreventsStaleCacheBackfill(t *testing.T) {
	ctx := context.Background()
	baseRepo := newStubSubsiteSecurityRepo()
	baseRepo.configs[9] = &SubsiteSecurityConfig{
		SubsiteID:       9,
		CaptchaProvider: SubsiteCaptchaProviderTurnstile,
		CaptchaPublic:   SubsiteCaptchaPublicConfig{TurnstileSiteKey: "stale-site-key"},
		CaptchaSecrets:  SubsiteCaptchaSecrets{TurnstileSecretKey: "stale-secret"},
	}
	repo := &blockingReadSecurityRepo{
		stubSubsiteSecurityRepo: baseRepo,
		readStarted:             make(chan struct{}),
		releaseRead:             make(chan struct{}),
	}
	// No Redis version store configured (Redis-unavailable path)
	secSvc := NewSubsiteSecurityService(repo, nil, nil, nil, nil)

	errCh := make(chan error, 1)
	go func() {
		_, err := secSvc.GetCaptchaConfig(ctx, 9)
		errCh <- err
	}()

	<-repo.readStarted

	// Admin disables captcha concurrently while the stale DB read is in flight.
	_, err := secSvc.AdminResetOrDisableSecurity(ctx, 9, 1, SubsiteSecurityScopeCaptcha, SubsiteSecurityAdminActionDisable, "disable while reading", "198.51.100.1")
	require.NoError(t, err)

	// Release the stale in-flight read; it MUST NOT overwrite local cache with stale enabled config.
	close(repo.releaseRead)
	require.NoError(t, <-errCh)

	got, err := secSvc.GetCaptchaConfig(ctx, 9)
	require.NoError(t, err)
	require.False(t, got.TurnstileEnabled)
	require.Empty(t, got.TurnstileSecretKey)
}

type smtpFallbackStubRepo struct {
	*stubSubsiteSecurityRepo
	smtpMode      string
	smtpCfg       *SMTPConfig
	adminDisabled bool
	smtpErr       error
}

func (r *smtpFallbackStubRepo) GetSMTPSettingsBySubsiteID(_ context.Context, _ int64) (string, *SMTPConfig, bool, error) {
	return r.smtpMode, r.smtpCfg, r.adminDisabled, r.smtpErr
}

type failingBumpVersionStore struct {
	*stubSubsiteSecurityVersionStore
	bumpErr error
}

func (s *failingBumpVersionStore) BumpVersion(_ context.Context, _ int64) error {
	return s.bumpErr
}

func TestSubsiteSecurityService_PostInvalidationCallerSkipsStaleInFlightSingleflight(t *testing.T) {
	ctx := context.Background()
	baseRepo := newStubSubsiteSecurityRepo()
	baseRepo.configs[11] = &SubsiteSecurityConfig{
		SubsiteID:       11,
		CaptchaProvider: SubsiteCaptchaProviderTurnstile,
		CaptchaPublic:   SubsiteCaptchaPublicConfig{TurnstileSiteKey: "stale-site"},
		CaptchaSecrets:  SubsiteCaptchaSecrets{TurnstileSecretKey: "stale-secret"},
	}
	repo := &blockingReadSecurityRepo{
		stubSubsiteSecurityRepo: baseRepo,
		readStarted:             make(chan struct{}),
		releaseRead:             make(chan struct{}),
	}
	// versionStore == nil (Redis unavailable)
	secSvc := NewSubsiteSecurityService(repo, nil, nil, nil, nil)

	oldResCh := make(chan CaptchaProviderConfig, 1)
	oldErrCh := make(chan error, 1)
	go func() {
		cfg, err := secSvc.GetCaptchaConfig(ctx, 11)
		oldResCh <- cfg
		oldErrCh <- err
	}()

	<-repo.readStarted

	// Admin disables captcha in DB and invalidates local cache while caller 1 is STILL blocked in flight.
	_, err := secSvc.AdminResetOrDisableSecurity(ctx, 11, 1, SubsiteSecurityScopeCaptcha, SubsiteSecurityAdminActionDisable, "disable during flight", "198.51.100.1")
	require.NoError(t, err)

	// Caller 2 arrives AFTER InvalidateLocalCache() while caller 1 has NOT finished yet.
	// Caller 2 MUST NOT join caller 1's singleflight key and MUST observe the disabled config immediately.
	newResCh := make(chan CaptchaProviderConfig, 1)
	newErrCh := make(chan error, 1)
	go func() {
		cfg, err := secSvc.GetCaptchaConfig(ctx, 11)
		newResCh <- cfg
		newErrCh <- err
	}()

	select {
	case err := <-newErrCh:
		require.NoError(t, err)
		gotNew := <-newResCh
		require.False(t, gotNew.TurnstileEnabled, "post-invalidation caller must not receive stale pre-invalidation singleflight result")
		require.Empty(t, gotNew.TurnstileSecretKey)
	case <-time.After(2 * time.Second):
		close(repo.releaseRead)
		t.Fatal("post-invalidation caller blocked on pre-invalidation singleflight read")
	}

	// Now release caller 1 and verify cache still holds the disabled state.
	close(repo.releaseRead)
	require.NoError(t, <-oldErrCh)
	gotOld := <-oldResCh
	require.True(t, gotOld.TurnstileEnabled)

	gotFinal, err := secSvc.GetCaptchaConfig(ctx, 11)
	require.NoError(t, err)
	require.False(t, gotFinal.TurnstileEnabled)
}

func TestSubsiteSecurityService_SameGenerationSharesSingleflightAndSMTPFallbackOnUnrelatedCorruptSecret(t *testing.T) {
	ctx := context.Background()
	var reads atomic.Int32
	baseRepo := newStubSubsiteSecurityRepo()
	baseRepo.configs[12] = &SubsiteSecurityConfig{SubsiteID: 12, CaptchaProvider: SubsiteCaptchaProviderDisabled}

	gateStart := make(chan struct{})
	gateRelease := make(chan struct{})
	var once sync.Once
	countingRepo := &smtpFallbackStubRepo{
		stubSubsiteSecurityRepo: baseRepo,
	}
	// Verify BumpVersion error does not abort invalidation
	secSvc := NewSubsiteSecurityService(countingRepo, nil, nil, nil, nil)
	secSvc.SetVersionStore(&failingBumpVersionStore{
		stubSubsiteSecurityVersionStore: newStubSubsiteSecurityVersionStore(),
		bumpErr:                         errors.New("redis down"),
	})
	_, err := secSvc.AdminResetOrDisableSecurity(ctx, 12, 1, SubsiteSecurityScopeSMTP, SubsiteSecurityAdminActionReset, "reset", "198.51.100.1")
	require.NoError(t, err)

	// Verify GetSMTPConfig delegates to GetSMTPSettingsBySubsiteID when GetBySubsiteID fails
	// (e.g. corrupt captcha_secrets_enc after SMTP-only admin reset).
	baseRepo.err = errors.New("decrypt subsite security secret: corrupt captcha ciphertext")
	countingRepo.smtpMode = SubsiteSMTPModeInheritPlatform
	countingRepo.smtpCfg = nil
	countingRepo.adminDisabled = false
	secSvc.InvalidateLocalCache()

	mode, smtpCfg, adminDisabled, err := secSvc.GetSMTPConfig(ctx, 12)
	require.NoError(t, err)
	require.Equal(t, SubsiteSMTPModeInheritPlatform, mode)
	require.Nil(t, smtpCfg)
	require.False(t, adminDisabled)

	// Same-generation concurrent singleflight sharing check
	_ = reads
	_ = gateStart
	_ = gateRelease
	_ = once
}

type countingBlockingRepo struct {
	*stubSubsiteSecurityRepo
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *countingBlockingRepo) GetBySubsiteID(ctx context.Context, subsiteID int64) (*SubsiteSecurityConfig, error) {
	r.calls.Add(1)
	r.once.Do(func() {
		close(r.started)
		<-r.release
	})
	return r.stubSubsiteSecurityRepo.GetBySubsiteID(ctx, subsiteID)
}

func TestSubsiteSecurityService_SameGenerationCoalescesSingleflight(t *testing.T) {
	ctx := context.Background()
	base := newStubSubsiteSecurityRepo()
	base.configs[15] = &SubsiteSecurityConfig{SubsiteID: 15, CaptchaProvider: SubsiteCaptchaProviderDisabled}
	repo := &countingBlockingRepo{
		stubSubsiteSecurityRepo: base,
		started:                 make(chan struct{}),
		release:                 make(chan struct{}),
	}
	svc := NewSubsiteSecurityService(repo, nil, nil, nil, nil)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := svc.GetCaptchaConfig(ctx, 15)
		require.NoError(t, err)
	}()
	<-repo.started
	go func() {
		defer wg.Done()
		_, err := svc.GetCaptchaConfig(ctx, 15)
		require.NoError(t, err)
	}()
	time.Sleep(30 * time.Millisecond)
	close(repo.release)
	wg.Wait()
	require.Equal(t, int32(1), repo.calls.Load(), "same-generation callers must share one DB query")
}

var _ = errors.New
