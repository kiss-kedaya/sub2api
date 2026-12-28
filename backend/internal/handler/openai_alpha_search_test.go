package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAlphaSearchQueueTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	synctest.Test(t, func(t *testing.T) {
		cfg := &config.Config{RunMode: config.RunModeSimple}
		cfg.Gateway.AlphaSearch = config.AlphaSearchConfig{MaxConcurrentPerUser: 1, WaitTimeoutSeconds: 15}
		h := NewOpenAIGatewayHandler(&service.OpenAIGatewayService{}, service.NewConcurrencyService(nil),
			&service.BillingCacheService{}, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
		release := h.alphaSearchLimiter.acquire(t.Context(), 2)
		require.NotNil(t, release)
		defer release()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/alpha/search", strings.NewReader(`{"model":"gpt-5.6-sol","commands":{}}`))
		group := &service.Group{ID: 42, Platform: service.PlatformOpenAI}
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 7, GroupID: &group.ID, Group: group, User: &service.User{ID: 2}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 2})

		start := time.Now()
		h.AlphaSearch(c)
		require.Equal(t, 15*time.Second, time.Since(start))
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Equal(t, "1", rec.Header().Get("Retry-After"))
		require.Contains(t, rec.Body.String(), "rate_limit_error")
	})
}
