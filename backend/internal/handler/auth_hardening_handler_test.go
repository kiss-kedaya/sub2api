//go:build unit

package handler

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAuthPasswordMinLengthRaisedExceptLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)

	bind := func(body string, target any) error {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		return c.ShouldBindJSON(target)
	}

	var regShort RegisterRequest
	require.Error(t, bind(`{"email":"u@example.com","password":"1234567"}`, &regShort))
	var regOK RegisterRequest
	require.NoError(t, bind(`{"email":"u@example.com","password":"12345678"}`, &regOK))

	var resetShort ResetPasswordRequest
	require.Error(t, bind(`{"email":"u@example.com","token":"tok","new_password":"1234567"}`, &resetShort))
	var resetOK ResetPasswordRequest
	require.NoError(t, bind(`{"email":"u@example.com","token":"tok","new_password":"12345678"}`, &resetOK))

	var changeShort ChangePasswordRequest
	require.Error(t, bind(`{"old_password":"old","new_password":"1234567"}`, &changeShort))
	var changeOK ChangePasswordRequest
	require.NoError(t, bind(`{"old_password":"old","new_password":"12345678"}`, &changeOK))

	var oauthShort completeEmailOAuthRequest
	require.Error(t, bind(`{"password":"1234567"}`, &oauthShort))
	var oauthOK completeEmailOAuthRequest
	require.NoError(t, bind(`{"password":"12345678"}`, &oauthOK))

	var pendingShort createPendingOAuthAccountRequest
	require.Error(t, bind(`{"email":"u@example.com","password":"1234567"}`, &pendingShort))
	var pendingOK createPendingOAuthAccountRequest
	require.NoError(t, bind(`{"email":"u@example.com","password":"12345678"}`, &pendingOK))

	// LoginRequest MUST still accept legacy 6-character passwords.
	var loginLegacy LoginRequest
	require.NoError(t, bind(`{"email":"u@example.com","password":"123456"}`, &loginLegacy))
}

type lockoutTestUserRepo struct {
	service.UserRepository
	users map[string]*service.User
}

func (r *lockoutTestUserRepo) GetByEmail(_ context.Context, email string) (*service.User, error) {
	if u, ok := r.users[email]; ok {
		return u, nil
	}
	return nil, service.ErrUserNotFound
}

func (r *lockoutTestUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	for _, u := range r.users {
		if u.ID == id {
			return u, nil
		}
	}
	return nil, service.ErrUserNotFound
}

type inMemoryLoginLockoutStore struct {
	counts map[string]int
}

func newInMemoryLoginLockoutStore() *inMemoryLoginLockoutStore {
	return &inMemoryLoginLockoutStore{counts: make(map[string]int)}
}

func (s *inMemoryLoginLockoutStore) key(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func (s *inMemoryLoginLockoutStore) IsLocked(_ context.Context, email string) (bool, time.Duration) {
	if s.counts[s.key(email)] >= service.LoginLockoutMaxFailures {
		return true, time.Duration(service.LoginLockoutTTLSeconds) * time.Second
	}
	return false, 0
}

func (s *inMemoryLoginLockoutStore) RecordFailure(_ context.Context, email string) (bool, time.Duration) {
	k := s.key(email)
	s.counts[k]++
	if s.counts[k] >= service.LoginLockoutMaxFailures {
		return true, time.Duration(service.LoginLockoutTTLSeconds) * time.Second
	}
	return false, 0
}

func (s *inMemoryLoginLockoutStore) Clear(_ context.Context, email string) error {
	delete(s.counts, s.key(email))
	return nil
}

func TestAuthHandlerLoginPerEmailLockoutUniform429AndNoEnumerationOracle(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "unit-test-jwt-secret-placeholder-32-chars",
			AccessTokenExpireMinutes: 60,
		},
	}
	authSvc := service.NewAuthService(nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	pwHash, err := authSvc.HashPassword("correct-pw-123")
	require.NoError(t, err)

	userRepo := &lockoutTestUserRepo{
		users: map[string]*service.User{
			"exists@example.com": {
				ID:           10,
				Email:        "exists@example.com",
				PasswordHash: pwHash,
				Role:         service.RoleUser,
				Status:       service.StatusActive,
			},
		},
	}
	authSvc = service.NewAuthService(nil, userRepo, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewAuthHandler(cfg, authSvc, nil, nil, nil, nil, nil, nil)
	store := newInMemoryLoginLockoutStore()
	h.SetLoginLockoutStore(store)

	postLogin := func(email, password string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		body := `{"email":"` + email + `","password":"` + password + `"}`
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		h.Login(c)
		return w
	}

	// Both existing and nonexistent emails receive 9x 401 followed by uniform 429 + Retry-After on attempt 10.
	for _, email := range []string{"exists@example.com", "nonexistent@example.com"} {
		for attempt := 1; attempt <= 9; attempt++ {
			w := postLogin(email, "wrong-password")
			require.Equal(t, http.StatusUnauthorized, w.Code, "email=%s attempt=%d", email, attempt)
		}
		w10 := postLogin(email, "wrong-password")
		require.Equal(t, http.StatusTooManyRequests, w10.Code, "email=%s attempt=10 must lock with 429", email)
		require.NotEmpty(t, w10.Header().Get("Retry-After"))
		require.Contains(t, w10.Body.String(), "LOGIN_LOCKED")

		// Subsequent call (even with correct password for existing user) stays locked with 429 until unlocked.
		w11 := postLogin(email, "correct-pw-123")
		require.Equal(t, http.StatusTooManyRequests, w11.Code, "email=%s must remain locked", email)
		require.NotEmpty(t, w11.Header().Get("Retry-After"))
	}

	// Admin unlock clears lockout and allows existing user to log in again.
	require.NoError(t, h.LoginLockoutUnlocker().ClearLoginLockout(context.Background(), "exists@example.com"))
	wUnlocked := postLogin("exists@example.com", "correct-pw-123")
	require.Equal(t, http.StatusOK, wUnlocked.Code)
	require.Zero(t, store.counts["exists@example.com"], "accepted login must clear lockout counter")
}
