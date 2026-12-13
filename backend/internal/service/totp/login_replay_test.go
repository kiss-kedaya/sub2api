//go:build unit

package totp

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	otptotp "github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/require"
)

const testReplaySecret = "JBSWY3DPEHPK3PXP"

type replayTestCache struct {
	Cache
	mu       sync.Mutex
	attempts map[int64]int
	used     map[string]bool
}

func newReplayTestCache() *replayTestCache {
	return &replayTestCache{
		attempts: make(map[int64]int),
		used:     make(map[string]bool),
	}
}

func (c *replayTestCache) GetVerifyAttempts(_ context.Context, userID int64) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attempts[userID], nil
}

func (c *replayTestCache) IncrementVerifyAttempts(_ context.Context, userID int64) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attempts[userID]++
	return c.attempts[userID], nil
}

func (c *replayTestCache) ClearVerifyAttempts(_ context.Context, userID int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attempts[userID] = 0
	return nil
}

func (c *replayTestCache) MarkLoginCodeUsed(_ context.Context, userID int64, codeDigest string, _ time.Duration) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := fmt.Sprintf("%d:%s", userID, codeDigest)
	if c.used[key] {
		return false, nil
	}
	c.used[key] = true
	return true, nil
}

type stubCryptoSecurity struct {
	ready    bool
	mu       sync.Mutex
	consumed map[string]bool
}

func newStubCryptoSecurity() *stubCryptoSecurity {
	return &stubCryptoSecurity{
		ready:    true,
		consumed: make(map[string]bool),
	}
}

func (s *stubCryptoSecurity) Ready() bool { return s.ready }
func (s *stubCryptoSecurity) Digest(purpose string, userID int64, value string) string {
	return fmt.Sprintf("%s:%d:%s", purpose, userID, value)
}
func (s *stubCryptoSecurity) CurrentAdmin(context.Context, int64) (*UserAccount, error) {
	return nil, ErrCryptoAdminRequired
}
func (s *stubCryptoSecurity) Limit(context.Context, int64, string, int, time.Duration) error {
	return nil
}
func (s *stubCryptoSecurity) LockSetup(context.Context, int64) (func(), error) {
	return func() {}, nil
}
func (s *stubCryptoSecurity) Consume(_ context.Context, userID int64, counter int64, code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := fmt.Sprintf("%d:%d:%s", userID, counter, code)
	if s.consumed[key] {
		return ErrCryptoTotpReplayed
	}
	s.consumed[key] = true
	return nil
}
func (s *stubCryptoSecurity) VerifyAdminRiskUser(context.Context, int64, string) (*UserAccount, error) {
	return nil, ErrCryptoAdminRequired
}

func newPlainLoginTOTPService(t *testing.T) *TotpService {
	t.Helper()
	encrypted := "encrypted:" + testReplaySecret
	repo := &totpVMUserRepoStub{
		user: &UserAccount{
			ID:                  7,
			Email:               "u@example.com",
			Role:                "user",
			Active:              true,
			TotpEnabled:         true,
			TotpSecretEncrypted: &encrypted,
		},
	}
	return NewTotpService(repo, totpDisableTestEncryptor{}, newReplayTestCache(), &totpTestSettingsStub{totpEnabled: true}, nil, nil)
}

func generateTestTOTPCode(t *testing.T, secret string) string {
	t.Helper()
	code, err := otptotp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	return code
}

// 登录成功消费的 TOTP 码在同一时间窗内不能再次用于登录，
// 且该保护不依赖支付/安全能力是否就绪。
func TestLoginTOTPCodeReplayRejectedWithoutPaymentSecurity(t *testing.T) {
	svc := newPlainLoginTOTPService(t)
	ctx := context.Background()
	code := generateTestTOTPCode(t, testReplaySecret)

	counter, err := svc.VerifyLoginCode(ctx, 7, code)
	require.NoError(t, err)
	require.NoError(t, svc.ConsumeLoginCode(ctx, 7, counter, code), "first use must succeed")

	require.ErrorIs(t, svc.ConsumeLoginCode(ctx, 7, counter, code), ErrTotpCodeReplayed,
		"same code+window must be rejected on replay")
}

// 重放键按「用户 + 时间步 + 验证码」隔离：不同用户、不同时间窗互不影响。
func TestLoginTOTPReplayMarkerIsPerUserAndPerWindow(t *testing.T) {
	svc := newPlainLoginTOTPService(t)
	ctx := context.Background()
	code := generateTestTOTPCode(t, testReplaySecret)

	counter, err := svc.VerifyLoginCode(ctx, 7, code)
	require.NoError(t, err)
	require.NoError(t, svc.ConsumeLoginCode(ctx, 7, counter, code))

	// 另一个用户使用同一个码不受影响。
	require.NoError(t, svc.ConsumeLoginCode(ctx, 8, counter, code))

	// 不同时间步是不同的码槽（窗口外允许），不受上一窗口标记影响。
	require.NoError(t, svc.ConsumeLoginCode(ctx, 7, counter+1, code))
}

// 配置了支付/安全能力的部署仍同时消费支付重放标记：
// 同一个码完成登录后不能再次用于资金操作，双标记语义保持不变。
func TestLoginReplayMarkerKeepsPaymentReplayProtection(t *testing.T) {
	svc := newPlainLoginTOTPService(t)
	cs := newStubCryptoSecurity()
	svc.SetCryptoSecurity(cs)

	ctx := context.Background()
	code := generateTestTOTPCode(t, testReplaySecret)

	counter, err := svc.VerifyLoginCode(ctx, 7, code)
	require.NoError(t, err)
	require.NoError(t, svc.ConsumeLoginCode(ctx, 7, counter, code))

	require.ErrorIs(t, cs.Consume(ctx, 7, counter, code), ErrCryptoTotpReplayed)
	require.ErrorIs(t, svc.ConsumeLoginCode(ctx, 7, counter, code), ErrTotpCodeReplayed)
}
