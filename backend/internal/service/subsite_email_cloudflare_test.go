//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

func TestSubsiteSecurityService_CloudflareEmailLifecycleAndOriginBinding(t *testing.T) {
	ctx := context.Background()
	var (
		suppressionsCalls atomic.Int32
		sendCalls         atomic.Int32
		lastFromName      atomic.Value
	)

	const testToken = "cf-subsite-tok-001"
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10101,"message":"email.sending.error.authentication.unauthorized"}],"result":null}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/accounts/0123456789abcdef0123456789abcdef/email/sending/suppressions":
			suppressionsCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/accounts/0123456789abcdef0123456789abcdef/email/sending/send":
			var body struct {
				From struct {
					Address string `json:"address"`
					Name    string `json:"name"`
				} `json:"from"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastFromName.Store(body.From.Name)
			sendCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<sub-cf@example.test>","delivered":["user@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cfSrv.Close()
	withCloudflareTestEnv(t, cfSrv.URL)

	secRepo := newStubSubsiteSecurityRepo()
	emailSvc := NewEmailService(&settingRepoStub{values: map[string]string{}}, nil)
	secSvc := NewSubsiteSecurityService(secRepo, nil, nil, nil, emailSvc)
	emailSvc.SetSubsiteSecurityReader(secSvc)

	// 1. Reject invalid provider or invalid account ID.
	_, err := secSvc.UpdateSMTPConfig(ctx, 55, 550, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPProvider:  "invalid-provider",
		SMTPFromEmail: "noreply@sub55.example.test",
		SMTPPassword:  testToken,
	}, "198.51.100.1")
	require.ErrorIs(t, err, ErrSubsiteSMTPProviderInvalid)

	_, err = secSvc.UpdateSMTPConfig(ctx, 55, 550, SubsiteSMTPUpdateInput{
		SMTPMode:                SubsiteSMTPModeCustom,
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "../evil",
		SMTPFromEmail:           "noreply@sub55.example.test",
		SMTPPassword:            testToken,
	}, "198.51.100.1")
	require.ErrorIs(t, err, ErrSubsiteCloudflareAccountIDInvalid)

	// 2. Save valid Cloudflare Email Service config without SMTP host/port.
	dto, err := secSvc.UpdateSMTPConfig(ctx, 55, 550, SubsiteSMTPUpdateInput{
		SMTPMode:                SubsiteSMTPModeCustom,
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "0123456789ABCDEF0123456789ABCDEF",
		SMTPFromEmail:           "noreply@sub55.example.test",
		SMTPFromName:            "",
		SMTPPassword:            testToken,
	}, "198.51.100.1")
	require.NoError(t, err)
	require.Equal(t, SubsiteSMTPModeCustom, dto.SMTPMode)
	require.Equal(t, email.EmailRelayProviderCloudflare, dto.SMTPProvider)
	require.Equal(t, "0123456789abcdef0123456789abcdef", dto.SMTPCloudflareAccountID)
	require.True(t, dto.SMTPPasswordConfigured)
	require.Empty(t, dto.SMTPHost)

	// 3. Updating non-origin field (FromName) without token preserves stored token.
	dto, err = secSvc.UpdateSMTPConfig(ctx, 55, 550, SubsiteSMTPUpdateInput{
		SMTPMode:                SubsiteSMTPModeCustom,
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "0123456789abcdef0123456789abcdef",
		SMTPFromEmail:           "noreply@sub55.example.test",
		SMTPFromName:            "Acme Brand",
	}, "198.51.100.1")
	require.NoError(t, err)
	require.True(t, dto.SMTPPasswordConfigured)

	// 4. Changing Account ID without supplying a new token MUST reject (credential-origin binding).
	_, err = secSvc.UpdateSMTPConfig(ctx, 55, 550, SubsiteSMTPUpdateInput{
		SMTPMode:                SubsiteSMTPModeCustom,
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "fedcba9876543210fedcba9876543210",
		SMTPFromEmail:           "noreply@sub55.example.test",
	}, "198.51.100.1")
	require.ErrorIs(t, err, ErrSubsiteCloudflareTokenRequired)

	// 5. Switching from Cloudflare -> SMTP without supplying an SMTP password MUST reject (no token reuse).
	_, err = secSvc.UpdateSMTPConfig(ctx, 55, 550, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPProvider:  email.EmailRelayProviderSMTP,
		SMTPHost:      "smtp.sub55.example.test",
		SMTPPort:      587,
		SMTPUsername:  "u",
		SMTPFromEmail: "noreply@sub55.example.test",
		SMTPUseTLS:    true,
	}, "198.51.100.1")
	require.ErrorIs(t, err, ErrSubsiteSMTPPasswordRequired)

	// 6. Test connection (empty payload -> uses saved Cloudflare config) and test send with saved token.
	require.NoError(t, secSvc.TestSMTPConfig(ctx, 55, SubsiteSMTPTestInput{}))
	require.Equal(t, int32(1), suppressionsCalls.Load())

	require.NoError(t, secSvc.TestSMTPConfig(ctx, 55, SubsiteSMTPTestInput{
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "0123456789abcdef0123456789abcdef",
		SMTPFromEmail:           "noreply@sub55.example.test",
		ToEmail:                 "user@example.test",
	}))
	require.Equal(t, int32(1), sendCalls.Load())

	// 7. Test connection rejects changed account ID without new token.
	err = secSvc.TestSMTPConfig(ctx, 55, SubsiteSMTPTestInput{
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "fedcba9876543210fedcba9876543210",
		SMTPFromEmail:           "noreply@sub55.example.test",
	})
	require.ErrorIs(t, err, ErrSubsiteCloudflareTokenRequired)

	// 8. EmailService.GetSMTPConfig & SendEmail resolve subsite Cloudflare config even when platform SMTP is empty!
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           55,
		Status:       SubsiteStatusActive,
		SiteName:     "Acme Portal",
		Domain:       "sub55.example.test",
		DomainStatus: SubsiteDomainStatusActive,
	})
	resolved, err := emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, email.EmailRelayProviderCloudflare, resolved.Provider)
	require.Equal(t, "0123456789abcdef0123456789abcdef", resolved.AccountID)
	require.Equal(t, "Acme Brand", resolved.FromName)

	require.NoError(t, emailSvc.SendEmail(subCtx, "user@example.test", "Verify Code", "<p>Code: 123456</p>"))
	require.Equal(t, int32(2), sendCalls.Load())
	require.Equal(t, "Acme Brand", lastFromName.Load())

	// 9. When subsite FromName is blank, white-label tenant SiteName is applied automatically.
	_, err = secSvc.UpdateSMTPConfig(ctx, 55, 550, SubsiteSMTPUpdateInput{
		SMTPMode:                SubsiteSMTPModeCustom,
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "0123456789abcdef0123456789abcdef",
		SMTPFromEmail:           "noreply@sub55.example.test",
		SMTPFromName:            "",
	}, "198.51.100.1")
	require.NoError(t, err)
	require.NoError(t, emailSvc.SendEmail(subCtx, "user@example.test", "Verify Code", "<p>Code: 654321</p>"))
	require.Equal(t, "Acme Portal", lastFromName.Load())

	// 10. Mixed-version guard: if an older writer overwrites smtp_host + smtp_password_enc
	// without resetting smtp_provider='cloudflare', never treat the SMTP password as a Cloudflare token.
	storedCfg, err := secRepo.GetBySubsiteID(ctx, 55)
	require.NoError(t, err)
	storedCfg.SMTPHost = "smtp.legacy-overwrite.example.test"
	storedCfg.SMTPPort = 587
	storedCfg.SMTPPassword = "legacy-smtp-password"
	require.NoError(t, secRepo.Upsert(ctx, storedCfg))
	secSvc.InvalidateLocalCache()

	resolvedLegacy, err := emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, email.EmailRelayProviderSMTP, resolvedLegacy.Provider)
	require.Equal(t, "smtp.legacy-overwrite.example.test", resolvedLegacy.Host)
	require.Equal(t, "legacy-smtp-password", resolvedLegacy.Password)

	// Saving or testing Cloudflare without a fresh token after a legacy SMTP overwrite MUST reject.
	_, err = secSvc.UpdateSMTPConfig(ctx, 55, 550, SubsiteSMTPUpdateInput{
		SMTPMode:                SubsiteSMTPModeCustom,
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "0123456789abcdef0123456789abcdef",
		SMTPFromEmail:           "noreply@sub55.example.test",
	}, "198.51.100.1")
	require.ErrorIs(t, err, ErrSubsiteCloudflareTokenRequired)

	err = secSvc.TestSMTPConfig(ctx, 55, SubsiteSMTPTestInput{
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "0123456789abcdef0123456789abcdef",
		SMTPFromEmail:           "noreply@sub55.example.test",
	})
	require.ErrorIs(t, err, ErrSubsiteCloudflareTokenRequired)
}

func TestSubsiteEmailVerify_DefaultsOffAndAllowsCustomCloudflareOptIn(t *testing.T) {
	ctx := context.Background()
	subID := int64(56)
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID:           subID,
		Status:       SubsiteStatusActive,
		SiteName:     "Partner Cloud",
		Domain:       "partner56.example.test",
		DomainStatus: SubsiteDomainStatusActive,
	})

	settingRepo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyRegistrationEnabled:  "true",
			SettingKeyEmailVerifyEnabled:   "true",
			SettingKeyPasswordResetEnabled: "true",
		},
	}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, nil, nil, nil, nil)
	settingSvc.SetSubsiteSecurityReader(secSvc)

	// 1. Main site keeps email_verify_enabled=true and password_reset_enabled=true.
	require.True(t, settingSvc.IsEmailVerifyEnabled(ctx))
	require.True(t, settingSvc.IsPasswordResetEnabled(ctx))
	mainPub, err := settingSvc.GetPublicSettings(ctx)
	require.NoError(t, err)
	require.True(t, mainPub.EmailVerifyEnabled)
	require.True(t, mainPub.PasswordResetEnabled)

	// 2. Default subsite does NOT inherit main-site email_verify_enabled (must default to false),
	//    while password_reset_enabled remains available when platform enables it and subsite SMTP is not disabled.
	require.False(t, settingSvc.IsEmailVerifyEnabled(subCtx))
	require.True(t, settingSvc.IsPasswordResetEnabled(subCtx))
	subPub, err := settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, subPub.EmailVerifyEnabled)
	require.True(t, subPub.PasswordResetEnabled)

	// 3. Configuring custom Cloudflare sender email without toggling email_verify_enabled keeps registration verify OFF.
	dto, err := secSvc.UpdateSMTPConfig(ctx, subID, 560, SubsiteSMTPUpdateInput{
		SMTPMode:                SubsiteSMTPModeCustom,
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "0123456789abcdef0123456789abcdef",
		SMTPFromEmail:           "noreply@partner56.example.test",
		SMTPFromName:            "Partner Cloud",
		SMTPPassword:            "cf-partner-token-56",
	}, "198.51.100.1")
	require.NoError(t, err)
	require.False(t, dto.EmailVerifyEnabled)
	require.False(t, settingSvc.IsEmailVerifyEnabled(subCtx))

	// 4. Subsite owner can explicitly opt in to registration email verification with their custom Cloudflare sender.
	enableVerify := true
	dto, err = secSvc.UpdateSMTPConfig(ctx, subID, 560, SubsiteSMTPUpdateInput{
		SMTPMode:                SubsiteSMTPModeCustom,
		SMTPProvider:            email.EmailRelayProviderCloudflare,
		SMTPCloudflareAccountID: "0123456789abcdef0123456789abcdef",
		SMTPFromEmail:           "noreply@partner56.example.test",
		SMTPFromName:            "Partner Cloud",
		EmailVerifyEnabled:      &enableVerify,
	}, "198.51.100.1")
	require.NoError(t, err)
	require.True(t, dto.EmailVerifyEnabled)
	require.True(t, settingSvc.IsEmailVerifyEnabled(subCtx))
	subPub, err = settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.True(t, subPub.EmailVerifyEnabled)
	require.True(t, subPub.PasswordResetEnabled)

	// 5. Disabling email delivery on subsite forces email_verify_enabled=false and disables password reset on subsite.
	dto, err = secSvc.UpdateSMTPConfig(ctx, subID, 560, SubsiteSMTPUpdateInput{
		SMTPMode:           SubsiteSMTPModeDisabled,
		EmailVerifyEnabled: &enableVerify,
	}, "198.51.100.1")
	require.NoError(t, err)
	require.False(t, dto.EmailVerifyEnabled)
	require.False(t, settingSvc.IsEmailVerifyEnabled(subCtx))
	require.False(t, settingSvc.IsPasswordResetEnabled(subCtx))
	subPub, err = settingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, subPub.EmailVerifyEnabled)
	require.False(t, subPub.PasswordResetEnabled)

	// Main site remains unaffected throughout.
	require.True(t, settingSvc.IsEmailVerifyEnabled(ctx))
	require.True(t, settingSvc.IsPasswordResetEnabled(ctx))

	// 6. Fail-closed on subsite security read error: never treat a DB read failure as verification disabled.
	errReader := &failingEmailVerifySecurityReader{err: errors.New("db timeout")}
	errSettingSvc := NewSettingService(settingRepo, &config.Config{})
	errSettingSvc.SetSubsiteSecurityReader(errReader)
	enabled, checkErr := errSettingSvc.IsEmailVerifyEnabledChecked(subCtx)
	require.Error(t, checkErr)
	require.False(t, enabled)
	require.True(t, errSettingSvc.IsEmailVerifyEnabled(subCtx), "transient subsite security read error must fail closed")
	require.False(t, errSettingSvc.IsPasswordResetEnabled(subCtx), "transient subsite security read error must fail closed for password reset")
	errPub, err := errSettingSvc.GetPublicSettings(subCtx)
	require.NoError(t, err)
	require.False(t, errPub.PasswordResetEnabled)

	// 7. Register CAPTCHA exemption must NOT trigger when subsite email-verify policy read fails.
	authSvc := &AuthService{settingService: errSettingSvc}
	captchaErr := authSvc.VerifyCaptchaForRegister(subCtx, CaptchaProof{}, "198.51.100.1", "123456")
	require.ErrorIs(t, captchaErr, ErrServiceUnavailable, "failed subsite policy read must reject CAPTCHA exemption instead of returning nil")
}

type failingEmailVerifySecurityReader struct {
	err error
}

func (f *failingEmailVerifySecurityReader) GetPublicSecurity(context.Context, int64) (*SubsitePublicSecurity, error) {
	return nil, f.err
}
func (f *failingEmailVerifySecurityReader) GetCaptchaConfig(context.Context, int64) (CaptchaProviderConfig, error) {
	return CaptchaProviderConfig{}, f.err
}
func (f *failingEmailVerifySecurityReader) GetOAuthProviderConfig(context.Context, int64, string) (*SubsiteResolvedOAuthConfig, error) {
	return nil, f.err
}
func (f *failingEmailVerifySecurityReader) GetSMTPConfig(context.Context, int64) (string, *email.SMTPConfig, bool, error) {
	return "", nil, false, f.err
}
