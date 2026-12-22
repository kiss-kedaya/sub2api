//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

type stubPasswordAttemptLimiter struct {
	mu          sync.Mutex
	maxAttempts int
	counts      map[int64]int
	checkCalls  int
	resetCalls  int
	err         error
}

func newStubPasswordAttemptLimiter(maxAttempts int) *stubPasswordAttemptLimiter {
	return &stubPasswordAttemptLimiter{
		maxAttempts: maxAttempts,
		counts:      map[int64]int{},
	}
}

func (l *stubPasswordAttemptLimiter) Check(_ context.Context, userID int64) (bool, time.Duration, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.checkCalls++
	if l.err != nil {
		return false, 0, l.err
	}
	if l.counts[userID] >= l.maxAttempts {
		return false, 45 * time.Second, nil
	}
	l.counts[userID]++
	return true, 0, nil
}

func (l *stubPasswordAttemptLimiter) Reset(_ context.Context, userID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.resetCalls++
	delete(l.counts, userID)
}

type pwdChangeUserRepoStub struct {
	UserRepository
	users       map[int64]*User
	updateCalls int
}

func (r *pwdChangeUserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *pwdChangeUserRepoStub) GetByEmail(_ context.Context, emailAddr string) (*User, error) {
	for _, u := range r.users {
		if u.Email == emailAddr {
			cp := *u
			return &cp, nil
		}
	}
	return nil, ErrUserNotFound
}

func (r *pwdChangeUserRepoStub) ExistsByEmailAlias(_ context.Context, _ string) (bool, error) {
	return false, nil
}

func (r *pwdChangeUserRepoStub) Update(_ context.Context, u *User, _ UserUpdateFields) error {
	r.updateCalls++
	cp := *u
	r.users[cp.ID] = &cp
	return nil
}

type pwdChangeEmailCacheStub struct {
	email.EmailCache
	code string
}

func (c *pwdChangeEmailCacheStub) GetVerificationCode(_ context.Context, _ string) (*email.VerificationCodeData, error) {
	return &email.VerificationCodeData{
		Code:      c.code,
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	}, nil
}

func (c *pwdChangeEmailCacheStub) DeleteVerificationCode(_ context.Context, _ string) error {
	return nil
}

func TestUserServiceChangePassword_IsolatedRateLimitAndFailClosed(t *testing.T) {
	ctx := context.Background()
	user := &User{ID: 101, Email: "alice@example.com", Status: StatusActive}
	require.NoError(t, user.SetPassword("CorrectPass!123"))

	repo := &pwdChangeUserRepoStub{users: map[int64]*User{user.ID: user}}
	limiter := newStubPasswordAttemptLimiter(5)
	svc := NewUserService(repo, nil, nil, nil)
	svc.SetPasswordAttemptLimiter(limiter)

	// 1. Five wrong current passwords return ErrPasswordIncorrect; 6th returns 429 even with correct password.
	for i := 0; i < 5; i++ {
		err := svc.ChangePassword(ctx, user.ID, ChangePasswordRequest{
			CurrentPassword: "WrongPassword!",
			NewPassword:     "NewPassword!456",
		})
		require.ErrorIs(t, err, ErrPasswordIncorrect, "attempt %d", i+1)
	}
	err := svc.ChangePassword(ctx, user.ID, ChangePasswordRequest{
		CurrentPassword: "CorrectPass!123",
		NewPassword:     "NewPassword!456",
	})
	require.ErrorIs(t, err, ErrPasswordChangeRateLimited)
	require.Zero(t, repo.updateCalls, "rate-limited attempt must not update password")

	// 2. Fresh window: valid password succeeds and resets attempt budget.
	limiter.Reset(ctx, user.ID)
	limiter.resetCalls = 0
	err = svc.ChangePassword(ctx, user.ID, ChangePasswordRequest{
		CurrentPassword: "CorrectPass!123",
		NewPassword:     "NewPassword!456",
	})
	require.NoError(t, err)
	require.Equal(t, 1, repo.updateCalls)
	require.Equal(t, 1, limiter.resetCalls)

	// 3. Redis/limiter unavailable -> fail closed with 503 ErrPasswordVerifyUnavailable.
	limiter.err = errors.New("redis connection refused")
	err = svc.ChangePassword(ctx, user.ID, ChangePasswordRequest{
		CurrentPassword: "NewPassword!456",
		NewPassword:     "AnotherPass!789",
	})
	require.ErrorIs(t, err, ErrPasswordVerifyUnavailable)
	require.Equal(t, 1, repo.updateCalls, "fail-closed error must not update password")
}

func TestAuthServiceBindEmailIdentity_RateLimitsRebindButNeverBlocksFirstRealEmailBind(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{}
	settingRepo := newStubSettingRepo()
	settingSvc := NewSettingService(settingRepo, cfg)
	emailSvc := NewEmailService(settingRepo, &pwdChangeEmailCacheStub{code: "654321"})

	// A. User who ALREADY has a bound real email (!firstRealEmailBind): password check IS rate-limited & fail-closed.
	boundUser := &User{ID: 201, Email: "bound@example.com", Status: StatusActive}
	require.NoError(t, boundUser.SetPassword("BoundPass!123"))

	// B. OAuth user with synthetic placeholder email (firstRealEmailBind == true): setting initial password MUST NOT be blocked.
	oauthUser := &User{
		ID:           202,
		Email:        "oauth-user" + LinuxDoConnectSyntheticEmailDomain,
		Status:       StatusActive,
		PasswordHash: "random-unusable-hash",
	}

	repo := &pwdChangeUserRepoStub{
		users: map[int64]*User{
			boundUser.ID: boundUser,
			oauthUser.ID: oauthUser,
		},
	}
	authSvc := NewAuthService(nil, repo, nil, nil, cfg, settingSvc, emailSvc, nil, nil, nil, nil, nil, nil)
	limiter := newStubPasswordAttemptLimiter(5)
	authSvc.SetPasswordAttemptLimiter(limiter)

	// 1. Bound user exhausts 5 wrong current passwords -> 6th fails with 429 even with correct password.
	for i := 0; i < 5; i++ {
		_, err := authSvc.BindEmailIdentity(ctx, boundUser.ID, "new-bound@example.com", "654321", "WrongPass!")
		require.ErrorIs(t, err, ErrPasswordIncorrect)
	}
	_, err := authSvc.BindEmailIdentity(ctx, boundUser.ID, "new-bound@example.com", "654321", "BoundPass!123")
	require.ErrorIs(t, err, ErrPasswordChangeRateLimited)

	// 2. Bound user fails closed when Redis/limiter is unavailable.
	limiter.err = errors.New("redis unavailable")
	_, err = authSvc.BindEmailIdentity(ctx, boundUser.ID, "new-bound@example.com", "654321", "BoundPass!123")
	require.ErrorIs(t, err, ErrPasswordVerifyUnavailable)

	// 3. CRITICAL GUARD: firstRealEmailBind MUST NOT touch limiter and MUST SUCCEED even when limiter is failing/exhausted!
	checksBefore := limiter.checkCalls
	updated, err := authSvc.BindEmailIdentity(ctx, oauthUser.ID, "first-real@example.com", "654321", "InitialPass!123")
	require.NoError(t, err, "firstRealEmailBind setting initial password must never be blocked by password-change rate limiter")
	require.NotNil(t, updated)
	require.Equal(t, "first-real@example.com", updated.Email)
	require.Equal(t, checksBefore, limiter.checkCalls, "firstRealEmailBind must skip passwordLimiter.Check entirely")
}
