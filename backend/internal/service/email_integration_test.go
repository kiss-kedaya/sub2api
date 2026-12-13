//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

func withCloudflareTestEnv(t *testing.T, baseURL string) {
	t.Helper()
	prev := email.SMTPAllowPrivateTargetsFlag.Swap(true)
	email.SetCloudflareEmailAPIBaseURLForTest(baseURL)
	t.Cleanup(func() {
		email.SMTPAllowPrivateTargetsFlag.Store(prev)
		email.SetCloudflareEmailAPIBaseURLForTest("")
	})
}

type countingSMTPSettingRepo struct {
	mu          sync.Mutex
	values      map[string]string
	getMultiCnt atomic.Int64
}

type subsiteEmailSettingRepo = countingSMTPSettingRepo

func (r *countingSMTPSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	v, err := r.GetValue(context.Background(), key)
	if err != nil {
		return nil, err
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *countingSMTPSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}

func (r *countingSMTPSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

func (r *countingSMTPSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.getMultiCnt.Add(1)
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

func (r *countingSMTPSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = map[string]string{}
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func (r *countingSMTPSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(r.values))
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}

func (r *countingSMTPSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)
	return nil
}

type stubDistributedEmailGuardCache struct {
	email.EmailCache
	called  atomic.Int64
	allowed bool
	reason  string
	err     error
}

func (c *stubDistributedEmailGuardCache) CheckAndAcquireEmailGuard(
	_ context.Context,
	_ string, _ time.Duration,
	_ string, _ time.Duration, _ int,
	_ string, _ time.Duration, _ int,
) (bool, string, error) {
	c.called.Add(1)
	return c.allowed, c.reason, c.err
}

type subsiteEmailTestUserRepo struct {
	userRepoStub
	usersByEmail map[string]*User
}

func (r *subsiteEmailTestUserRepo) GetByEmail(_ context.Context, addr string) (*User, error) {
	if u, ok := r.usersByEmail[strings.ToLower(strings.TrimSpace(addr))]; ok {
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

func (c *subsiteEmailTestCache) GetVerificationCode(context.Context, string) (*email.VerificationCodeData, error) {
	return nil, nil
}
func (c *subsiteEmailTestCache) SetVerificationCode(context.Context, string, *email.VerificationCodeData, time.Duration) error {
	return nil
}
func (c *subsiteEmailTestCache) DeleteVerificationCode(context.Context, string) error { return nil }
func (c *subsiteEmailTestCache) GetPasswordResetToken(context.Context, string) (*email.PasswordResetTokenData, error) {
	return nil, nil
}
func (c *subsiteEmailTestCache) SetPasswordResetToken(context.Context, string, *email.PasswordResetTokenData, time.Duration) error {
	return nil
}
func (c *subsiteEmailTestCache) IsPasswordResetEmailInCooldown(context.Context, string) bool {
	return false
}
func (c *subsiteEmailTestCache) SetPasswordResetEmailCooldown(context.Context, string, time.Duration) error {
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

type resetTempPassSubsiteRepo struct {
	*subsiteEmailTestRepo
}

func (r *resetTempPassSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			return s, nil
		}
	}
	return nil, ErrSubsiteNotFound
}
func (r *resetTempPassSubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	if sid := r.userSubsite[userID]; sid != nil && *sid == subsiteID {
		return &SubsiteUserSummary{ID: userID, Email: "subuser@example.com"}, nil
	}
	return nil, ErrUserNotFound
}
func (r *resetTempPassSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	return "sub21.example.test", nil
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

type totpSendTestUserRepo struct {
	UserRepository
	users map[int64]*User
}

func (r *totpSendTestUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
}

func TestContentModeration_CyberPolicyCooldownAndNoDoubleEmailOnAutoBan(t *testing.T) {
	srv := startNotificationEmailTestSMTPServer(t)
	settingRepo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled: "true",
		SettingKeyContentModerationConfig: `{
			"enabled": true,
			"all_groups": true,
			"email_on_hit": true,
			"email_cooldown_minutes": 180,
			"auto_ban_enabled": true,
			"ban_threshold": 1,
			"cyber_policy_exclude_from_ban_count": true
		}`,
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(srv.port()),
		SettingKeySMTPUsername: "u",
		SettingKeySMTPPassword: "test-password",
		SettingKeySMTPFrom:     "noreply@example.com",
	}}
	emailSvc := NewEmailService(settingRepo, nil)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	emailSvc.EnsureRateGuard().SetNowFunc(func() time.Time { return now })
	_ = NewNotificationEmailService(settingRepo, emailSvc)

	repo := &cyberOrderingTestRepo{}
	svc := NewContentModerationService(settingRepo, repo, nil, nil, nil, nil, nil, emailSvc)

	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{
		RequestID:       "req-1",
		UserID:          10,
		UserEmail:       "target@example.com",
		Model:           "gpt-5",
		UpstreamMessage: "blocked",
	})
	require.Equal(t, int64(1), srv.messageCount())
	require.Equal(t, []string{"create", "update_email_sent"}, repo.snapshot())

	now = now.Add(30 * time.Minute)
	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{
		RequestID:       "req-2",
		UserID:          10,
		UserEmail:       "target@example.com",
		Model:           "gpt-5",
		UpstreamMessage: "blocked again",
	})
	require.Equal(t, int64(1), srv.messageCount(), "second cyber_policy hit in cooldown must not dial SMTP")
	require.Equal(t, []string{"create", "update_email_sent", "create"}, repo.snapshot())

	uid := int64(20)
	logEntry := &ContentModerationLog{
		ID:        55,
		Flagged:   true,
		UserID:    &uid,
		UserEmail: "banned@example.com",
		CreatedAt: now,
	}
	cfg := defaultContentModerationConfig()
	cfg.EmailOnHit = true
	svc.sendFlaggedNotificationSideEffects(context.Background(), cfg, logEntry, true)
	require.True(t, logEntry.EmailSent)
	require.Equal(t, int64(2), srv.messageCount(), "auto-ban must send only one email (account_disabled), not both")
	lastMsg := srv.lastMessage()
	lowerMsg := strings.ToLower(lastMsg)
	require.True(t, strings.Contains(lowerMsg, "account disabled") || strings.Contains(lastMsg, "账户已被禁用"),
		"auto-ban email must be the account-disabled notice, got: %s", lastMsg)
}

