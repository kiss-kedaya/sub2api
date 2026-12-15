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

type universalReplayTestCache struct {
	*replayTestCache
	setupSession *TotpSetupSession
	stepUpGrants map[string]bool
}

func newUniversalReplayTestCache() *universalReplayTestCache {
	return &universalReplayTestCache{
		replayTestCache: newReplayTestCache(),
		stepUpGrants:    make(map[string]bool),
	}
}

func (c *universalReplayTestCache) GetSetupSession(context.Context, int64) (*TotpSetupSession, error) {
	if c.setupSession == nil {
		return nil, nil
	}
	cp := *c.setupSession
	return &cp, nil
}

func (c *universalReplayTestCache) DeleteSetupSession(context.Context, int64) error {
	c.setupSession = nil
	return nil
}

func (c *universalReplayTestCache) SetStepUpGrant(_ context.Context, userID int64, sessionKey, factor string, _ time.Duration) error {
	c.stepUpGrants[fmt.Sprintf("%d:%s:%s", userID, factor, sessionKey)] = true
	return nil
}

func TestUniversalTOTPReplayPreventionForRegularUserAndAdminWithoutCrypto(t *testing.T) {
	ctx := context.Background()

	t.Run("regular user VerifyCode and VerifyStepUp reject replay across flows without cryptoSecurity", func(t *testing.T) {
		encrypted := "encrypted:" + testReplaySecret
		repo := &totpVMUserRepoStub{
			user: &UserAccount{
				ID:                  11,
				Email:               "user@example.com",
				Role:                "user",
				Active:              true,
				TotpEnabled:         true,
				TotpSecretEncrypted: &encrypted,
			},
		}
		cache := newUniversalReplayTestCache()
		svc := NewTotpService(repo, totpDisableTestEncryptor{}, cache, &totpTestSettingsStub{totpEnabled: true}, nil, nil)
		code := generateTestTOTPCode(t, testReplaySecret)

		// First VerifyStepUp consumes the code.
		ttl, err := svc.VerifyStepUp(ctx, 11, "sess-1", code)
		require.NoError(t, err)
		require.Equal(t, StepUpGrantTTL, ttl)

		// Replaying the same code in VerifyStepUp, VerifyCode, Disable, or ConsumeLoginCode must fail.
		_, err = svc.VerifyStepUp(ctx, 11, "sess-2", code)
		require.ErrorIs(t, err, ErrTotpCodeReplayed)
		require.ErrorIs(t, svc.VerifyCode(ctx, 11, code), ErrTotpCodeReplayed)
		require.ErrorIs(t, svc.Disable(ctx, 11, "", "", code), ErrTotpCodeReplayed)
		require.False(t, repo.disableCalled, "replayed code must not disable TOTP")

		counter, err := svc.VerifyLoginCode(ctx, 11, code)
		require.NoError(t, err)
		require.ErrorIs(t, svc.ConsumeLoginCode(ctx, 11, counter, code), ErrTotpCodeReplayed)
	})

	t.Run("admin without cryptoSecurity rejects replay on VerifyCode and Disable", func(t *testing.T) {
		encrypted := "encrypted:" + testReplaySecret
		repo := &totpVMUserRepoStub{
			user: &UserAccount{
				ID:                  12,
				Email:               "admin@example.com",
				Role:                RoleAdmin,
				Admin:               true,
				Active:              true,
				TotpEnabled:         true,
				TotpSecretEncrypted: &encrypted,
			},
		}
		cache := newUniversalReplayTestCache()
		svc := NewTotpService(repo, totpDisableTestEncryptor{}, cache, &totpTestSettingsStub{totpEnabled: true}, nil, nil)
		code := generateTestTOTPCode(t, testReplaySecret)

		require.NoError(t, svc.VerifyCode(ctx, 12, code))
		require.ErrorIs(t, svc.VerifyCode(ctx, 12, code), ErrTotpCodeReplayed)
		require.ErrorIs(t, svc.Disable(ctx, 12, "", "", code), ErrCryptoTotpReplayed)
		require.False(t, repo.disableCalled, "replayed code must not disable admin TOTP")
	})

	t.Run("regular user CompleteSetup consumes enrollment code against immediate replay", func(t *testing.T) {
		repo := &atomicTotpSetupRepo{
			user: UserAccount{ID: 13, Email: "enroll@example.com", Role: "user", Active: true},
		}
		cache := newUniversalReplayTestCache()
		cache.setupSession = &TotpSetupSession{
			Secret:     testReplaySecret,
			SetupToken: "enroll-tok",
			CreatedAt:  time.Now(),
		}
		svc := NewTotpService(repo, totpDisableTestEncryptor{}, cache, &totpTestSettingsStub{totpEnabled: true}, nil, nil)
		code := generateTestTOTPCode(t, testReplaySecret)

		require.NoError(t, svc.CompleteSetup(ctx, 13, code, "enroll-tok"))
		require.True(t, repo.user.TotpEnabled)

		// The exact code used to complete enrollment cannot be replayed immediately for step-up or VerifyCode.
		require.ErrorIs(t, svc.VerifyCode(ctx, 13, code), ErrTotpCodeReplayed)
		_, err := svc.VerifyStepUp(ctx, 13, "sess-enroll", code)
		require.ErrorIs(t, err, ErrTotpCodeReplayed)
	})
}
