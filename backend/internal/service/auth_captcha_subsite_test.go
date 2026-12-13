//go:build unit

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/stretchr/testify/require"
)

type turnstileSecretSpy struct {
	called     int
	lastSecret string
	lastToken  string
	hostname   string
}

func (s *turnstileSecretSpy) VerifyToken(_ context.Context, secretKey, token, _ string) (*captcha.TurnstileVerifyResponse, error) {
	s.called++
	s.lastSecret = secretKey
	s.lastToken = token
	return &captcha.TurnstileVerifyResponse{
		Success:  true,
		Hostname: s.hostname,
	}, nil
}

type failingSubsiteSecurityReader struct {
	SubsiteSecurityReader
	err error
}

func (f *failingSubsiteSecurityReader) GetCaptchaConfig(context.Context, int64) (CaptchaProviderConfig, error) {
	return CaptchaProviderConfig{}, f.err
}

func TestAuthService_SubsiteCaptcha_DefaultOffIgnoresTurnstileRequired(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{
		Server:    config.ServerConfig{Mode: "release"},
		Turnstile: config.TurnstileConfig{Required: true},
	}
	platformSettings := map[string]string{
		SettingKeyTurnstileEnabled:   "true",
		SettingKeyTurnstileSecretKey: "platform-secret-never-used-on-subsite",
	}

	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, nil, nil, nil, nil)
	settingSvc := NewSettingService(&settingRepoStub{values: platformSettings}, cfg)
	settingSvc.SetSubsiteSecurityReader(secSvc)

	turnstileSpy := &turnstileSecretSpy{hostname: "main.example.test"}
	turnstileSvc := NewTurnstileService(settingSvc, turnstileSpy)
	authSvc := NewAuthService(nil, &userRepoStub{}, nil, nil, cfg, settingSvc, nil, turnstileSvc, nil, nil, nil, nil, nil)

	// Main site requires Turnstile
	err := authSvc.VerifyCaptcha(ctx, CaptchaProof{}, "203.0.113.10")
	require.ErrorIs(t, err, captcha.ErrTurnstileVerificationFailed)

	// Active subsite defaults to disabled and ignores cfg.Turnstile.Required=true!
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: 5, Status: SubsiteStatusActive, Domain: "sub5.example.test", DomainStatus: SubsiteDomainStatusActive,
	})
	require.False(t, settingSvc.IsTurnstileEnabled(subCtx))
	require.Empty(t, settingSvc.GetTurnstileSecretKey(subCtx))
	require.False(t, settingSvc.IsTencentCaptchaEnabled(subCtx))
	require.NoError(t, authSvc.VerifyCaptcha(subCtx, CaptchaProof{}, "203.0.113.10"))
	require.Zero(t, turnstileSpy.called)
}

