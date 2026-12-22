//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestTotpSetupAndPasswordChangeBucketsAreIsolatedFromTwoFactorBucket(t *testing.T) {
	srv := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: srv.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })

	ctx := context.Background()
	const userID int64 = 42

	twoFactorLimiter := NewTwoFactorRateLimiter(client)
	totpSetupPwdLimiter := NewTotpSetupPasswordRateLimiter(client)
	pwdChangeLimiter := NewPasswordChangeRateLimiter(client)

	// 1. Exhaust TOTP setup password budget (5 failures -> 6th blocked).
	for i := 0; i < TwoFactorRateLimitMaxAttempts; i++ {
		allowed, _, err := totpSetupPwdLimiter.Check(ctx, userID)
		require.NoError(t, err)
		require.True(t, allowed, "attempt %d should be allowed", i+1)
	}
	allowed, retryAfter, err := totpSetupPwdLimiter.Check(ctx, userID)
	require.NoError(t, err)
	require.False(t, allowed, "6th TOTP setup password attempt must be rate-limited")
	require.Greater(t, retryAfter.Seconds(), 0.0)

	// Verify 2FA/step-up bucket (2fa:verify:user:42) is completely unaffected (all 5 attempts remain!).
	for i := 0; i < TwoFactorRateLimitMaxAttempts; i++ {
		tfAllowed, _, tfErr := twoFactorLimiter.Check(ctx, userID)
		require.NoError(t, tfErr)
		require.True(t, tfAllowed, "2FA bucket attempt %d must NOT be affected by TOTP setup password failures", i+1)
	}
	// And password_change bucket is also completely independent.
	for i := 0; i < TwoFactorRateLimitMaxAttempts; i++ {
		pcAllowed, _, pcErr := pwdChangeLimiter.Check(ctx, userID)
		require.NoError(t, pcErr)
		require.True(t, pcAllowed, "password_change bucket attempt %d must be independent", i+1)
	}
	pcAllowed, _, err := pwdChangeLimiter.Check(ctx, userID)
	require.NoError(t, err)
	require.False(t, pcAllowed, "6th password_change attempt must be rate-limited")

	// 2. Resetting TOTP setup password bucket MUST NOT clear 2fa:verify:user:42 or password_change:verify:user:42.
	totpSetupPwdLimiter.Reset(ctx, userID)
	tfAllowed, _, err := twoFactorLimiter.Check(ctx, userID)
	require.NoError(t, err)
	require.False(t, tfAllowed, "resetting totp_setup_password bucket must never clear 2fa:verify:user:")
	pcAllowed, _, err = pwdChangeLimiter.Check(ctx, userID)
	require.NoError(t, err)
	require.False(t, pcAllowed, "resetting totp_setup_password bucket must never clear password_change:verify:user:")

	// 3. Redis unavailable -> fail closed with error.
	srv.Close()
	_, _, err = totpSetupPwdLimiter.Check(ctx, userID)
	require.Error(t, err, "totpSetupPwdLimiter must return error when Redis is down")
	_, _, err = pwdChangeLimiter.Check(ctx, userID)
	require.Error(t, err, "pwdChangeLimiter must return error when Redis is down")
}

func TestPanelRateLimiter_TotpSetupAndPasswordChangeRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	srv := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: srv.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })

	limiter := NewPanelRateLimiter(client, nil)
	r := gin.New()
	asUser := func(c *gin.Context) {
		c.Set(string(ContextKeyUser), AuthSubject{UserID: 77})
		c.Next()
	}
	okHandler := func(c *gin.Context) { c.Status(http.StatusOK) }

	r.POST("/api/v1/user/totp/setup", asUser, limiter.TotpSetup(), okHandler)
	r.PUT("/api/v1/user/password", asUser, limiter.PasswordChange(), okHandler)
	r.POST("/api/v1/user/account-bindings/email", asUser, limiter.PasswordChange(), okHandler)

	// POST /user/totp/setup allows 10 req/min and rejects the 11th with 429.
	for i := 0; i < totpSetupRPM; i++ {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/user/totp/setup", nil))
		require.Equal(t, http.StatusOK, w.Code, "totp setup req %d", i+1)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/user/totp/setup", nil))
	require.Equal(t, http.StatusTooManyRequests, w.Code)

	// PUT /user/password and POST /user/account-bindings/email share password_change bucket (10 req/min),
	// independent from totp_setup bucket.
	for i := 0; i < passwordChangeRPM-1; i++ {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/user/password", nil))
		require.Equal(t, http.StatusOK, w.Code, "password change req %d", i+1)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/user/account-bindings/email", nil))
	require.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/user/password", nil))
	require.Equal(t, http.StatusTooManyRequests, w.Code)
}
