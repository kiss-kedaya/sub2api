//go:build unit

package totp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	otptotp "github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

type totpTestSettingsStub struct {
	totpEnabled        bool
	emailVerifyEnabled bool
	emailVerifyErr     error
	siteName           string
}

func (s *totpTestSettingsStub) IsTotpEnabled(context.Context) bool { return s.totpEnabled }
func (s *totpTestSettingsStub) IsEmailVerifyEnabled(context.Context) bool {
	return s.emailVerifyEnabled
}
func (s *totpTestSettingsStub) IsEmailVerifyEnabledChecked(context.Context) (bool, error) {
	return s.emailVerifyEnabled, s.emailVerifyErr
}
func (s *totpTestSettingsStub) GetSiteName(context.Context) string { return s.siteName }

type totpVMUserRepoStub struct {
	user          *UserAccount
	totpDisabled  bool
	disableCalled bool
}

func (s *totpVMUserRepoStub) GetByID(context.Context, int64) (*UserAccount, error) {
	if s.user == nil {
		return nil, errors.New("user not found")
	}
	return s.user, nil
}

func (s *totpVMUserRepoStub) DisableTotpWithExpectedRole(_ context.Context, _ int64, expectedRole string, expectedSecret *string) error {
	if s.user.Role != expectedRole || !s.user.Active {
		return ErrUserSecurityStateChanged
	}
	if (s.user.TotpSecretEncrypted == nil) != (expectedSecret == nil) || (expectedSecret != nil && *s.user.TotpSecretEncrypted != *expectedSecret) {
		return ErrUserSecurityStateChanged
	}
	s.disableCalled = true
	s.totpDisabled = true
	return nil
}

func newTotpVMService(t *testing.T, user *UserAccount, emailVerifyEnabled bool) (*TotpService, *totpVMUserRepoStub) {
	t.Helper()
	userRepo := &totpVMUserRepoStub{user: user}
	settings := &totpTestSettingsStub{emailVerifyEnabled: emailVerifyEnabled}
	return NewTotpService(userRepo, nil, nil, settings, nil, nil), userRepo
}

func TestGetVerificationMethodAdminAlwaysPassword(t *testing.T) {
	admin := &UserAccount{ID: 1, Email: "admin@example.com", Role: RoleAdmin, Admin: true}
	svc, _ := newTotpVMService(t, admin, true)

	method, err := svc.GetVerificationMethod(context.Background(), admin.ID)
	require.NoError(t, err)
	require.Equal(t, "password", method.Method)
	method, err = svc.GetVerificationMethod(context.Background(), admin.ID, "enable")
	require.NoError(t, err)
	require.Equal(t, "password", method.Method)
	method, err = svc.GetVerificationMethod(context.Background(), admin.ID, "disable")
	require.NoError(t, err)
	require.Equal(t, "totp", method.Method)
}

func TestGetVerificationMethodRegularUserFollowsEmailVerifySetting(t *testing.T) {
	user := &UserAccount{ID: 2, Email: "user@example.com", Role: "user"}

	svcEmailOn, _ := newTotpVMService(t, user, true)
	method, err := svcEmailOn.GetVerificationMethod(context.Background(), user.ID)
	require.NoError(t, err)
	require.Equal(t, "email", method.Method)
	method, err = svcEmailOn.GetVerificationMethod(context.Background(), user.ID, "disable")
	require.NoError(t, err)
	require.Equal(t, "totp", method.Method)

	svcEmailOff, _ := newTotpVMService(t, user, false)
	method, err = svcEmailOff.GetVerificationMethod(context.Background(), user.ID)
	require.NoError(t, err)
	require.Equal(t, "password", method.Method)
	method, err = svcEmailOff.GetVerificationMethod(context.Background(), user.ID, "disable")
	require.NoError(t, err)
	require.Equal(t, "totp", method.Method)
}

type totpOAuthEmailVerifierStub struct {
	smtpErr error
}

func (s *totpOAuthEmailVerifierStub) VerifyCode(context.Context, string, string) error { return nil }
func (s *totpOAuthEmailVerifierStub) HasSMTPConfigCheck() bool                         { return true }
func (s *totpOAuthEmailVerifierStub) CheckSMTPConfig(context.Context) error            { return s.smtpErr }

