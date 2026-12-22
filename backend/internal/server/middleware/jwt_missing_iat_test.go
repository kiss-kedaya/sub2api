//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func signSyntheticAccessJWT(t *testing.T, authSvc *service.AuthService, secret string, user *service.User, issuedAt *jwt.NumericDate) string {
	t.Helper()
	// Mint a real token first to inherit the exact Issuer/Audience/TokenVersion contract,
	// then re-sign with the controlled IssuedAt claim under test.
	realTok, err := authSvc.GenerateToken(context.Background(), user)
	require.NoError(t, err)
	realClaims, err := authSvc.ValidateToken(realTok)
	require.NoError(t, err)

	claims := *realClaims
	claims.IssuedAt = issuedAt
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := tok.SignedString([]byte(secret))
	require.NoError(t, err)
	return signed
}

func TestJWTAuthAndAdminAuth_RejectMissingOrZeroIssuedAt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "test-jwt-missing-iat-secret-32b!"

	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   secret,
			AccessTokenExpireMinutes: 60,
			ExpireHour:               1,
		},
	}
	normalUser := &service.User{
		ID:           10,
		Email:        "user@example.com",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
		TokenVersion: 1,
		Concurrency:  5,
	}
	adminUser := &service.User{
		ID:           PrimaryAdminUserID,
		Email:        "admin@example.com",
		Role:         service.RoleAdmin,
		Status:       service.StatusActive,
		TokenVersion: 1,
		Concurrency:  5,
	}
	userRepo := &stubJWTUserRepo{
		users: map[int64]*service.User{
			normalUser.ID: normalUser,
			adminUser.ID:  adminUser,
		},
	}
	authSvc := service.NewAuthService(nil, userRepo, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)

	jwtRouter := gin.New()
	jwtRouter.Use(gin.HandlerFunc(NewJWTAuthMiddleware(authSvc, userSvc, nil, nil)))
	jwtRouter.GET("/u", func(c *gin.Context) { c.Status(http.StatusOK) })

	adminRouter := gin.New()
	adminRouter.Use(gin.HandlerFunc(NewAdminAuthMiddleware(authSvc, userSvc, nil, nil, cfg)))
	adminRouter.GET("/a", func(c *gin.Context) { c.Status(http.StatusOK) })

	zeroEpoch := jwt.NewNumericDate(time.Unix(0, 0))
	negativeEpoch := jwt.NewNumericDate(time.Unix(-10, 0))
	validNow := jwt.NewNumericDate(time.Now())

	for _, tc := range []struct {
		name       string
		iat        *jwt.NumericDate
		wantStatus int
		wantCode   string
	}{
		{name: "missing iat rejected fail-closed", iat: nil, wantStatus: http.StatusUnauthorized, wantCode: "INVALID_TOKEN"},
		{name: "zero unix epoch iat rejected fail-closed", iat: zeroEpoch, wantStatus: http.StatusUnauthorized, wantCode: "INVALID_TOKEN"},
		{name: "negative iat rejected fail-closed", iat: negativeEpoch, wantStatus: http.StatusUnauthorized, wantCode: "INVALID_TOKEN"},
		{name: "valid positive iat allowed", iat: validNow, wantStatus: http.StatusOK},
	} {
		t.Run("jwtAuth/"+tc.name, func(t *testing.T) {
			tok := signSyntheticAccessJWT(t, authSvc, secret, normalUser, tc.iat)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/u", nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			jwtRouter.ServeHTTP(w, req)
			require.Equal(t, tc.wantStatus, w.Code)
			if tc.wantCode != "" {
				require.Contains(t, w.Body.String(), tc.wantCode)
			}
		})

		t.Run("adminAuth/"+tc.name, func(t *testing.T) {
			tok := signSyntheticAccessJWT(t, authSvc, secret, adminUser, tc.iat)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/a", nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			adminRouter.ServeHTTP(w, req)
			require.Equal(t, tc.wantStatus, w.Code)
			if tc.wantCode != "" {
				require.Contains(t, w.Body.String(), tc.wantCode)
			}
		})
	}
}
