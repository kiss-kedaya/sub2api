package routes

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIFilesRoutesUseOpenAIErrorWriterAndSkipPreReadMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()

	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Gateway.MaxBodySize = 64 * 1024 * 1024
	cfg.Gateway.TextMaxBodySize = 32 * 1024 * 1024
	cfg.Gateway.FilesMaxUploadBytes = 10 * 1024 * 1024

	// Fake API key auth injecting an ungrouped key to verify RequireGroupAssignment uses OpenAIErrorWriter.
	ungroupedAuth := middleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		key := &service.APIKey{
			ID:     1,
			UserID: 1,
			Status: service.StatusActive,
			User:   &service.User{ID: 1, Status: service.StatusActive, Balance: 10, Concurrency: 5},
		}
		c.Set(string(middleware.ContextKeyAPIKey), key)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 5})
		c.Next()
	})

	settingSvc := &service.SettingService{}
	h := &handler.Handlers{
		Gateway:       &handler.GatewayHandler{},
		OpenAIGateway: &handler.OpenAIGatewayHandler{},
		AsyncImage:    &handler.AsyncImageHandler{},
		BatchImage:    &handler.BatchImageHandler{},
	}
	RegisterGatewayRoutes(r, h, ungroupedAuth, nil, nil, nil, settingSvc, nil, cfg)

	// Verify all /v1/files and /files routes are registered and emit OpenAI-format errors on missing group.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/files"},
		{http.MethodGet, "/v1/files"},
		{http.MethodGet, "/v1/files/file-123"},
		{http.MethodDelete, "/v1/files/file-123"},
		{http.MethodGet, "/v1/files/file-123/content"},
		{http.MethodPost, "/files"},
		{http.MethodGet, "/files/file-123/content"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte(`{"model":"a","model":"b"}`)))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		// If RejectConflictingRequestFields had run, duplicate "model" would return 400.
		// Because /v1/files bypasses it, RequireGroupAssignment runs and returns 403 OpenAI error format!
		require.Equal(t, http.StatusForbidden, rec.Code, "%s %s body=%s", tc.method, tc.path, rec.Body.String())
		require.Equal(t, "permission_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String(), "%s %s body=%s", tc.method, tc.path, rec.Body.String())
		require.Equal(t, "permission_denied", gjson.GetBytes(rec.Body.Bytes(), "error.code").String(), "%s %s body=%s", tc.method, tc.path, rec.Body.String())
	}
}
