//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyAuth_BalanceDisabledBlocksBalanceAndBonusNeutrally(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{RunMode: config.RunModeStandard}

	newAuthSvc := func(key *service.APIKey) *service.APIKeyService {
		repo := fakeAPIKeyRepo{getByKey: func(_ context.Context, raw string) (*service.APIKey, error) {
			if raw == key.Key {
				return key, nil
			}
			return nil, service.ErrAPIKeyNotFound
		}}
		return service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
	}

	t.Run("standard balance group returns neutral 403 without subsite wording", func(t *testing.T) {
		gid := int64(50)
		key := &service.APIKey{
			ID:      1,
			UserID:  101,
			GroupID: &gid,
			Key:     "test-balance-disabled-key-01",
			Status:  service.StatusActive,
			User: &service.User{
				ID:              101,
				Status:          service.StatusActive,
				Role:            service.RoleUser,
				Balance:         50.0,
				BalanceDisabled: true,
				Concurrency:     5,
			},
			Group: &service.Group{
				ID:               gid,
				Name:             "default",
				Platform:         service.PlatformOpenAI,
				Status:           service.StatusActive,
				SubscriptionType: service.SubscriptionTypeStandard,
			},
		}
		r := gin.New()
		r.POST("/v1/chat/completions", gin.HandlerFunc(NewAPIKeyAuthMiddleware(newAuthSvc(key), nil, cfg)), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+key.Key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusForbidden, w.Code)
		body := w.Body.String()
		require.Contains(t, body, "BALANCE_DISABLED")
		require.Contains(t, body, "Account balance is disabled")
		require.NotContains(t, strings.ToLower(body), "subsite")
		require.NotContains(t, body, "分站")
	})

	t.Run("anthropic messages path returns neutral 403 anthropic error envelope", func(t *testing.T) {
		gid := int64(51)
		key := &service.APIKey{
			ID:      2,
			UserID:  102,
			GroupID: &gid,
			Key:     "test-balance-disabled-key-02",
			Status:  service.StatusActive,
			User: &service.User{
				ID:              102,
				Status:          service.StatusActive,
				Role:            service.RoleUser,
				Balance:         50.0,
				BalanceDisabled: true,
				Concurrency:     5,
			},
			Group: &service.Group{
				ID:               gid,
				Name:             "claude",
				Platform:         service.PlatformAnthropic,
				Status:           service.StatusActive,
				SubscriptionType: service.SubscriptionTypeStandard,
			},
		}
		r := gin.New()
		r.POST("/v1/messages", gin.HandlerFunc(NewAPIKeyAuthMiddleware(newAuthSvc(key), nil, cfg)), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{}`))
		req.Header.Set("x-api-key", key.Key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "Account balance is disabled")
		require.NotContains(t, strings.ToLower(w.Body.String()), "subsite")
	})

	t.Run("model discovery and usage read endpoints stay accessible when balance is disabled", func(t *testing.T) {
		gid := int64(52)
		key := &service.APIKey{
			ID:      3,
			UserID:  103,
			GroupID: &gid,
			Key:     "test-balance-disabled-key-03",
			Status:  service.StatusActive,
			User: &service.User{
				ID:              103,
				Status:          service.StatusActive,
				Role:            service.RoleUser,
				Balance:         50.0,
				BalanceDisabled: true,
				Concurrency:     5,
			},
			Group: &service.Group{
				ID:               gid,
				Name:             "default",
				Platform:         service.PlatformOpenAI,
				Status:           service.StatusActive,
				SubscriptionType: service.SubscriptionTypeStandard,
			},
		}
		r := gin.New()
		r.GET("/v1/models", gin.HandlerFunc(NewAPIKeyAuthMiddleware(newAuthSvc(key), nil, cfg)), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+key.Key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("google middleware blocks balance-disabled personal keys with neutral 403", func(t *testing.T) {
		gid := int64(53)
		key := &service.APIKey{
			ID:      4,
			UserID:  104,
			GroupID: &gid,
			Key:     "test-balance-disabled-key-04",
			Status:  service.StatusActive,
			User: &service.User{
				ID:              104,
				Status:          service.StatusActive,
				Role:            service.RoleUser,
				Balance:         50.0,
				BalanceDisabled: true,
				Concurrency:     5,
			},
			Group: &service.Group{
				ID:               gid,
				Name:             "gemini",
				Platform:         service.PlatformGemini,
				Status:           service.StatusActive,
				SubscriptionType: service.SubscriptionTypeStandard,
			},
		}
		r := gin.New()
		r.POST("/v1beta/models/gemini-2.5-pro:generateContent", APIKeyAuthGoogle(newAuthSvc(key), cfg), func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", strings.NewReader(`{}`))
		req.Header.Set("x-goog-api-key", key.Key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
		require.Contains(t, w.Body.String(), "Account balance is disabled")
	})

	t.Run("queue and WS revalidator rejects balance-disabled personal keys", func(t *testing.T) {
		gid := int64(54)
		initial := &service.APIKey{
			ID:      5,
			UserID:  105,
			GroupID: &gid,
			Key:     "test-balance-disabled-key-05",
			Status:  service.StatusActive,
			User: &service.User{
				ID:              105,
				Status:          service.StatusActive,
				Role:            service.RoleUser,
				Balance:         50.0,
				BalanceDisabled: false,
			},
			Group: &service.Group{
				ID:               gid,
				Platform:         service.PlatformOpenAI,
				Status:           service.StatusActive,
				SubscriptionType: service.SubscriptionTypeStandard,
			},
		}
		refreshed := *initial
		uCopy := *initial.User
		uCopy.BalanceDisabled = true
		refreshed.User = &uCopy

		revalidator := newAPIKeyAuthRevalidatorWithOptions(
			func(context.Context, string) (*service.APIKey, error) { return &refreshed, nil },
			nil,
			initial.Key,
			"1.2.3.4",
			initial,
			false,
		)
		_, err := revalidator(context.Background())
		require.Error(t, err)
		require.ErrorIs(t, err, service.ErrBalanceDisabled)
	})
}