type totpOAuthEmailQueueStub struct {
	sent []string
}

func (q *totpOAuthEmailQueueStub) EnqueueVerifyCodeWithSubsite(_ int64, email, _ string, _ ...string) error {
	q.sent = append(q.sent, email)
	return nil
}

func TestGetVerificationMethodOAuthVerifiedEmailWhenEmailVerifyOff(t *testing.T) {
	oauthUser := &UserAccount{
		ID: 42, Email: "oauth@gmail.com", Role: "user", Active: true, OAuthVerifiedEmail: true,
	}
	settings := &totpTestSettingsStub{emailVerifyEnabled: false, totpEnabled: true}
	queue := &totpOAuthEmailQueueStub{}
	svc := NewTotpService(
		&totpVMUserRepoStub{user: oauthUser}, nil, nil, settings,
		&totpOAuthEmailVerifierStub{}, queue,
	)

	method, err := svc.GetVerificationMethod(context.Background(), oauthUser.ID)
	require.NoError(t, err)
	require.Equal(t, "email", method.Method)
	require.NoError(t, svc.SendVerifyCode(context.Background(), oauthUser.ID, "zh"))
	require.Equal(t, []string{"oauth@gmail.com"}, queue.sent)

	// When SMTP/email delivery is not configured, fall back to password and fail fast on send.
	svcNoSMTP := NewTotpService(
		&totpVMUserRepoStub{user: oauthUser}, nil, nil, settings,
		&totpOAuthEmailVerifierStub{smtpErr: ErrEmailNotConfigured}, queue,
	)
	method, err = svcNoSMTP.GetVerificationMethod(context.Background(), oauthUser.ID)
	require.NoError(t, err)
	require.Equal(t, "password", method.Method)
	require.ErrorIs(t, svcNoSMTP.SendVerifyCode(context.Background(), oauthUser.ID, "zh"), ErrEmailNotConfigured)

	// Admins must ALWAYS remain password-only even if OAuthVerifiedEmail were true.
	admin := &UserAccount{
		ID: 1, Email: "admin@gmail.com", Role: RoleAdmin, Admin: true, Active: true, OAuthVerifiedEmail: true,
	}
	svcAdmin := NewTotpService(
		&totpVMUserRepoStub{user: admin}, nil, nil, settings,
		&totpOAuthEmailVerifierStub{}, queue,
	)
	method, err = svcAdmin.GetVerificationMethod(context.Background(), admin.ID)
	require.NoError(t, err)
	require.Equal(t, "password", method.Method)
	require.Error(t, svcAdmin.SendVerifyCode(context.Background(), admin.ID, "zh"))

	// Subsite users do not bypass subsite email verification policy.
	subID := int64(221)
	subUser := &UserAccount{
		ID: 55, Email: "sub@gmail.com", Role: "user", Active: true, SubsiteID: &subID, OAuthVerifiedEmail: true,
	}
	svcSub := NewTotpService(
		&totpVMUserRepoStub{user: subUser}, nil, nil, settings,
		&totpOAuthEmailVerifierStub{}, queue,
	)
	method, err = svcSub.GetVerificationMethod(context.Background(), subUser.ID)
	require.NoError(t, err)
	require.Equal(t, "password", method.Method)
	require.Error(t, svcSub.SendVerifyCode(context.Background(), subUser.ID, "zh"))
}

func TestTotpDisableAdminRequiresCurrentCodeAndNotPassword(t *testing.T) {
	admin := &UserAccount{
		ID: 1, Email: "admin@example.com", Role: RoleAdmin, Admin: true, TotpEnabled: true,
		CheckPassword: func(pw string) bool { return pw == "correct-password" },
	}
	svc, userRepo := newTotpVMService(t, admin, true)

	// A password alone cannot remove the administrator's second factor.
	err := svc.Disable(context.Background(), admin.ID, "", "correct-password")
	require.ErrorIs(t, err, ErrCryptoTotpRequired)
	require.False(t, userRepo.disableCalled)

	// The OTP is mandatory; once supplied, the admin path does not request a password.
	err = svc.Disable(context.Background(), admin.ID, "", "", "123456")
	require.ErrorIs(t, err, ErrCryptoTotpUnavailable)
	require.False(t, userRepo.disableCalled)
}