func TestAuthService_SubsiteCustomTurnstile_UsesSubsiteSecretAndEnforcesTenantDomain(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{
		Server:    config.ServerConfig{Mode: "release"},
		Turnstile: config.TurnstileConfig{Required: true},
	}
	platformSettings := map[string]string{
		SettingKeyTurnstileEnabled:   "true",
		SettingKeyTurnstileSecretKey: "platform-secret-key",
	}

	secRepo := newStubSubsiteSecurityRepo()
	subTurnstileSpy := &turnstileSecretSpy{hostname: "sub5.example.test"}
	settingSvc := NewSettingService(&settingRepoStub{values: platformSettings}, cfg)
	turnstileSvc := NewTurnstileService(settingSvc, subTurnstileSpy)
	secSvc := NewSubsiteSecurityService(secRepo, nil, turnstileSvc, nil, nil)
	settingSvc.SetSubsiteSecurityReader(secSvc)

	authSvc := NewAuthService(nil, &userRepoStub{}, nil, nil, cfg, settingSvc, nil, turnstileSvc, nil, nil, nil, nil, nil)

	_, err := secSvc.UpdateCaptchaConfig(ctx, 5, 50, SubsiteCaptchaUpdateInput{
		CaptchaProvider:    SubsiteCaptchaProviderTurnstile,
		TurnstileSiteKey:   "sub5-site-key",
		TurnstileSecretKey: "sub5-secret-key",
	}, "198.51.100.1")
	require.NoError(t, err)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: 5, Status: SubsiteStatusActive, Domain: "sub5.example.test", DomainStatus: SubsiteDomainStatusActive,
	})

	// Matching subsite domain + subsite secret succeeds.
	subTurnstileSpy.called = 0
	subTurnstileSpy.hostname = "sub5.example.test"
	require.NoError(t, authSvc.VerifyCaptcha(subCtx, CaptchaProof{TurnstileToken: "tok-ok"}, "203.0.113.10"))
	require.Equal(t, 1, subTurnstileSpy.called)
	require.Equal(t, "sub5-secret-key", subTurnstileSpy.lastSecret)

	// Cross-domain Turnstile token (e.g., solved on main.example.test or sub6.example.test) rejected.
	subTurnstileSpy.hostname = "main.example.test"
	require.ErrorIs(t, authSvc.VerifyCaptcha(subCtx, CaptchaProof{TurnstileToken: "tok-cross"}, "203.0.113.10"), captcha.ErrTurnstileVerificationFailed)

	// Missing hostname in Turnstile response fails closed on active subsite.
	subTurnstileSpy.hostname = ""
	require.ErrorIs(t, authSvc.VerifyCaptcha(subCtx, CaptchaProof{TurnstileToken: "tok-empty-host"}, "203.0.113.10"), captcha.ErrTurnstileVerificationFailed)
}

func TestAuthService_SubsiteCustomTencentAndFailClosedOnReaderError(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{Server: config.ServerConfig{Mode: "release"}}
	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, nil, nil, nil, nil)
	settingSvc := NewSettingService(&settingRepoStub{values: map[string]string{}}, cfg)
	settingSvc.SetSubsiteSecurityReader(secSvc)

	tcVerifier := &tencentCaptchaVerifierStub{response: &captcha.TencentCaptchaVerifyResponse{CaptchaCode: 1}}
	authSvc := NewAuthService(nil, &userRepoStub{}, nil, nil, cfg, settingSvc, nil, nil, nil, nil, nil, nil, nil)
	authSvc.SetTencentCaptchaService(NewTencentCaptchaService(settingSvc, tcVerifier))

	_, err := secSvc.UpdateCaptchaConfig(ctx, 8, 80, SubsiteCaptchaUpdateInput{
		CaptchaProvider:       SubsiteCaptchaProviderTencent,
		TencentAppID:          "8880001",
		TencentRegion:         captcha.TencentCaptchaRegionINTL,
		TencentAppSecretKey:   "sub8-app-sec",
		TencentCloudSecretID:  "sub8-cid",
		TencentCloudSecretKey: "sub8-ckey",
	}, "198.51.100.1")
	require.NoError(t, err)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: 8, Status: SubsiteStatusActive, Domain: "sub8.example.test", DomainStatus: SubsiteDomainStatusActive,
	})
	require.True(t, settingSvc.IsTencentCaptchaEnabled(subCtx))
	require.NoError(t, authSvc.VerifyCaptcha(subCtx, CaptchaProof{TencentTicket: "t-ok", TencentRandstr: "@r"}, "203.0.113.10"))
	require.Equal(t, 1, tcVerifier.calls)
	require.Equal(t, uint64(8880001), tcVerifier.credentials.AppID)
	require.Equal(t, "captcha.intl.tencentcloudapi.com", tcVerifier.credentials.Endpoint)

	// Fail closed when SubsiteSecurityReader errors
	settingSvc.SetSubsiteSecurityReader(&failingSubsiteSecurityReader{err: errors.New("db down")})
	require.ErrorIs(t, authSvc.VerifyCaptcha(subCtx, CaptchaProof{}, "203.0.113.10"), ErrServiceUnavailable)
}
