package passkey

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/stretchr/testify/require"
)

func TestNormalizePasskeyName(t *testing.T) {
	require.Equal(t, DefaultPasskeyName, NormalizePasskeyName("   "))
	require.Equal(t, "Laptop", NormalizePasskeyName("  Laptop  "))

	longName := strings.Repeat("密", MaxPasskeyNameLength+10)
	require.Len(t, []rune(NormalizePasskeyName(longName)), MaxPasskeyNameLength)
}

// 校验失败要能分清是 challenge 过期、challenge 不匹配、origin 不匹配还是 RP ID
// 不匹配：前端据此提示，运维据此判断是站点配置问题还是认证器响应问题。
func TestClassifyPasskeyVerificationError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"origin mismatch", protocol.ErrVerification.WithDetails("Error validating origin"), ErrPasskeyOriginMismatch},
		{"rpid mismatch", protocol.ErrVerification.WithInfo("RP Hash mismatch. Expected aa and Received bb"), ErrPasskeyRPIDMismatch},
		{"challenge mismatch", protocol.ErrVerification.WithDetails("Error validating challenge"), ErrPasskeyChallengeMismatch},
		{"session expired", protocol.ErrBadRequest.WithDetails("Session has Expired"), ErrPasskeySessionExpired},
		{"generic failure", protocol.ErrParsingData.WithInfo("Parse error for Registration"), ErrPasskeyVerify},
		{"non protocol error", context.DeadlineExceeded, ErrPasskeyVerify},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			require.ErrorIs(t, ClassifyVerificationError("registration", 42, testCase.err), testCase.want)
		})
	}
	require.NoError(t, ClassifyVerificationError("registration", 42, nil))
}

func TestPasskeySummaryReportsCurrentBackupState(t *testing.T) {
	record := &PasskeyCredentialRecord{
		Credential: webauthn.Credential{
			Flags: webauthn.CredentialFlags{BackupEligible: true},
		},
	}
	require.False(t, Summary(record).Backup)

	record.Credential.Flags.BackupState = true
	require.True(t, Summary(record).Backup)
}

type passkeyPwUserRepoStub struct {
	user *UserAccount
}

func (s *passkeyPwUserRepoStub) GetByID(context.Context, int64) (*UserAccount, error) {
	return s.user, nil
}

type passkeyPwRepoStub struct {
	PasskeyRepository
	handleCalled bool
	deleteCalled bool
}

func (s *passkeyPwRepoStub) EnsureUserHandle(_ context.Context, _ int64, candidate []byte) ([]byte, error) {
	s.handleCalled = true
	return candidate, nil
}

func (s *passkeyPwRepoStub) ListByUserID(context.Context, int64) ([]PasskeyCredentialRecord, error) {
	return nil, nil
}

func (s *passkeyPwRepoStub) Delete(context.Context, int64, int64) error {
	s.deleteCalled = true
	return nil
}

type passkeyPwSessionStoreStub struct {
	PasskeySessionStore
}

func (s *passkeyPwSessionStoreStub) Store(context.Context, *PasskeySession, time.Duration) (string, error) {
	return "session-token", nil
}

func newPasskeyPwService(t *testing.T, user *UserAccount) (*PasskeyService, *passkeyPwRepoStub) {
	t.Helper()
	repo := &passkeyPwRepoStub{}
	svc, err := NewPasskeyService(&config.Config{WebAuthn: config.WebAuthnConfig{
		Enabled:       true,
		RPDisplayName: "Sub2API",
		RPID:          "sub2api.example.com",
		RPOrigins:     []string{"https://sub2api.example.com"},
	}}, repo, &passkeyPwSessionStoreStub{}, &passkeyPwUserRepoStub{user: user})
	require.NoError(t, err)
	return svc, repo
}

// 注册与吊销必须验证账号密码：被窃会话不得静默添加/移除凭据。
// 用密码而非 TOTP step-up，保证未配置 TOTP 加密密钥的部署同样受保护。
func TestPasskeyEnrollmentAndRevocationRequireAccountPassword(t *testing.T) {
	user := &UserAccount{
		ID:            7,
		Email:         "user@example.com",
		Active:        true,
		CheckPassword: func(pw string) bool { return pw == "correct-password" },
	}
	svc, repo := newPasskeyPwService(t, user)

	_, _, err := svc.BeginRegistration(context.Background(), user.ID, "")
	require.ErrorIs(t, err, ErrPasswordRequired)
	_, _, err = svc.BeginRegistration(context.Background(), user.ID, "wrong-password")
	require.ErrorIs(t, err, ErrPasswordIncorrect)
	require.False(t, repo.handleCalled)

	creation, token, err := svc.BeginRegistration(context.Background(), user.ID, "correct-password")
	require.NoError(t, err)
	require.NotNil(t, creation)
	require.Equal(t, "session-token", token)
	require.True(t, repo.handleCalled)

	err = svc.Delete(context.Background(), user.ID, 1, "")
	require.ErrorIs(t, err, ErrPasswordRequired)
	err = svc.Delete(context.Background(), user.ID, 1, "wrong-password")
	require.ErrorIs(t, err, ErrPasswordIncorrect)
	require.False(t, repo.deleteCalled)

	require.NoError(t, svc.Delete(context.Background(), user.ID, 1, "correct-password"))
	require.True(t, repo.deleteCalled)
}
