//go:build unit

package service

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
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
	subCtx := WithSubsiteTenant(context.Background(), &SubsiteTenant{
		ID: 3, Status: SubsiteStatusActive, Domain: "sub3.example.test", DomainStatus: SubsiteDomainStatusActive,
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

	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, nil, nil, nil, nil)
	emailSvc := NewEmailService(&settingRepoStub{values: platformSettings}, nil)
	emailSvc.SetSubsiteSecurityReader(secSvc)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: 12, Status: SubsiteStatusActive, Domain: "sub12.example.test", DomainStatus: SubsiteDomainStatusActive,
	})

	// 1. Default (inherit_platform) -> uses platform SMTP
	got, err := emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "smtp.platform.example", got.Host)

	// 2. Custom SMTP configured -> uses subsite SMTP
	_, err = secSvc.UpdateSMTPConfig(ctx, 12, 120, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "smtp.sub12.example",
		SMTPPort:      465,
		SMTPUsername:  "sub12-user",
		SMTPFromEmail: "noreply@sub12.example.test",
		SMTPFromName:  "Sub12",
		SMTPUseTLS:    true,
		SMTPPassword:  "sub12-pass",
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	got, err = emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "smtp.sub12.example", got.Host)
	require.Equal(t, 465, got.Port)
	require.Equal(t, "sub12-pass", got.Password)

	// 3. Subsite SMTP disabled -> ErrEmailNotConfigured
	_, err = secSvc.UpdateSMTPConfig(ctx, 12, 120, SubsiteSMTPUpdateInput{
		SMTPMode: SubsiteSMTPModeDisabled,
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	_, err = emailSvc.GetSMTPConfig(subCtx)
	require.ErrorIs(t, err, ErrEmailNotConfigured)

	// 4. Super-admin disabled custom SMTP -> falls back to platform SMTP
	_, err = secSvc.AdminResetOrDisableSecurity(ctx, 12, 1, SubsiteSecurityScopeSMTP, SubsiteSecurityAdminActionDisable, "spam", "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	got, err = emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "smtp.platform.example", got.Host)

	// 5. Security reader failure -> fail closed
	secRepo.err = errors.New("db error")
	secSvc.InvalidateLocalCache()
	_, err = emailSvc.GetSMTPConfig(subCtx)
	require.Error(t, err)
}

type subsiteEmailTestUserRepo struct {
	userRepoStub
	usersByEmail map[string]*User
}

func (r *subsiteEmailTestUserRepo) GetByEmail(_ context.Context, email string) (*User, error) {
	if u, ok := r.usersByEmail[strings.ToLower(strings.TrimSpace(email))]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
}

func (r *subsiteEmailTestUserRepo) ExistsByEmail(_ context.Context, _ string) (bool, error) {
	return false, nil
}

type subsiteEmailTestCache struct {
	emailCacheStub
}

func (c *subsiteEmailTestCache) GetVerificationCode(context.Context, string) (*VerificationCodeData, error) {
	return nil, nil
}

func (c *subsiteEmailTestCache) SetVerificationCode(context.Context, string, *VerificationCodeData, time.Duration) error {
	return nil
}

func (c *subsiteEmailTestCache) DeleteVerificationCode(context.Context, string) error {
	return nil
}

func (c *subsiteEmailTestCache) GetPasswordResetToken(context.Context, string) (*PasswordResetTokenData, error) {
	return nil, nil
}

func (c *subsiteEmailTestCache) SetPasswordResetToken(context.Context, string, *PasswordResetTokenData, time.Duration) error {
	return nil
}

func (c *subsiteEmailTestCache) IsPasswordResetEmailInCooldown(context.Context, string) bool {
	return false
}

func (c *subsiteEmailTestCache) SetPasswordResetEmailCooldown(context.Context, string, time.Duration) error {
	return nil
}

type subsiteEmailSettingRepo struct {
	mu     sync.Mutex
	values map[string]string
}

func (r *subsiteEmailSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *subsiteEmailSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}

func (r *subsiteEmailSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}

func (r *subsiteEmailSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *subsiteEmailSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = make(map[string]string)
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func (r *subsiteEmailSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(r.values))
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}

func (r *subsiteEmailSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)
	return nil
}

type subsiteEmailTestRepo struct {
	*m3StubSubsiteRepo
}

func (r *subsiteEmailTestRepo) GetPrimaryActiveDomain(_ context.Context, _ int64) (string, error) {
	return "sub21.example.test", nil
}

func (r *subsiteEmailTestRepo) CreateAuditLog(_ context.Context, _ *SubsiteAuditLog) error {
	return nil
}

func TestEmailQueueAndNotification_SubsiteSMTPPropagation(t *testing.T) {
	ctx := context.Background()
	platSrv, platPort := startFakeSMTPServer(t, false, false)
	subSrv, subPort := startFakeSMTPServer(t, false, false)

	platformSettings := map[string]string{
		SettingKeyRegistrationEnabled:  "true",
		SettingKeyEmailVerifyEnabled:   "true",
		SettingKeyPasswordResetEnabled: "true",
		SettingKeySMTPHost:             "127.0.0.1",
		SettingKeySMTPPort:             itoaForTest(platPort),
		SettingKeySMTPUsername:         "plat-user",
		SettingKeySMTPPassword:         "plat-pass",
		SettingKeySMTPFrom:             "noreply@platform.example",
		SettingKeySMTPUseTLS:           "false",
	}

	subID := int64(21)
	subUserID := int64(210)
	mainUserID := int64(211)
	subRepo := &subsiteEmailTestRepo{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive, SiteName: "Sub21"},
			},
			userSubsite: map[int64]*int64{
				subUserID: &subID,
			},
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	_, err := secSvc.UpdateSMTPConfig(ctx, subID, 900, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "127.0.0.1",
		SMTPPort:      subPort,
		SMTPUsername:  "sub21-user",
		SMTPFromEmail: "noreply@sub21.example",
		SMTPFromName:  "Sub21",
		SMTPUseTLS:    false,
		SMTPPassword:  "sub21-pass",
	}, "198.51.100.1")
	require.NoError(t, err)

	settingRepo := &subsiteEmailSettingRepo{values: platformSettings}
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	emailSvc.SetSubsiteSecurityReader(secSvc)

	notifSvc := NewNotificationEmailService(settingRepo, emailSvc)
	notifSvc.SetSubsiteService(subSvc)

	queueSvc := NewEmailQueueService(emailSvc, 1)
	queueSvc.SetSubsiteService(subSvc)
	defer queueSvc.Stop()

	settingSvc := NewSettingService(settingRepo, &config.Config{})
	userRepo := &subsiteEmailTestUserRepo{
		usersByEmail: map[string]*User{
			"subuser@example.com":  {ID: subUserID, Email: "subuser@example.com", Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
			"mainuser@example.com": {ID: mainUserID, Email: "mainuser@example.com", Status: StatusActive, Role: RoleUser},
		},
	}
	authSvc := NewAuthService(nil, userRepo, nil, nil, &config.Config{}, settingSvc, emailSvc, nil, queueSvc, nil, nil, nil, nil)
	authSvc.SetSubsiteService(subSvc)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, Status: SubsiteStatusActive, Domain: "sub21.example.test", DomainStatus: SubsiteDomainStatusActive, SiteName: "Sub21",
	})

	// 1. SendVerifyCodeAsync preserves SubsiteID across EmailQueueService -> delivers via subSrv!
	_, err = authSvc.SendVerifyCodeAsync(subCtx, "newuser@example.com")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return subSrv.sawCommand("DATA")
	}, 5*time.Second, 20*time.Millisecond)
	require.False(t, platSrv.sawCommand("DATA"))

	// 2. NotificationEmailService.Send with UserID (no tenant in ctx) resolves user's subsite -> delivers via subSrv!
	prevSubConns := subSrv.conns.Load()
	err = notifSvc.Send(ctx, NotificationEmailSendInput{
		Event:          NotificationEmailEventBalanceLow,
		UserID:         subUserID,
		RecipientEmail: "subuser@example.com",
		RecipientName:  "SubUser",
		Variables:      map[string]string{"balance": "1.00", "threshold": "5.00"},
	})
	require.NoError(t, err)
	require.Greater(t, subSrv.conns.Load(), prevSubConns)
	require.False(t, platSrv.sawCommand("DATA"))

	// 3. RequestPasswordResetAsync for subsite user resolves user's SubsiteID -> delivers via subSrv!
	prevSubConns = subSrv.conns.Load()
	err = authSvc.RequestPasswordResetAsync(ctx, "subuser@example.com", "https://main.example.test")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return subSrv.conns.Load() > prevSubConns
	}, 5*time.Second, 20*time.Millisecond)
	require.False(t, platSrv.sawCommand("DATA"))

	// 4. Main-site user RequestPasswordReset even under ambient subCtx MUST use platform SMTP, never subsite SMTP!
	prevSubConns = subSrv.conns.Load()
	err = authSvc.RequestPasswordReset(subCtx, "mainuser@example.com", "https://main.example.test")
	require.NoError(t, err)
	require.True(t, platSrv.sawCommand("DATA"))
	require.Equal(t, prevSubConns, subSrv.conns.Load())

	// 5. NotificationEmailService.Send with ambient subCtx + mainUserID MUST use platform SMTP!
	prevPlatConns := platSrv.conns.Load()
	prevSubConns = subSrv.conns.Load()
	err = notifSvc.Send(subCtx, NotificationEmailSendInput{
		Event:          NotificationEmailEventBalanceLow,
		UserID:         mainUserID,
		RecipientEmail: "mainuser@example.com",
		RecipientName:  "MainUser",
		Variables:      map[string]string{"balance": "1.00", "threshold": "5.00"},
	})
	require.NoError(t, err)
	require.Greater(t, platSrv.conns.Load(), prevPlatConns)
	require.Equal(t, prevSubConns, subSrv.conns.Load())

	// 6. NotificationEmailService.Send with ambient subCtx + UserID=0 (TicketAdminNotify) MUST use platform SMTP!
	prevPlatConns = platSrv.conns.Load()
	prevSubConns = subSrv.conns.Load()
	err = notifSvc.Send(subCtx, NotificationEmailSendInput{
		Event:          NotificationEmailEventTicketAdminNotify,
		UserID:         0,
		RecipientEmail: "admin@platform.example",
		RecipientName:  "PlatformAdmin",
		Variables:      map[string]string{"ticket_id": "101", "ticket_subject": "Help"},
	})
	require.NoError(t, err)
	require.Greater(t, platSrv.conns.Load(), prevPlatConns)
	require.Equal(t, prevSubConns, subSrv.conns.Load())

	// 7. NotificationEmailService.Send with subCtx + UserID=0 for AuthVerifyCode MUST still use subsite SMTP!
	prevPlatConns = platSrv.conns.Load()
	prevSubConns = subSrv.conns.Load()
	err = notifSvc.Send(subCtx, NotificationEmailSendInput{
		Event:          NotificationEmailEventAuthVerifyCode,
		UserID:         0,
		RecipientEmail: "signup@sub21.example.test",
		RecipientName:  "Signup",
		Variables:      map[string]string{"verification_code": "123456", "expires_in_minutes": "10"},
	})
	require.NoError(t, err)
	require.Greater(t, subSrv.conns.Load(), prevSubConns)
	require.Equal(t, prevPlatConns, platSrv.conns.Load())
}

