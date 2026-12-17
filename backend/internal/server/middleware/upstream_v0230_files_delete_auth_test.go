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
	"github.com/stretchr/testify/require"
)

func TestUpstreamV0230_IsOpenAIFileDeleteRequest(t *testing.T) {
	for _, tc := range []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodDelete, "/v1/files/file-123", true},
		{http.MethodDelete, "/files/file-123", true},
		{http.MethodDelete, "/openai/v1/files/file-123", true},
		{http.MethodDelete, "/v1/files/file-123/", true},
		{http.MethodPost, "/v1/files", false},
		{http.MethodGet, "/v1/files/file-123", false},
		{http.MethodGet, "/v1/files/file-123/content", false},
		{http.MethodDelete, "/v1/files", false},
		{http.MethodDelete, "/v1/files/", false},
		{http.MethodDelete, "/v1/files/file-123/content", false},
		{http.MethodDelete, "/v1/files/../responses", false},
	} {
		require.Equal(t, tc.want, isOpenAIFileDeleteRequest(tc.method, tc.path), "%s %s", tc.method, tc.path)
	}
}

func TestUpstreamV0230_APIKeyAuthZeroBalanceAllowsFileDeleteOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	gid := int64(77)
	key := &service.APIKey{
		ID:      7701,
		UserID:  7702,
		GroupID: &gid,
		Key:     "test-zero-bal-files-key-01",
		Status:  service.StatusActive,
		User: &service.User{
			ID:          7702,
			Status:      service.StatusActive,
			Role:        service.RoleUser,
			Balance:     0,
			Concurrency: 5,
		},
		Group: &service.Group{
			ID:               gid,
			Name:             "openai-std",
			Platform:         service.PlatformOpenAI,
			Status:           service.StatusActive,
			SubscriptionType: service.SubscriptionTypeStandard,
		},
	}
	repo := fakeAPIKeyRepo{getByKey: func(_ context.Context, raw string) (*service.APIKey, error) {
		if raw == key.Key {
			return key, nil
		}
		return nil, service.ErrAPIKeyNotFound
	}}
	authSvc := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)

	r := gin.New()
	r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(authSvc, nil, cfg)))
	r.DELETE("/v1/files/:id", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"deleted": true}) })
	r.POST("/v1/files", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"uploaded": true}) })

	// Zero-balance user can DELETE /v1/files/:id
	delReq := httptest.NewRequest(http.MethodDelete, "/v1/files/file-abc123", nil)
	delReq.Header.Set("Authorization", "Bearer "+key.Key)
	delRec := httptest.NewRecorder()
	r.ServeHTTP(delRec, delReq)
	require.Equal(t, http.StatusOK, delRec.Code, delRec.Body.String())

	// Zero-balance user is still blocked on POST /v1/files
	postReq := httptest.NewRequest(http.MethodPost, "/v1/files", nil)
	postReq.Header.Set("Authorization", "Bearer "+key.Key)
	postRec := httptest.NewRecorder()
	r.ServeHTTP(postRec, postReq)
	require.NotEqual(t, http.StatusOK, postRec.Code)
}

