//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/alicebob/miniredis/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestAuthServiceJWTIssuerAudienceZeroLogoutValidation(t *testing.T) {
	secret := "unit-test-jwt-secret-placeholder-32-chars"
	user := &User{ID: 42, Email: "alice@example.com", Role: RoleUser, Status: StatusActive}

	makeService := func(requireIssAud bool) *AuthService {
		cfg := &config.Config{
			JWT: config.JWTConfig{
				Secret:                   secret,
				AccessTokenExpireMinutes: 60,
				Issuer:                   DefaultJWTIssuer,
				Audience:                 DefaultJWTAudience,
				RequireIssAud:            requireIssAud,
			},
		}
		return NewAuthService(nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	}

	signCustom := func(reg jwt.RegisteredClaims) string {
		t.Helper()
		claims := &JWTClaims{
			UserID:           user.ID,
			Email:            user.Email,
			Role:             user.Role,
			TokenVersion:     1,
			RegisteredClaims: reg,
		}
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
		require.NoError(t, err)
		return tok
	}

	now := time.Now()
	validExp := jwt.NewNumericDate(now.Add(time.Hour))
	validIat := jwt.NewNumericDate(now)

	svcLenient := makeService(false)
	svcStrict := makeService(true)

	// 1) Newly generated token carries iss="sub2api" and aud=["sub2api-api"] and validates in both modes.
	signed, err := svcLenient.GenerateToken(context.Background(), user)
	require.NoError(t, err)
	claims, err := svcLenient.ValidateToken(signed)
	require.NoError(t, err)
	require.Equal(t, DefaultJWTIssuer, claims.Issuer)
	require.Equal(t, jwt.ClaimStrings{DefaultJWTAudience}, claims.Audience)

	claimsStrict, err := svcStrict.ValidateToken(signed)
	require.NoError(t, err)
	require.Equal(t, user.ID, claimsStrict.UserID)

	// 2) Legacy token with empty iss/aud: accepted in Phase 1 lenient mode, rejected in strict mode.
	legacyTok := signCustom(jwt.RegisteredClaims{ExpiresAt: validExp, IssuedAt: validIat, NotBefore: validIat})
	legacyClaims, err := svcLenient.ValidateToken(legacyTok)
	require.NoError(t, err, "Phase 1 default must accept legacy tokens without iss/aud")
	require.Equal(t, user.ID, legacyClaims.UserID)

	_, err = svcStrict.ValidateToken(legacyTok)
	require.ErrorIs(t, err, ErrInvalidToken, "JWT_REQUIRE_ISS_AUD=true must reject legacy tokens missing iss/aud")

	// 3) Wrong non-empty iss: rejected immediately in BOTH lenient and strict modes.
	wrongIssTok := signCustom(jwt.RegisteredClaims{
		Issuer:    "other-service",
		Audience:  jwt.ClaimStrings{DefaultJWTAudience},
		ExpiresAt: validExp,
		IssuedAt:  validIat,
		NotBefore: validIat,
	})
	_, err = svcLenient.ValidateToken(wrongIssTok)
	require.ErrorIs(t, err, ErrInvalidToken)
	_, err = svcStrict.ValidateToken(wrongIssTok)
	require.ErrorIs(t, err, ErrInvalidToken)

	// 4) Wrong non-empty aud: rejected immediately in BOTH lenient and strict modes.
	wrongAudTok := signCustom(jwt.RegisteredClaims{
		Issuer:    DefaultJWTIssuer,
		Audience:  jwt.ClaimStrings{"other-audience"},
		ExpiresAt: validExp,
		IssuedAt:  validIat,
		NotBefore: validIat,
	})
	_, err = svcLenient.ValidateToken(wrongAudTok)
	require.ErrorIs(t, err, ErrInvalidToken)
	_, err = svcStrict.ValidateToken(wrongAudTok)
	require.ErrorIs(t, err, ErrInvalidToken)

	// 5) Expired token with wrong issuer is rejected as ErrInvalidToken (not ErrTokenExpired).
	expiredWrongIss := signCustom(jwt.RegisteredClaims{
		Issuer:    "other-service",
		Audience:  jwt.ClaimStrings{DefaultJWTAudience},
		ExpiresAt: jwt.NewNumericDate(now.Add(-time.Minute)),
		IssuedAt:  jwt.NewNumericDate(now.Add(-2 * time.Hour)),
		NotBefore: jwt.NewNumericDate(now.Add(-2 * time.Hour)),
	})
	_, err = svcLenient.ValidateToken(expiredWrongIss)
	require.ErrorIs(t, err, ErrInvalidToken)
}

func TestRedisLoginLockoutStoreThresholdTTLUnlockAndFailOpen(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	store := NewRedisLoginLockoutStore(client)
	email := "  Alice@Example.COM "

	expectedHash := sha256.Sum256([]byte("alice@example.com"))
	expectedKey := "auth:login:fail:" + hex.EncodeToString(expectedHash[:])
	require.Equal(t, expectedKey, LoginLockoutKey(email))

	// First 9 failures do not lock out, and every write keeps a bounded EX <= 900s TTL.
	for i := 1; i <= 9; i++ {
		locked, _ := store.RecordFailure(ctx, email)
		require.False(t, locked, "attempt %d must not lock yet", i)
		ttl := mr.TTL(expectedKey)
		require.Greater(t, ttl, time.Duration(0), "key must always carry bounded TTL for noeviction Redis")
		require.LessOrEqual(t, ttl, 15*time.Minute)
	}
	locked, _ := store.IsLocked(ctx, "alice@example.com")
	require.False(t, locked)

	// 10th failure triggers 15m lock.
	locked, retryAfter := store.RecordFailure(ctx, "alice@example.com")
	require.True(t, locked)
	require.Greater(t, retryAfter, 14*time.Minute)
	require.LessOrEqual(t, retryAfter, 15*time.Minute)

	locked, retryAfter = store.IsLocked(ctx, "ALICE@example.com")
	require.True(t, locked)
	require.Greater(t, retryAfter, time.Duration(0))

	// Clear unlocks immediately.
	require.NoError(t, store.Clear(ctx, "alice@example.com"))
	locked, _ = store.IsLocked(ctx, "alice@example.com")
	require.False(t, locked)

	// Redis outage fails open cleanly.
	mr.Close()
	locked, _ = store.IsLocked(ctx, "alice@example.com")
	require.False(t, locked)
	locked, _ = store.RecordFailure(ctx, "alice@example.com")
	require.False(t, locked)
}
