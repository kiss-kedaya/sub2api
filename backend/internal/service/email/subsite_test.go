//go:build unit

package email

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestEmailService_SafeDialBlocksSSRFAndDNSRebinding(t *testing.T) {
	// Temporarily disable private target allowance to test real SSRF blocking.
	SetSMTPAllowPrivateTargetsForTest(false)
	t.Cleanup(func() { SetSMTPAllowPrivateTargetsForTest(true) })

	svc := NewEmailService(nil, nil)

	// 1. Literal private / loopback / metadata targets blocked with generic ErrSMTPTargetBlocked.
	for _, host := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "localhost"} {
		err := svc.TestSMTPConnectionWithConfigContext(context.Background(), &SMTPConfig{
			Host:     host,
			Port:     25,
			Username: "u",
			Password: "p",
			From:     "a@example.com",
			UseTLS:   true,
		})
		require.ErrorIs(t, err, ErrSMTPTargetBlocked, "host %q must be blocked", host)
		require.NotContains(t, err.Error(), host)
		require.NotContains(t, err.Error(), ":25")
	}

	// 2. DNS rebinding / private DNS resolution blocked via urlvalidator.WithResolver.
	rebindCtx := urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.254.0.9")}, nil
	})
	err := svc.TestSMTPConnectionWithConfigContext(rebindCtx, &SMTPConfig{
		Host:     "rebind.attacker.example",
		Port:     587,
		Username: "u",
		Password: "p",
		From:     "a@example.com",
		UseTLS:   false,
	})
	require.ErrorIs(t, err, ErrSMTPTargetBlocked)
	require.NotContains(t, err.Error(), "10.254.0.9")
}

func TestEmailService_CRLFInjectionStrictlyRejectedOnSubsite(t *testing.T) {
	svc := NewEmailService(nil, nil)
	subCtx := WithSubsiteTenantInfo(context.Background(), SubsiteTenantInfo{
		ID:          3,
		DisplayName: "sub3.example.test",
		Active:      true,
	})

	cases := []struct {
		name    string
		cfg     *SMTPConfig
		to      string
		subject string
	}{
		{"host", &SMTPConfig{Host: "smtp.example.com\r\nEvil", Port: 587, Username: "u", Password: "p", From: "a@b.com"}, "u@b.com", "hi"},
		{"username", &SMTPConfig{Host: "smtp.example.com", Port: 587, Username: "u\nBcc:x@y.com", Password: "p", From: "a@b.com"}, "u@b.com", "hi"},
		{"from", &SMTPConfig{Host: "smtp.example.com", Port: 587, Username: "u", Password: "p", From: "a@b.com\r\nBcc:x@y.com"}, "u@b.com", "hi"},
		{"from_name", &SMTPConfig{Host: "smtp.example.com", Port: 587, Username: "u", Password: "p", From: "a@b.com", FromName: "Name\r\nBcc:x@y.com"}, "u@b.com", "hi"},
		{"to", &SMTPConfig{Host: "smtp.example.com", Port: 587, Username: "u", Password: "p", From: "a@b.com"}, "u@b.com\r\nBcc:x@y.com", "hi"},
		{"subject", &SMTPConfig{Host: "smtp.example.com", Port: 587, Username: "u", Password: "p", From: "a@b.com"}, "u@b.com", "Hi\r\nBcc:x@y.com"},
		{"nul_byte", &SMTPConfig{Host: "smtp.example.com", Port: 587, Username: "u", Password: "p", From: "a@b.com"}, "u@b.com", "Hi\x00"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := svc.SendEmailWithConfigContext(subCtx, tc.cfg, tc.to, tc.subject, "<p>ok</p>")
			require.ErrorIs(t, err, ErrSubsiteSMTPHeaderInjection)
		})
	}
}

type stubSubsiteSMTPReader struct {
	mode          string
	cfg           *SMTPConfig
	adminDisabled bool
	err           error
}

func (r *stubSubsiteSMTPReader) GetSMTPConfig(context.Context, int64) (string, *SMTPConfig, bool, error) {
	return r.mode, r.cfg, r.adminDisabled, r.err
}

func TestEmailService_GetSMTPConfig_SubsiteResolutionAndFallback(t *testing.T) {
	ctx := context.Background()
	platformSettings := map[string]string{
		SettingKeySMTPHost:     "smtp.platform.example",
		SettingKeySMTPPort:     "587",
		SettingKeySMTPUsername: "plat-user",
		SettingKeySMTPPassword: "plat-password",
		SettingKeySMTPFrom:     "noreply@platform.example",
		SettingKeySMTPUseTLS:   "true",
	}

	reader := &stubSubsiteSMTPReader{mode: "inherit_platform"}
	emailSvc := NewEmailService(&countingSMTPSettingRepo{values: platformSettings}, nil)
	emailSvc.SetSubsiteSecurityReader(reader)

	subCtx := WithSubsiteTenantInfo(ctx, SubsiteTenantInfo{
		ID:          12,
		DisplayName: "sub12.example.test",
		Active:      true,
	})

	// 1. Default (inherit_platform) -> uses platform SMTP
	got, err := emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "smtp.platform.example", got.Host)
	require.Equal(t, "sub12.example.test", got.FromName)

	// 2. Custom SMTP configured -> uses subsite SMTP
	reader.mode = SubsiteSMTPModeCustom
	reader.cfg = &SMTPConfig{
		Host:     "smtp.sub12.example",
		Port:     465,
		Username: "sub12-user",
		Password: "sub12-pass",
		From:     "noreply@sub12.example.test",
		FromName: "Sub12",
		UseTLS:   true,
	}
	got, err = emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "smtp.sub12.example", got.Host)
	require.Equal(t, 465, got.Port)
	require.Equal(t, "sub12-pass", got.Password)

	// 3. Subsite SMTP disabled -> ErrEmailNotConfigured
	reader.mode = SubsiteSMTPModeDisabled
	_, err = emailSvc.GetSMTPConfig(subCtx)
	require.ErrorIs(t, err, ErrEmailNotConfigured)

	// 4. Super-admin disabled custom SMTP -> falls back to platform SMTP
	reader.adminDisabled = true
	got, err = emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "smtp.platform.example", got.Host)

	// 5. Security reader failure -> fail closed
	reader.err = errors.New("db error")
	_, err = emailSvc.GetSMTPConfig(subCtx)
	require.Error(t, err)
}
