//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Shared test stubs kept in package service for sibling tests (e.g. admin_totp_role_race_test.go).
type totpVMSettingRepoStub struct {
	SettingRepository
	values map[string]string
}

func (s *totpVMSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	v, ok := s.values[key]
	if !ok {
		return "", errors.New("setting not found")
	}
	return v, nil
}

type totpDisableTestCache struct{ TotpCache }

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

func TestStepUpGrantTTLMatchesCryptoGrantCompat(t *testing.T) {
	require.Equal(t, 5*time.Minute, StepUpGrantTTL)
	require.Equal(t, cryptoGrantTTL, StepUpGrantTTL,
		"step-up 窗口必须与 crypto grant 的 5 分钟保持一致")
	require.Less(t, StepUpGrantTTL, 15*time.Minute,
		"不允许回退到 15 分钟 sudo 窗口")
}

func TestLoginReplayMarkerKeepsPaymentReplayProtectionCompat(t *testing.T) {
	security, svc, _, _ := newCryptoSecurityTestServices(t, true)
	ctx := context.Background()
	code := cryptoSecurityTestCode(t, cryptoSecurityTestSecret)

	counter, err := svc.VerifyLoginCode(ctx, 7, code)
	require.NoError(t, err)
	require.NoError(t, svc.ConsumeLoginCode(ctx, 7, counter, code))

	require.ErrorIs(t, security.VerifyRisk(ctx, 7, code), ErrCryptoTotpReplayed)
	require.ErrorIs(t, svc.ConsumeLoginCode(ctx, 7, counter, code), ErrTotpCodeReplayed)
}

func TestFreshNotificationCodeReusesSharedReplayAndAttemptGuardsCompat(t *testing.T) {
	for _, role := range []string{RoleUser, RoleAdmin} {
		t.Run(role, func(t *testing.T) {
			_, totpService, repo, _ := newCryptoSecurityTestServices(t, true)
			repo.user.Role = role
			code := cryptoSecurityTestCode(t, cryptoSecurityTestSecret)
			require.NoError(t, totpService.VerifyFreshCode(context.Background(), 7, code))
			require.ErrorIs(t, totpService.VerifyFreshCode(context.Background(), 7, code), ErrTotpCodeReplayed)
		})
	}
	security, totpService, _, _ := newCryptoSecurityTestServices(t, true)
	code := cryptoSecurityTestCode(t, cryptoSecurityTestSecret)
	require.NoError(t, security.VerifyRisk(context.Background(), 7, code))
	require.ErrorIs(t, totpService.VerifyFreshCode(context.Background(), 7, code), ErrTotpCodeReplayed)
	_, totpService, _, _ = newCryptoSecurityTestServices(t, false)
	require.ErrorIs(t, totpService.VerifyFreshCode(context.Background(), 7, code), ErrTotpNotSetup)
}
