//go:build unit

package totp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type setupPwdLimiterStub struct {
	mu          sync.Mutex
	maxAttempts int
	counts      map[int64]int
	checkCalls  int
	resetCalls  int
	err         error
}

func newSetupPwdLimiterStub(maxAttempts int) *setupPwdLimiterStub {
	return &setupPwdLimiterStub{maxAttempts: maxAttempts, counts: map[int64]int{}}
}

func (l *setupPwdLimiterStub) Check(_ context.Context, userID int64) (bool, time.Duration, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.checkCalls++
	if l.err != nil {
		return false, 0, l.err
	}
	if l.counts[userID] >= l.maxAttempts {
		return false, 30 * time.Second, nil
	}
	l.counts[userID]++
	return true, 0, nil
}

func (l *setupPwdLimiterStub) Reset(_ context.Context, userID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.resetCalls++
	delete(l.counts, userID)
}

type setupPwdCacheStub struct {
	Cache
	saved *TotpSetupSession
}

func (c *setupPwdCacheStub) SetSetupSession(_ context.Context, _ int64, session *TotpSetupSession, _ time.Duration) error {
	cp := *session
	c.saved = &cp
	return nil
}

type setupEmailVerifierStub struct {
	EmailVerifier
	calls int
	err   error
}

func (v *setupEmailVerifierStub) VerifyCode(_ context.Context, _, _ string) error {
	v.calls++
	return v.err
}

func TestTotpInitiateSetup_PasswordRateLimitAndFailClosed(t *testing.T) {
	ctx := context.Background()
	user := &UserAccount{
		ID:     501,
		Email:  "bob@example.com",
		Role:   "user",
		Active: true,
		CheckPassword: func(pwd string) bool {
			return pwd == "RightPassword!99"
		},
	}
	userRepo := &totpVMUserRepoStub{user: user}
	cache := &setupPwdCacheStub{}
	settings := &totpTestSettingsStub{totpEnabled: true, emailVerifyEnabled: false}
	svc := NewTotpService(userRepo, nil, cache, settings, nil, nil)
	limiter := newSetupPwdLimiterStub(5)
	svc.SetPasswordAttemptLimiter(limiter)

	// 1. Five wrong passwords return ErrPasswordIncorrect; 6th returns ErrTotpTooManyAttempts even with right password.
	for i := 0; i < 5; i++ {
		_, err := svc.InitiateSetup(ctx, user.ID, "", "WrongPassword!")
		require.ErrorIs(t, err, ErrPasswordIncorrect, "attempt %d", i+1)
	}
	_, err := svc.InitiateSetup(ctx, user.ID, "", "RightPassword!99")
	require.ErrorIs(t, err, ErrTotpTooManyAttempts)
	require.Nil(t, cache.saved, "rate-limited setup must not create setup session")

	// 2. Empty password does not consume limiter budget.
	checksBeforeEmpty := limiter.checkCalls
	_, err = svc.InitiateSetup(ctx, user.ID, "", "")
	require.ErrorIs(t, err, ErrPasswordRequired)
	require.Equal(t, checksBeforeEmpty, limiter.checkCalls)

	// 3. After window resets, valid password succeeds and resets limiter.
	limiter.Reset(ctx, user.ID)
	limiter.resetCalls = 0
	resp, err := svc.InitiateSetup(ctx, user.ID, "", "RightPassword!99")
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.NotEmpty(t, resp.SetupToken)
	require.Equal(t, 1, limiter.resetCalls)

	// 4. Redis/limiter failure fails closed with ErrTotpUnavailable.
	limiter.err = errors.New("redis timeout")
	_, err = svc.InitiateSetup(ctx, user.ID, "", "RightPassword!99")
	require.ErrorIs(t, err, ErrTotpUnavailable)
}

func TestTotpInitiateSetup_EmailVerifyBranchSkipsPasswordLimiter(t *testing.T) {
	ctx := context.Background()
	user := &UserAccount{
		ID:     502,
		Email:  "carol@example.com",
		Role:   "user",
		Active: true,
	}
	userRepo := &totpVMUserRepoStub{user: user}
	cache := &setupPwdCacheStub{}
	settings := &totpTestSettingsStub{totpEnabled: true, emailVerifyEnabled: true}
	emailVerifier := &setupEmailVerifierStub{}
	svc := NewTotpService(userRepo, nil, cache, settings, emailVerifier, nil)
	limiter := newSetupPwdLimiterStub(5)
	limiter.err = errors.New("should not be called")
	svc.SetPasswordAttemptLimiter(limiter)

	resp, err := svc.InitiateSetup(ctx, user.ID, "123456", "")
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, 1, emailVerifier.calls)
	require.Zero(t, limiter.checkCalls, "email verification branch must not consume password limiter")
}