func TestUpstreamV0230_APIKeyAuthFileDeleteRejectsInvalidAndExhaustedKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	gid := int64(77)
	past := time.Now().Add(-time.Hour)
	sub10 := int64(10)
	teamID := int64(88)
	memberQuota := 10.0

	baseKey := func(raw string) *service.APIKey {
		return &service.APIKey{
			ID:      7801,
			UserID:  7802,
			GroupID: &gid,
			Key:     raw,
			Status:  service.StatusActive,
			User: &service.User{
				ID:          7802,
				Status:      service.StatusActive,
				Role:        service.RoleUser,
				Balance:     0,
				Concurrency: 5,
			},
			Group: &service.Group{
				ID:               gid,
				Name:             "openai-std",
				Platform:         service.PlatformOpenAI,
				Status:           service.StatusActive,
				SubscriptionType: service.SubscriptionTypeStandard,
			},
		}
	}

	t.Run("expired key rejected", func(t *testing.T) {
		k := baseKey("test-files-expired-01")
		k.Status = service.StatusAPIKeyExpired
		k.ExpiresAt = &past
		code, body := runFileDeleteAuthRequest(t, cfg, k, nil)
		require.Equal(t, http.StatusForbidden, code, body)
		require.Contains(t, body, "API_KEY_EXPIRED")
	})

	t.Run("disabled key rejected", func(t *testing.T) {
		k := baseKey("test-files-disabled-01")
		k.Status = service.StatusDisabled
		code, _ := runFileDeleteAuthRequest(t, cfg, k, nil)
		require.Equal(t, http.StatusUnauthorized, code)
	})

	t.Run("quota exhausted key rejected by status and usage", func(t *testing.T) {
		kStatus := baseKey("test-files-qstatus-01")
		kStatus.Status = service.StatusAPIKeyQuotaExhausted
		code, _ := runFileDeleteAuthRequest(t, cfg, kStatus, nil)
		require.Equal(t, http.StatusTooManyRequests, code)

		kUsage := baseKey("test-files-qusage-01")
		kUsage.Quota = 10
		kUsage.QuotaUsed = 10
		code, _ = runFileDeleteAuthRequest(t, cfg, kUsage, nil)
		require.Equal(t, http.StatusTooManyRequests, code)
	})

	t.Run("team member quota exhausted rejected on file delete", func(t *testing.T) {
		k := baseKey("test-files-team-q-01")
		k.TeamID = &teamID
		k.Team = &service.APIKeyTeamContext{
			ID:      teamID,
			Status:  service.StatusActive,
			Balance: 0,
		}
		k.TeamMember = &service.APIKeyTeamMemberContext{
			ID:         8801,
			Status:     service.TeamMemberStatusActive,
			QuotaLimit: memberQuota,
			QuotaUsed:  memberQuota,
		}
		code, body := runFileDeleteAuthRequest(t, cfg, k, nil)
		require.Equal(t, http.StatusTooManyRequests, code, body)
		require.Contains(t, body, "TEAM_MEMBER_QUOTA_EXHAUSTED")
	})

	t.Run("wrong subsite host rejected on file delete", func(t *testing.T) {
		k := baseKey("test-files-subsite-01")
		k.User.SubsiteID = &sub10
		tenant := &service.SubsiteTenant{
			ID:           55,
			Status:       service.SubsiteStatusActive,
			Domain:       "other.example.test",
			DomainStatus: service.SubsiteDomainStatusActive,
		}
		code, _ := runFileDeleteAuthRequest(t, cfg, k, tenant)
		require.Equal(t, http.StatusUnauthorized, code)
	})

	t.Run("queue admission revalidator matches file delete skipBilling and quota checks", func(t *testing.T) {
		k := baseKey("test-files-queue-01")
		k.ConcurrencyLimit = 2
		k.User.BalanceDisabled = true

		// Active key with BalanceDisabled passes both middleware and queue revalidation on DELETE /v1/files/:id.
		code, body := runFileDeleteAuthRequestWithRevalidate(t, cfg, k, k)
		require.Equal(t, http.StatusOK, code, body)

		// If key becomes quota-exhausted while queued, revalidator rejects it.
		exhausted := *k
		exhausted.Status = service.StatusAPIKeyQuotaExhausted
		code, body = runFileDeleteAuthRequestWithRevalidate(t, cfg, k, &exhausted)
		require.Equal(t, http.StatusTooManyRequests, code, body)
	})
}

func runFileDeleteAuthRequest(t *testing.T, cfg *config.Config, key *service.APIKey, tenant *service.SubsiteTenant) (int, string) {
	t.Helper()
	repo := fakeAPIKeyRepo{getByKey: func(_ context.Context, raw string) (*service.APIKey, error) {
		if raw == key.Key {
			return key, nil
		}
		return nil, service.ErrAPIKeyNotFound
	}}
	authSvc := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
	r := gin.New()
	if tenant != nil {
		r.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
			c.Next()
		})
	}
	r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(authSvc, nil, cfg)))
	r.DELETE("/v1/files/:id", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"deleted": true}) })
	req := httptest.NewRequest(http.MethodDelete, "/v1/files/file-abc123", nil)
	req.Header.Set("Authorization", "Bearer "+key.Key)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func runFileDeleteAuthRequestWithRevalidate(t *testing.T, cfg *config.Config, initial, refreshed *service.APIKey) (int, string) {
	t.Helper()
	calls := 0
	repo := fakeAPIKeyRepo{getByKey: func(_ context.Context, raw string) (*service.APIKey, error) {
		if raw != initial.Key {
			return nil, service.ErrAPIKeyNotFound
		}
		calls++
		if calls == 1 {
			return initial, nil
		}
		return refreshed, nil
	}}
	authSvc := service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
	r := gin.New()
	r.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(authSvc, nil, cfg)))
	r.DELETE("/v1/files/:id", func(c *gin.Context) {
		require.True(t, service.HasAPIKeyQueueAuthRevalidator(c.Request.Context()))
		_, ok, err := (&service.ConcurrencyService{}).RevalidateAPIKeyQueueTurn(c.Request.Context())
		require.True(t, ok)
		if err != nil {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"deleted": true})
	})
	req := httptest.NewRequest(http.MethodDelete, "/v1/files/file-abc123", nil)
	req.Header.Set("Authorization", "Bearer "+initial.Key)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}