func TestEmailQueueAndNotification_SubsiteSMTPPropagation(t *testing.T) {
	ctx := context.Background()
	platSrv := startNotificationEmailTestSMTPServer(t)
	subSrv := startNotificationEmailTestSMTPServer(t)

	platformSettings := map[string]string{
		SettingKeyRegistrationEnabled:  "true",
		SettingKeyEmailVerifyEnabled:   "true",
		SettingKeyPasswordResetEnabled: "true",
		SettingKeySMTPHost:             "127.0.0.1",
		SettingKeySMTPPort:             strconv.Itoa(platSrv.port()),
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
			subsites:    map[int64]*Subsite{subID: {ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive, SiteName: "Sub21"}},
			userSubsite: map[int64]*int64{subUserID: &subID},
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	_, err := secSvc.UpdateSMTPConfig(ctx, subID, 900, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "127.0.0.1",
		SMTPPort:      subSrv.port(),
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
	WireEmailQueueSubsiteService(queueSvc, subSvc)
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

	_, err = authSvc.SendVerifyCodeAsync(subCtx, "newuser@example.com")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return subSrv.messageCount() >= 1 }, 5*time.Second, 20*time.Millisecond)
	require.Zero(t, platSrv.messageCount())

	prevSub := subSrv.messageCount()
	err = notifSvc.Send(ctx, NotificationEmailSendInput{
		Event: NotificationEmailEventBalanceLow, UserID: subUserID,
		RecipientEmail: "subuser@example.com", RecipientName: "SubUser",
		Variables: map[string]string{"balance": "1.00", "threshold": "5.00"},
	})
	require.NoError(t, err)
	require.Greater(t, subSrv.messageCount(), prevSub)
	require.Zero(t, platSrv.messageCount())

	prevSub = subSrv.messageCount()
	err = authSvc.RequestPasswordResetAsync(ctx, "subuser@example.com", "https://main.example.test")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return subSrv.messageCount() > prevSub }, 5*time.Second, 20*time.Millisecond)
	require.Zero(t, platSrv.messageCount())

	prevSub = subSrv.messageCount()
	err = authSvc.RequestPasswordResetAsync(subCtx, "mainuser@example.com", "https://main.example.test")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return platSrv.messageCount() >= 1 }, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, prevSub, subSrv.messageCount())

	prevPlat := platSrv.messageCount()
	prevSub = subSrv.messageCount()
	err = notifSvc.Send(subCtx, NotificationEmailSendInput{
		Event: NotificationEmailEventBalanceLow, UserID: mainUserID,
		RecipientEmail: "mainuser@example.com", RecipientName: "MainUser",
		Variables: map[string]string{"balance": "1.00", "threshold": "5.00"},
	})
	require.NoError(t, err)
	require.Greater(t, platSrv.messageCount(), prevPlat)
	require.Equal(t, prevSub, subSrv.messageCount())

	prevPlat = platSrv.messageCount()
	prevSub = subSrv.messageCount()
	err = notifSvc.Send(subCtx, NotificationEmailSendInput{
		Event: NotificationEmailEventTicketAdminNotify, UserID: 0,
		RecipientEmail: "admin@platform.example", RecipientName: "PlatformAdmin",
		Variables: map[string]string{"ticket_id": "101", "ticket_subject": "Help"},
	})
	require.NoError(t, err)
	require.Greater(t, platSrv.messageCount(), prevPlat)
	require.Equal(t, prevSub, subSrv.messageCount())

	prevPlat = platSrv.messageCount()
	prevSub = subSrv.messageCount()
	err = notifSvc.Send(subCtx, NotificationEmailSendInput{
		Event: NotificationEmailEventAuthVerifyCode, UserID: 0,
		RecipientEmail: "signup@sub21.example.test", RecipientName: "Signup",
		Variables: map[string]string{"verification_code": "123456", "expires_in_minutes": "10"},
	})
	require.NoError(t, err)
	require.Greater(t, subSrv.messageCount(), prevSub)
	require.Equal(t, prevPlat, platSrv.messageCount())
}

