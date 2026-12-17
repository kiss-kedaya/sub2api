//go:build unit

package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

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
