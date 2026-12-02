//go:build unit

package routes

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestRegisterTeamRoutes_NoGinRoutingConflicts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/api/v1")
	h := &handler.Handlers{
		Team:       handler.NewTeamHandler(service.NewTeamService(nil, nil, nil, nil)),
		TeamAPIKey: handler.NewTeamAPIKeyHandler(nil, nil),
	}
	require.NotPanics(t, func() {
		RegisterTeamRoutes(v1, h, nil, nil, nil, nil, nil)
	})
	routes := r.Routes()
	found := map[string]bool{}
	for _, rt := range routes {
		found[rt.Method+" "+rt.Path] = true
	}
	require.True(t, found["GET /api/v1/teams/:id/api-keys"])
	require.True(t, found["POST /api/v1/teams/:id/api-keys"])
	require.True(t, found["PUT /api/v1/teams/:id/api-keys/:key_id"])
	require.True(t, found["DELETE /api/v1/teams/:id/api-keys/:key_id"])
}

func TestRegisterTeamRoutes_DepositEnforcesKeyVerificationRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	r := gin.New()
	v1 := r.Group("/api/v1")
	h := &handler.Handlers{
		Team:       handler.NewTeamHandler(service.NewTeamService(nil, nil, nil, nil)),
		TeamAPIKey: handler.NewTeamAPIKeyHandler(nil, nil),
	}
	fakeJWT := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 77})
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Next()
	})
	limiter := middleware.NewPanelRateLimiter(rdb, nil)
	RegisterTeamRoutes(v1, h, fakeJWT, nil, nil, nil, limiter)

	// KeyVerification allows 10 requests/min per user; the 11th request must hit 429.
	var lastCode int
	for i := 0; i < 11; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/teams/1/wallet/deposit", bytes.NewBufferString(`{"amount":1}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		lastCode = w.Code
		if i < 10 {
			require.NotEqual(t, http.StatusTooManyRequests, w.Code, "request %d should not be rate-limited yet", i+1)
		}
	}
	require.Equal(t, http.StatusTooManyRequests, lastCode, "11th deposit request must be rate-limited by keyVerifyLimit")
}