func TestResetOwnerUserPassword_TempPasswordUsesSubsiteSMTP(t *testing.T) {
	ctx := context.Background()
	platSrv := startNotificationEmailTestSMTPServer(t)
	subSrv := startNotificationEmailTestSMTPServer(t)

	platformSettings := map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(platSrv.port()),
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
		SMTPPort:      subSrv.port(),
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

	_, err = consoleSvc.ResetOwnerUserPassword(ctx, subsite, subUserID, "temp_password", "user lost 2FA", "en")
	require.Error(t, err)
	require.Contains(t, err.Error(), "only reset_link mode is supported")
	require.Zero(t, subSrv.conns.Load())
	require.Zero(t, platSrv.conns.Load())

	res, err := consoleSvc.ResetOwnerUserPassword(ctx, subsite, subUserID, "reset_link", "user lost 2FA", "en")
	require.NoError(t, err)
	require.True(t, res.EmailSent)
	require.True(t, res.SessionsRevoked)
	require.Empty(t, res.TempPassword)
	require.Empty(t, res.ResetURL)
	require.GreaterOrEqual(t, subSrv.messageCount(), int64(1))
	require.Zero(t, platSrv.conns.Load())
}

func TestAuthService_SendVerifyCodeAsync_FailsFastWhenEmailNotConfiguredWithoutEnumeration(t *testing.T) {
	settingRepo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeyRegistrationEnabled: "true",
		SettingKeyEmailVerifyEnabled:  "true",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	queueSvc := NewEmailQueueService(emailSvc, 1)
	defer queueSvc.Stop()

	userRepo := &subsiteEmailTestUserRepo{
		usersByEmail: map[string]*User{
			"existing@example.com": {ID: 1, Email: "existing@example.com", Status: StatusActive, Role: RoleUser},
		},
	}
	authSvc := NewAuthService(nil, userRepo, nil, nil, &config.Config{}, settingSvc, emailSvc, nil, queueSvc, nil, nil, nil, nil)

	_, errExisting := authSvc.SendVerifyCodeAsync(context.Background(), "existing@example.com")
	require.ErrorIs(t, errExisting, email.ErrEmailNotConfigured)

	_, errFresh := authSvc.SendVerifyCodeAsync(context.Background(), "fresh@example.com")
	require.ErrorIs(t, errFresh, email.ErrEmailNotConfigured)
}

func TestAuthService_SendVerifyCodeAsync_AllowsPureCloudflareWithoutPrimarySMTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<ok@example.test>","delivered":["fresh@example.com"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
	}))
	defer srv.Close()
	withCloudflareTestEnv(t, srv.URL)

	relaysJSON, err := json.Marshal([]email.SMTPRelayConfig{
		{
			ID:        "cf-auth-only",
			Name:      "CF Auth Only",
			Provider:  email.EmailRelayProviderCloudflare,
			AccountID: "0123456789abcdef0123456789abcdef",
			Enabled:   true,
			Priority:  0,
			Weight:    1,
			Password:  "cf-test-token-preflight",
			From:      "noreply@example.test",
		},
	})
	require.NoError(t, err)

	settingRepo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeyRegistrationEnabled: "true",
		SettingKeyEmailVerifyEnabled:  "true",
		SettingKeySMTPRelays:          string(relaysJSON),
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	queueSvc := NewEmailQueueService(emailSvc, 1)
	defer queueSvc.Stop()

	userRepo := &subsiteEmailTestUserRepo{usersByEmail: map[string]*User{}}
	authSvc := NewAuthService(nil, userRepo, nil, nil, &config.Config{}, settingSvc, emailSvc, nil, queueSvc, nil, nil, nil, nil)

	res, err := authSvc.SendVerifyCodeAsync(context.Background(), "fresh@example.com")
	require.NoError(t, err, "pure Cloudflare email delivery without primary SMTP must pass SendVerifyCodeAsync preflight")
	require.NotNil(t, res)
	require.Equal(t, 60, res.Countdown)
}

func TestTotpService_SendVerifyCode_FailsFastWhenEmailNotConfigured(t *testing.T) {
	settingRepo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeyEmailVerifyEnabled: "true",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	queueSvc := NewEmailQueueService(emailSvc, 1)
	defer queueSvc.Stop()

	userRepo := &totpSendTestUserRepo{
		users: map[int64]*User{
			7: {ID: 7, Email: "totp-user@example.com", Status: StatusActive, Role: RoleUser},
		},
	}
	totpSvc := NewTotpService(userRepo, nil, nil, settingSvc, emailSvc, queueSvc)

	err := totpSvc.SendVerifyCode(context.Background(), 7, "zh")
	require.ErrorIs(t, err, email.ErrEmailNotConfigured)

	totpNoQueue := NewTotpService(userRepo, nil, nil, settingSvc, emailSvc, nil)
	err = totpNoQueue.SendVerifyCode(context.Background(), 7, "zh")
	require.ErrorIs(t, err, ErrServiceUnavailable)
}