type resetTempPassSubsiteRepo struct {
	*subsiteEmailTestRepo
}

func (r *resetTempPassSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	for _, s := range r.subsites {
		if s != nil && s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *resetTempPassSubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	if sid, ok := r.userSubsite[userID]; ok && sid != nil && *sid == subsiteID {
		return &SubsiteUserSummary{ID: userID, SubsiteID: subsiteID}, nil
	}
	return nil, ErrSubsiteUserNotMember
}

func (r *resetTempPassSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	if subsiteID == 21 {
		return "sub21.example.com", nil
	}
	return "", nil
}

type resetTempPassUserRepo struct {
	userRepoStub
	users map[int64]*User
}

func (r *resetTempPassUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func (r *resetTempPassUserRepo) Update(_ context.Context, u *User, _ UserUpdateFields) error {
	cp := *u
	r.users[u.ID] = &cp
	return nil
}

func TestResetOwnerUserPassword_TempPasswordUsesSubsiteSMTP(t *testing.T) {
	ctx := context.Background()
	SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { SetSMTPAllowPrivateTargetsForTest(false) })
	platSrv, platPort := startFakeSMTPServer(t, false, false)
	subSrv, subPort := startFakeSMTPServer(t, false, false)

	platformSettings := map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     itoaForTest(platPort),
		SettingKeySMTPUsername: "plat-user",
		SettingKeySMTPPassword: "plat-pass",
		SettingKeySMTPFrom:     "noreply@platform.example",
		SettingKeySMTPUseTLS:   "false",
	}

	subID := int64(21)
	subUserID := int64(210)
	subsite := &Subsite{ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive, SiteName: "Sub21"}
	subRepo := &resetTempPassSubsiteRepo{
		subsiteEmailTestRepo: &subsiteEmailTestRepo{
			m3StubSubsiteRepo: &m3StubSubsiteRepo{
				subsites:    map[int64]*Subsite{subID: subsite},
				userSubsite: map[int64]*int64{subUserID: &subID},
			},
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	_, err := secSvc.UpdateSMTPConfig(ctx, subID, 900, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "127.0.0.1",
		SMTPPort:      subPort,
		SMTPUsername:  "sub21-user",
		SMTPFromEmail: "noreply@sub21.example",
		SMTPFromName:  "Sub21",
		SMTPUseTLS:    false,
		SMTPPassword:  "sub21-pass",
	}, "198.51.100.1")
	require.NoError(t, err)

	settingRepo := &subsiteEmailSettingRepo{values: platformSettings}
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	emailSvc.SetSubsiteSecurityReader(secSvc)

	userRepo := &resetTempPassUserRepo{
		users: map[int64]*User{
			subUserID: {ID: subUserID, Email: "subuser@example.com", Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
		},
	}
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, emailSvc, nil, nil, nil, NewSettingService(settingRepo, &config.Config{}))

	// Account-takeover hardening: temp_password mode MUST be rejected for subsite owners
	// and never send email or issue plaintext passwords.
	_, err = consoleSvc.ResetOwnerUserPassword(ctx, subsite, subUserID, "temp_password", "user lost 2FA", "en")
	require.Error(t, err)
	require.Contains(t, err.Error(), "only reset_link mode is supported")
	require.Equal(t, int64(0), subSrv.conns.Load())
	require.Equal(t, int64(0), platSrv.conns.Load())

	// Invoked from main-site owner console (plain ctx without SubsiteTenant) MUST still use subsite SMTP
	// for reset_link and NEVER return plaintext TempPassword or ResetURL!
	res, err := consoleSvc.ResetOwnerUserPassword(ctx, subsite, subUserID, "reset_link", "user lost 2FA", "en")
	require.NoError(t, err)
	require.True(t, res.EmailSent)
	require.True(t, res.SessionsRevoked)
	require.Empty(t, res.TempPassword)
	require.Empty(t, res.ResetURL)
	require.GreaterOrEqual(t, subSrv.conns.Load(), int64(1))
	require.True(t, subSrv.sawCommand("DATA"))
	require.Equal(t, int64(0), platSrv.conns.Load())
}

func itoaForTest(n int) string {
	return strings.TrimSpace(time.Duration(n).String())[:0] + func() string {
		if n == 0 {
			return "0"
		}
		var b [20]byte
		i := len(b)
		for n > 0 {
			i--
			b[i] = byte('0' + n%10)
			n /= 10
		}
		return string(b[i:])
	}()
}