func TestTotpDisableAdminCannotRemoveUnboundTwoFactor(t *testing.T) {
	admin := &UserAccount{ID: 1, Email: "admin@example.com", Role: RoleAdmin, Admin: true}
	svc, userRepo := newTotpVMService(t, admin, false)
	require.ErrorIs(t, svc.Disable(context.Background(), admin.ID, "", "password", "123456"), ErrCryptoTotpNotSetup)
	require.False(t, userRepo.disableCalled)
}

func TestTotpDisableAdminAcceptsOnlyCurrentCode(t *testing.T) {
	const secret = "JBSWY3DPEHPK3PXP"
	encrypted := "encrypted:" + secret
	admin := &UserAccount{ID: 1, Email: "admin@example.com", Role: RoleAdmin, Admin: true, Active: true, TotpEnabled: true, TotpSecretEncrypted: &encrypted}
	repo := &totpVMUserRepoStub{user: admin}
	cache := &totpDisableTestCache{}
	settings := &totpTestSettingsStub{totpEnabled: true}
	svc := NewTotpService(repo, totpDisableTestEncryptor{}, cache, settings, nil, nil)

	require.ErrorIs(t, svc.Disable(context.Background(), admin.ID, "", "correct-password", "000000"), ErrCryptoTotpRequired)
	require.False(t, repo.disableCalled)

	code, err := otptotp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	require.NoError(t, svc.Disable(context.Background(), admin.ID, "", "", code))
	require.True(t, repo.disableCalled)
}

type totpDisableTestCache struct{ Cache }

func (*totpDisableTestCache) GetVerifyAttempts(context.Context, int64) (int, error) { return 0, nil }
func (*totpDisableTestCache) IncrementVerifyAttempts(context.Context, int64) (int, error) {
	return 1, nil
}
func (*totpDisableTestCache) ClearVerifyAttempts(context.Context, int64) error { return nil }
func (*totpDisableTestCache) MarkLoginCodeUsed(context.Context, int64, string, time.Duration) (bool, error) {
	return true, nil
}

type totpDisableTestEncryptor struct{}

func (totpDisableTestEncryptor) Encrypt(value string) (string, error) {
	return "encrypted:" + value, nil
}
func (totpDisableTestEncryptor) Decrypt(value string) (string, error) {
	return strings.TrimPrefix(value, "encrypted:"), nil
}

func TestTotpDisableRegularUserRequiresCurrentCodeInsteadOfIdentityCredentials(t *testing.T) {
	for _, emailEnabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("email_enabled_%t", emailEnabled), func(t *testing.T) {
			const secret = "JBSWY3DPEHPK3PXP"
			encrypted := "encrypted:" + secret
			user := &UserAccount{
				ID: 2, Email: "user@example.com", Role: "user", Active: true, TotpEnabled: true, TotpSecretEncrypted: &encrypted,
				CheckPassword: func(pw string) bool { return pw == "correct-password" },
			}
			svc, repo := newTotpVMService(t, user, emailEnabled)
			svc.encryptor, svc.cache = totpDisableTestEncryptor{}, &totpDisableTestCache{}
			for _, credentials := range [][2]string{{"", "correct-password"}, {"123456", ""}, {"123456", "correct-password"}} {
				require.ErrorIs(t, svc.Disable(t.Context(), user.ID, credentials[0], credentials[1]), ErrTotpInvalidCode)
				require.False(t, repo.disableCalled)
			}
			require.ErrorIs(t, svc.Disable(t.Context(), user.ID, "123456", "correct-password", "invalid"), ErrTotpInvalidCode)
			require.False(t, repo.disableCalled)
			code, err := otptotp.GenerateCode(secret, time.Now())
			require.NoError(t, err)
			require.NoError(t, svc.Disable(t.Context(), user.ID, "", "", code))
			require.True(t, repo.disableCalled)
		})
	}
}
