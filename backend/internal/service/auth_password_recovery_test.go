//go:build unit

package service

import (
	"context"
	"strings"
	"testing"
	"time"

	subemail "github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

type passwordRecoveryMemEmailCache struct {
	codes       map[string]*subemail.VerificationCodeData
	resetTokens map[string]*subemail.PasswordResetTokenData
	cooldowns   map[string]bool
}

func newPasswordRecoveryMemEmailCache() *passwordRecoveryMemEmailCache {
	return &passwordRecoveryMemEmailCache{
		codes:       map[string]*subemail.VerificationCodeData{},
		resetTokens: map[string]*subemail.PasswordResetTokenData{},
		cooldowns:   map[string]bool{},
	}
}

func (c *passwordRecoveryMemEmailCache) GetVerificationCode(_ context.Context, key string) (*subemail.VerificationCodeData, error) {
	v, ok := c.codes[strings.ToLower(strings.TrimSpace(key))]
	if !ok {
		return nil, subemail.ErrInvalidVerifyCode
	}
	cp := *v
	return &cp, nil
}
func (c *passwordRecoveryMemEmailCache) SetVerificationCode(_ context.Context, key string, data *subemail.VerificationCodeData, _ time.Duration) error {
	cp := *data
	c.codes[strings.ToLower(strings.TrimSpace(key))] = &cp
	return nil
}
func (c *passwordRecoveryMemEmailCache) DeleteVerificationCode(_ context.Context, key string) error {
	delete(c.codes, strings.ToLower(strings.TrimSpace(key)))
	return nil
}
func (c *passwordRecoveryMemEmailCache) GetNotifyVerifyCode(context.Context, string) (*subemail.VerificationCodeData, error) {
	return nil, subemail.ErrInvalidVerifyCode
}
func (c *passwordRecoveryMemEmailCache) SetNotifyVerifyCode(context.Context, string, *subemail.VerificationCodeData, time.Duration) error {
	return nil
}
func (c *passwordRecoveryMemEmailCache) DeleteNotifyVerifyCode(context.Context, string) error {
	return nil
}
func (c *passwordRecoveryMemEmailCache) GetPasswordResetToken(_ context.Context, email string) (*subemail.PasswordResetTokenData, error) {
	v, ok := c.resetTokens[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return nil, subemail.ErrInvalidResetToken
	}
	cp := *v
	return &cp, nil
}
func (c *passwordRecoveryMemEmailCache) SetPasswordResetToken(_ context.Context, email string, data *subemail.PasswordResetTokenData, _ time.Duration) error {
	cp := *data
	c.resetTokens[strings.ToLower(strings.TrimSpace(email))] = &cp
	return nil
}
func (c *passwordRecoveryMemEmailCache) DeletePasswordResetToken(_ context.Context, email string) error {
	delete(c.resetTokens, strings.ToLower(strings.TrimSpace(email)))
	return nil
}
func (c *passwordRecoveryMemEmailCache) IsPasswordResetEmailInCooldown(_ context.Context, email string) bool {
	return c.cooldowns[strings.ToLower(strings.TrimSpace(email))]
}
func (c *passwordRecoveryMemEmailCache) SetPasswordResetEmailCooldown(_ context.Context, email string, _ time.Duration) error {
	c.cooldowns[strings.ToLower(strings.TrimSpace(email))] = true
	return nil
}
func (c *passwordRecoveryMemEmailCache) IncrNotifyCodeUserRate(context.Context, int64, time.Duration) (int64, error) {
	return 1, nil
}
func (c *passwordRecoveryMemEmailCache) GetNotifyCodeUserRate(context.Context, int64) (int64, error) {
	return 0, nil
}

type passwordRecoverySettingRepo struct {
	vals map[string]string
}

func (r *passwordRecoverySettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.vals[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}
func (r *passwordRecoverySettingRepo) Set(_ context.Context, key, value string) error {
	r.vals[key] = value
	return nil
}
func (r *passwordRecoverySettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.vals[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *passwordRecoverySettingRepo) Get(context.Context, string) (*Setting, error) {
	return nil, ErrSettingNotFound
}
func (r *passwordRecoverySettingRepo) SetMultiple(context.Context, map[string]string) error {
	return nil
}
func (r *passwordRecoverySettingRepo) GetAll(context.Context) (map[string]string, error) {
	return r.vals, nil
}
func (r *passwordRecoverySettingRepo) Delete(context.Context, string) error { return nil }

type passwordRecoveryUserRepo struct {
	UserRepository
	users           map[int64]*User
	lastUpdateField UserUpdateFields
}

func (r *passwordRecoveryUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}
func (r *passwordRecoveryUserRepo) GetByEmail(_ context.Context, email string) (*User, error) {
	for _, u := range r.users {
		if strings.EqualFold(u.Email, email) {
			cp := *u
			return &cp, nil
		}
	}
	return nil, ErrUserNotFound
}
func (r *passwordRecoveryUserRepo) Update(_ context.Context, u *User, fields UserUpdateFields) error {
	r.lastUpdateField = fields
	cp := *u
	r.users[u.ID] = &cp
	return nil
}

type passwordRecoveryNotificationSenderStub struct {
	sent []subemail.NotificationSendInput
}

func (s *passwordRecoveryNotificationSenderStub) Send(_ context.Context, input subemail.NotificationSendInput) error {
	s.sent = append(s.sent, input)
	return nil
}
func (s *passwordRecoveryNotificationSenderStub) SendDetailed(ctx context.Context, input subemail.NotificationSendInput) (bool, error) {
	s.sent = append(s.sent, input)
	return true, nil
}
func (s *passwordRecoveryNotificationSenderStub) ResolveRecipientLocale(context.Context, int64, string) string {
	return "zh"
}
func (s *passwordRecoveryNotificationSenderStub) ShouldFallback(error) bool               { return false }
func (s *passwordRecoveryNotificationSenderStub) IsReceiptError(error) bool               { return false }
func (s *passwordRecoveryNotificationSenderStub) SettingRepo() subemail.SettingRepository { return nil }
func (s *passwordRecoveryNotificationSenderStub) SubsiteTenantResolver() subemail.SubsiteTenantResolver {
	return nil
}

type passwordRecoveryUAKRevoker struct {
	events *[]string
}

func (r *passwordRecoveryUAKRevoker) Delete(_ context.Context, _ int64) (bool, error) {
	*r.events = append(*r.events, "uak_revoke")
	return true, nil
}

type passwordRecoveryRefreshCache struct {
	RefreshTokenCache
	events *[]string
}

func (c *passwordRecoveryRefreshCache) DeleteUserRefreshTokens(context.Context, int64) error {
	*c.events = append(*c.events, "redis_revoke")
	return nil
}
func (c *passwordRecoveryRefreshCache) IncrementUserTokenVersion(context.Context, int64) (int64, error) {
	*c.events = append(*c.events, "redis_version_bump")
	return 2, nil
}

func TestIsOAuthVerifiedEmailUser(t *testing.T) {
	subID := int64(221)
	now := time.Now()
	cases := []struct {
		name string
		user *User
		want bool
	}{
		{"google real email", &User{ID: 1, Role: RoleUser, Status: StatusActive, SignupSource: "google", Email: "alice@gmail.com"}, true},
		{"github real email", &User{ID: 2, Role: RoleUser, Status: StatusActive, SignupSource: "github", Email: "bob@example.org"}, true},
		{"regular email signup rejected", &User{ID: 3, Role: RoleUser, Status: StatusActive, SignupSource: "email", Email: "c@gmail.com"}, false},
		{"empty signup source rejected", &User{ID: 4, Role: RoleUser, Status: StatusActive, SignupSource: "", Email: "d@gmail.com"}, false},
		{"admin rejected", &User{ID: 5, Role: RoleAdmin, Status: StatusActive, SignupSource: "google", Email: "admin@gmail.com"}, false},
		{"subsite user rejected", &User{ID: 6, Role: RoleUser, Status: StatusActive, SubsiteID: &subID, SignupSource: "google", Email: "sub@gmail.com"}, false},
		{"disabled user rejected", &User{ID: 7, Role: RoleUser, Status: StatusDisabled, SignupSource: "google", Email: "off@gmail.com"}, false},
		{"deleted user rejected", &User{ID: 8, Role: RoleUser, Status: StatusActive, DeletedAt: &now, SignupSource: "google", Email: "del@gmail.com"}, false},
		{"synthetic linuxdo rejected", &User{ID: 9, Role: RoleUser, Status: StatusActive, SignupSource: "linuxdo", Email: "linuxdo_1" + LinuxDoConnectSyntheticEmailDomain}, false},
		{"synthetic wechat rejected", &User{ID: 10, Role: RoleUser, Status: StatusActive, SignupSource: "wechat", Email: "wx_1" + WeChatConnectSyntheticEmailDomain}, false},
		{"local domain rejected", &User{ID: 11, Role: RoleUser, Status: StatusActive, SignupSource: "oidc", Email: "user@sub2api.local"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, IsOAuthVerifiedEmailUser(tc.user))
		})
	}
}

func TestEmailService_PasswordSetCodeIsolationAndResetPolicy(t *testing.T) {
	ctx := context.Background()
	cache := newPasswordRecoveryMemEmailCache()
	settings := &passwordRecoverySettingRepo{vals: map[string]string{
		subemail.SettingKeySMTPHost: "smtp.example.test",
		subemail.SettingKeySMTPPort: "587",
		subemail.SettingKeySMTPFrom: "noreply@example.test",
	}}
	emailSvc := subemail.NewEmailService(settings, cache)
	notif := &passwordRecoveryNotificationSenderStub{}
	emailSvc.SetNotificationSender(notif)

	// Send password-set OTP for user 10 -> stored ONLY under password_set:10:alice@gmail.com
	require.NoError(t, emailSvc.SendPasswordSetVerifyCode(ctx, 10, "alice@gmail.com", "Kedaya", "zh"))
	require.Len(t, notif.sent, 1)
	code := notif.sent[0].Variables["verification_code"]
	require.Len(t, code, 6)

	// Cannot be replayed against regular VerifyCode or another user's password-set namespace.
	require.ErrorIs(t, emailSvc.VerifyCode(ctx, "alice@gmail.com", code), subemail.ErrInvalidVerifyCode)
	require.ErrorIs(t, emailSvc.VerifyPasswordSetCode(ctx, 11, "alice@gmail.com", code), subemail.ErrInvalidVerifyCode)

	// Succeeds once for the matching (userID, email) and cannot be replayed.
	require.NoError(t, emailSvc.VerifyPasswordSetCode(ctx, 10, "alice@gmail.com", code))
	require.ErrorIs(t, emailSvc.VerifyPasswordSetCode(ctx, 10, "alice@gmail.com", code), subemail.ErrInvalidVerifyCode)

	// AdminIssued token consumption policy when public password reset is OFF (allowRegular=false).
	require.NoError(t, cache.SetPasswordResetToken(ctx, "regular@gmail.com", &subemail.PasswordResetTokenData{
		Token: "reg-tok", CreatedAt: time.Now(), AdminIssued: false,
	}, time.Minute))
	require.ErrorIs(t, emailSvc.ConsumePasswordResetTokenWithPolicy(ctx, "regular@gmail.com", "reg-tok", false), subemail.ErrPasswordResetDisabled)
	require.ErrorIs(t, emailSvc.ConsumePasswordResetTokenWithPolicy(ctx, "missing@gmail.com", "any", false), subemail.ErrPasswordResetDisabled)

	require.NoError(t, emailSvc.SendAdminPasswordResetLink(ctx, 10, "alice@gmail.com", "Kedaya", "https://kedaya.ai/reset-password", "zh"))
	stored, err := cache.GetPasswordResetToken(ctx, "alice@gmail.com")
	require.NoError(t, err)
	require.True(t, stored.AdminIssued)
	// When allowRegular=false, wrong token MUST return the same ErrPasswordResetDisabled
	// as missing/non-admin tokens (eliminating 403 vs 400 enumeration oracle).
	require.ErrorIs(t, emailSvc.ConsumePasswordResetTokenWithPolicy(ctx, "alice@gmail.com", "wrong-tok", false), subemail.ErrPasswordResetDisabled)
	require.NoError(t, emailSvc.ConsumePasswordResetTokenWithPolicy(ctx, "alice@gmail.com", stored.Token, false))
	require.ErrorIs(t, emailSvc.ConsumePasswordResetTokenWithPolicy(ctx, "alice@gmail.com", stored.Token, false), subemail.ErrPasswordResetDisabled)
}

func TestAuthService_OAuthEmailPasswordSetAndAdminResetLink(t *testing.T) {
	ctx := context.Background()
	cache := newPasswordRecoveryMemEmailCache()
	settingRepo := &passwordRecoverySettingRepo{vals: map[string]string{
		SettingKeyEmailVerifyEnabled:   "false",
		SettingKeyPasswordResetEnabled: "true",
		SettingKeyFrontendURL:          "https://kedaya.ai",
		SettingKeySiteName:             "Kedaya",
		subemail.SettingKeySMTPHost:    "smtp.example.test",
		subemail.SettingKeySMTPPort:    "587",
		subemail.SettingKeySMTPFrom:    "noreply@example.test",
	}}
	settingSvc := NewSettingService(settingRepo, nil)
	emailSvc := subemail.NewEmailService(settingRepo, cache)
	notif := &passwordRecoveryNotificationSenderStub{}
	emailSvc.SetNotificationSender(notif)

	events := []string{}
	userRepo := &passwordRecoveryUserRepo{users: map[int64]*User{
		1:  {ID: 1, Role: RoleAdmin, Status: StatusActive, Email: "admin@kedaya.ai", SignupSource: "email"},
		10: {ID: 10, Role: RoleUser, Status: StatusActive, Email: "oauth@gmail.com", SignupSource: "google", PasswordHash: "old-hash"},
		11: {ID: 11, Role: RoleUser, Status: StatusActive, Email: "normal@gmail.com", SignupSource: "email", PasswordHash: "old-hash"},
		12: {ID: 12, Role: RoleUser, Status: StatusActive, Email: "linuxdo_99" + LinuxDoConnectSyntheticEmailDomain, SignupSource: "linuxdo"},
		13: {ID: 13, Role: RoleUser, Status: StatusDisabled, Email: "disabled@gmail.com", SignupSource: "google"},
	}}
	authSvc := &AuthService{
		userRepo:              userRepo,
		settingService:        settingSvc,
		emailService:          emailSvc,
		refreshTokenCache:     &passwordRecoveryRefreshCache{events: &events},
		personalAPIKeyRevoker: &passwordRecoveryUAKRevoker{events: &events},
	}

	// 1. Regular email signup user is rejected from OAuth email password setup.
	_, err := authSvc.SendOAuthPasswordSetCode(ctx, 11, "zh")
	require.ErrorIs(t, err, ErrOAuthEmailPasswordResetUnavailable)

	// 2. OAuth user gets code and sets password; uak_ is revoked BEFORE Redis session revocation.
	res, err := authSvc.SendOAuthPasswordSetCode(ctx, 10, "zh")
	require.NoError(t, err)
	require.Equal(t, "o***h@gmail.com", res.EmailMasked)
	otp := notif.sent[len(notif.sent)-1].Variables["verification_code"]

	// Rejects >72-byte password before consuming OTP.
	require.Error(t, authSvc.SetPasswordByEmailCode(ctx, 10, otp, strings.Repeat("a", 73)))

	require.NoError(t, authSvc.SetPasswordByEmailCode(ctx, 10, otp, "StrongPass!2026"))
	require.True(t, userRepo.lastUpdateField.PasswordHash)
	require.False(t, userRepo.lastUpdateField.Email)
	require.True(t, authSvc.CheckPassword("StrongPass!2026", userRepo.users[10].PasswordHash))
	require.NotEmpty(t, events)
	require.Equal(t, "uak_revoke", events[0], "uak_ must be revoked before Redis session calls")

	// 3. AdminSendPasswordResetLink guards: self, admin, disabled, synthetic email rejected.
	_, err = authSvc.AdminSendPasswordResetLink(ctx, 1, 1, "zh")
	require.ErrorIs(t, err, ErrAdminPasswordResetSelfTarget)
	_, err = authSvc.AdminSendPasswordResetLink(ctx, 99, 1, "zh")
	require.ErrorIs(t, err, ErrAdminPasswordResetAdminTarget)
	_, err = authSvc.AdminSendPasswordResetLink(ctx, 1, 13, "zh")
	require.ErrorIs(t, err, ErrUserNotFound)
	_, err = authSvc.AdminSendPasswordResetLink(ctx, 1, 12, "zh")
	require.ErrorIs(t, err, ErrAdminPasswordResetEmailUnsendable)

	// 4. AdminSendPasswordResetLink succeeds for active normal user even with email_verify_enabled=false,
	//    and ResetPasswordForUser accepts the admin-issued token while public /forgot-password stays blocked.
	adminRes, err := authSvc.AdminSendPasswordResetLink(ctx, 1, 11, "zh")
	require.NoError(t, err)
	require.Equal(t, int64(11), adminRes.UserID)
	require.Equal(t, "n***l@gmail.com", adminRes.EmailMasked)
	require.False(t, authSvc.IsPasswordResetEnabled(ctx))

	tokData, err := cache.GetPasswordResetToken(ctx, "normal@gmail.com")
	require.NoError(t, err)
	require.True(t, tokData.AdminIssued)

	// Oversized (>72 bytes) password must be rejected BEFORE consuming the one-time token.
	_, err = authSvc.ResetPasswordForUser(ctx, "normal@gmail.com", tokData.Token, strings.Repeat("b", 73))
	require.Error(t, err)
	_, stillThere := cache.GetPasswordResetToken(ctx, "normal@gmail.com")
	require.NoError(t, stillThere, "invalid password must not burn the one-time reset token")

	// Cross-tenant subsite host must NEVER consume a main-site user's reset token.
	otherSubsiteCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 999, Status: SubsiteStatusActive, Domain: "other.example.test"})
	_, err = authSvc.ResetPasswordForUser(otherSubsiteCtx, "normal@gmail.com", tokData.Token, "AdminResetPass!9")
	require.ErrorIs(t, err, subemail.ErrPasswordResetDisabled)

	// Account promoted to admin after link issuance cannot consume admin-issued token while public reset is off.
	userRepo.users[11].Role = RoleAdmin
	_, err = authSvc.ResetPasswordForUser(ctx, "normal@gmail.com", tokData.Token, "AdminResetPass!9")
	require.ErrorIs(t, err, subemail.ErrPasswordResetDisabled)
	userRepo.users[11].Role = RoleUser

	// With public reset ON, an arbitrary invalid token for an inactive account must
	// still return ErrInvalidResetToken (never leaking USER_NOT_ACTIVE without a valid token).
	settingRepo.vals[SettingKeyEmailVerifyEnabled] = "true"
	_, err = authSvc.ResetPasswordForUser(ctx, "disabled@gmail.com", "bogus-token", "AdminResetPass!9")
	require.ErrorIs(t, err, subemail.ErrInvalidResetToken)
	settingRepo.vals[SettingKeyEmailVerifyEnabled] = "false"

	uid, err := authSvc.ResetPasswordForUser(ctx, "normal@gmail.com", tokData.Token, "AdminResetPass!9")
	require.NoError(t, err)
	require.Equal(t, int64(11), uid)
	require.True(t, authSvc.CheckPassword("AdminResetPass!9", userRepo.users[11].PasswordHash))
}
