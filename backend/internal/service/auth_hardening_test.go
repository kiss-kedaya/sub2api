//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/golang-jwt/jwt/v5"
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

func TestLoginLockoutKeyNormalizesEmail(t *testing.T) {
	expectedHash := sha256.Sum256([]byte("alice@example.com"))
	expectedKey := "auth:login:fail:" + hex.EncodeToString(expectedHash[:])
	require.Equal(t, expectedKey, LoginLockoutKey("  Alice@Example.COM "))
}
