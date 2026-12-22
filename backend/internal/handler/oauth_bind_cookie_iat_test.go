//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

type oauthBindIATUserRepoStub struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *oauthBindIATUserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *oauthBindIATUserRepoStub) GetUserAvatar(_ context.Context, _ int64) (*service.UserAvatar, error) {
	return nil, nil
}

func signOAuthBindTestJWT(t *testing.T, authSvc *service.AuthService, secret string, user *service.User, issuedAt *jwt.NumericDate) string {
	t.Helper()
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

func TestResolveOAuthBindTarget_RejectsMissingZeroAndNonPositiveIAT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "oauth-bind-cookie-iat-secret-32!"

	cfg := &config.Config{
		JWT: config.JWTConfig{
			Secret:                   secret,
			AccessTokenExpireMinutes: 60,
			ExpireHour:               1,
		},
	}
	u := &service.User{
		ID:           42,
		Email:        "oauth-bind@example.com",
		Role:         service.RoleUser,
		Status:       service.StatusActive,
		TokenVersion: 1,
	}
	userRepo := &oauthBindIATUserRepoStub{users: map[int64]*service.User{u.ID: u}}
	authSvc := service.NewAuthService(nil, userRepo, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	totpSvc := service.NewTotpService(userRepo, nil, nil, nil, nil, nil)
	h := &AuthHandler{
		authService: authSvc,
		userService: userSvc,
		totpService: totpSvc,
	}

	// -62135596800 is Unix timestamp of Go's zero time.Time{} (year 0001-01-01T00:00:00Z).
	zeroTimeEpoch := jwt.NewNumericDate(time.Unix(-62135596800, 0).UTC())
	require.True(t, zeroTimeEpoch.Time.IsZero())
	unixZero := jwt.NewNumericDate(time.Unix(0, 0).UTC())
	negativeIAT := jwt.NewNumericDate(time.Unix(-100, 0).UTC())
	validNow := jwt.NewNumericDate(time.Now().UTC())

	for _, tc := range []struct {
		name       string
		iat        *jwt.NumericDate
		wantStatus int
	}{
		{name: "missing iat rejected 401", iat: nil, wantStatus: http.StatusUnauthorized},
		{name: "iat=0 rejected 401", iat: unixZero, wantStatus: http.StatusUnauthorized},
		{name: "iat=-62135596800 (zero time) rejected 401", iat: zeroTimeEpoch, wantStatus: http.StatusUnauthorized},
		{name: "negative iat rejected 401", iat: negativeIAT, wantStatus: http.StatusUnauthorized},
		{name: "valid positive iat allowed", iat: validNow, wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := signOAuthBindTestJWT(t, authSvc, secret, u, tc.iat)

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/oauth/github/start?intent=bind_current_user", nil)
			req.AddCookie(&http.Cookie{
				Name:  oauthBindAccessTokenCookieName,
				Value: tok,
				Path:  oauthBindAccessTokenCookiePath,
			})
			c.Request = req

			meta, err := h.resolveOAuthBindTarget(c)
			if tc.wantStatus == http.StatusOK {
				require.NoError(t, err)
				require.NotNil(t, meta)
				require.Equal(t, u.ID, meta.UserID)
				require.Greater(t, meta.TokenIssuedAt, int64(0))
			} else {
				require.ErrorIs(t, err, service.ErrInvalidToken)
				require.Nil(t, meta)
				response.ErrorFrom(c, err)
				require.Equal(t, http.StatusUnauthorized, w.Code)
			}
		})
	}
}
