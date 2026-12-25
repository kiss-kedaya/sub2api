package routes

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newGatewayRoutesTestRouter(platform ...string) *gin.Engine {
	return newGatewayRoutesTestRouterWithConfig(&config.Config{
		Gateway: config.GatewayConfig{
			MaxBodySize:     1024 * 1024,
			TextMaxBodySize: 1024 * 1024,
		},
	}, platform...)
}

func newGatewayRoutesTestRouterWithConfig(cfg *config.Config, platform ...string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()

	groupPlatform := service.PlatformOpenAI
	if len(platform) > 0 && platform[0] != "" {
		groupPlatform = platform[0]
	}
	RegisterGatewayRoutes(
		router,
		&handler.Handlers{
			Gateway:       &handler.GatewayHandler{},
			OpenAIGateway: &handler.OpenAIGatewayHandler{},
			AsyncImage:    handler.NewAsyncImageHandler(nil, nil),
		},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			groupID := int64(1)
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
				GroupID: &groupID,
				Group:   &service.Group{Platform: groupPlatform},
			})
			c.Next()
		}),
		nil,
		nil,
		nil,
		nil,
		nil,
		cfg,
	)

	return router
}

func TestGatewayRoutesOpenAIResponsesCompactPathIsRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	for _, path := range []string{
		"/v1/responses/compact",
		"/responses/compact",
		"/backend-api/codex/responses",
		"/backend-api/codex/responses/compact",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-5"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit OpenAI responses handler", path)
	}
}

func TestGatewayRoutesOpenAIAlphaSearchPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()
	registered := make(map[string]bool)
	for _, route := range router.Routes() {
		if route.Method == http.MethodPost {
			registered[route.Path] = true
		}
	}

	for _, path := range []string{
		"/v1/alpha/search",
		"/alpha/search",
		"/backend-api/codex/alpha/search",
	} {
		require.True(t, registered[path], "POST %s should be registered", path)
	}
}

func TestGatewayRoutesAlphaSearchRejectsUnsupportedGroup(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformGrok)
	req := httptest.NewRequest(http.MethodPost, "/v1/alpha/search", strings.NewReader(`{"model":"gpt-5.6-sol"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "only available for OpenAI and Composite groups")
}

func TestGatewayRoutesOpenAIImagesPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	for _, path := range []string{
		"/v1/images/generations",
		"/v1/images/edits",
		"/images/generations",
		"/images/edits",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-image-2","prompt":"draw a cat"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit OpenAI images handler", path)
	}
}

func TestGatewayRoutesAsyncImagesPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter()
	registered := make(map[string]bool)
	for _, route := range router.Routes() {
		registered[route.Method+" "+route.Path] = true
	}

	for _, route := range []string{
		"POST /v1/images/generations/async",
		"POST /v1/images/edits/async",
		"GET /v1/images/tasks/:task_id",
		"POST /images/generations/async",
		"POST /images/edits/async",
		"GET /images/tasks/:task_id",
	} {
		require.True(t, registered[route], "%s should be registered", route)
	}
}

func TestGatewayRoutesGrokImagesAndVideosPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformGrok)

	for _, path := range []string{
		"/v1/images/generations",
		"/v1/images/edits",
		"/images/generations",
		"/images/edits",
		"/v1/videos/generations",
		"/v1/videos",
		"/videos",
		"/videos/generations",
		"/v1/videos/edits",
		"/videos/edits",
		"/v1/videos/extensions",
		"/videos/extensions",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"grok-imagine","prompt":"draw a cat"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit Grok media handler", path)
		require.NotContains(t, w.Body.String(), "not supported for this platform")
	}

	for _, path := range []string{
		"/v1/videos/request-123",
		"/videos/request-123",
		"/v1/videos/generations/request-123",
		"/videos/generations/request-123",
		"/v1/videos/edits/request-123",
		"/videos/edits/request-123",
		"/v1/videos/extensions/request-123",
		"/videos/extensions/request-123",
		"/v1/videos/request-123/content",
		"/videos/request-123/content",
		"/v1/videos/generations/request-123/content",
		"/videos/generations/request-123/content",
		"/v1/videos/edits/request-123/content",
		"/videos/edits/request-123/content",
		"/v1/videos/extensions/request-123/content",
		"/videos/extensions/request-123/content",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit Grok video handler", path)
		require.NotContains(t, w.Body.String(), "not supported for this platform")
	}
}

func TestGatewayRoutesGrokCustomVoiceCRUDPathsAreRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformGrok)
	registered := make(map[string]bool)
	for _, route := range router.Routes() {
		registered[route.Method+" "+route.Path] = true
	}
	for _, route := range []string{
		"POST /v1/custom-voices",
		"GET /v1/custom-voices",
		"GET /v1/custom-voices/:voice_id",
		"PATCH /v1/custom-voices/:voice_id",
		"DELETE /v1/custom-voices/:voice_id",
		"GET /v1/custom-voices/:voice_id/audio",
		"POST /custom-voices",
		"GET /custom-voices",
		"GET /custom-voices/:voice_id",
		"PATCH /custom-voices/:voice_id",
		"DELETE /custom-voices/:voice_id",
		"GET /custom-voices/:voice_id/audio",
	} {
		require.True(t, registered[route], "%s should be registered", route)
	}
}

func TestGrokCustomVoiceEndpointUsesRouteTemplateNotRawPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	var got string
	capture := func(c *gin.Context) {
		got = grokCustomVoiceEndpoint(c)
		c.Status(http.StatusOK)
	}
	router.GET("/v1/custom-voices/:voice_id/audio", capture)
	router.GET("/v1/custom-voices/:voice_id", capture)

	for _, tc := range []struct {
		path string
		want string
	}{
		{path: "/v1/custom-voices/voice-123", want: "custom-voices/voice-123"},
		{path: "/v1/custom-voices/voice-123/audio", want: "custom-voices/voice-123/audio"},
		// A voice literally named "audio" matches /:voice_id, not /:voice_id/audio.
		// A raw-path suffix check would turn this profile lookup into an audio download.
		{path: "/v1/custom-voices/audio", want: "custom-voices/audio"},
		{path: "/v1/custom-voices/audio/audio", want: "custom-voices/audio/audio"},
	} {
		got = ""
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, "path=%s", tc.path)
		require.Equal(t, tc.want, got, "path=%s", tc.path)
	}
}

func TestGatewayRoutesCompositeVideoLookupsUseGrokHandler(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)

	for _, path := range []string{
		"/v1/videos/request-123",
		"/videos/request-123",
		"/v1/videos/request-123/content",
		"/videos/request-123/content",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should hit Grok video lookup handler", path)
		require.NotContains(t, w.Body.String(), "not supported for this platform")
	}
}

func TestGatewayRoutesCompositeMessagesWithGrokModelUsesOpenAIGateway(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"grok-4.3","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	require.NotEqual(t, http.StatusNotFound, w.Code)
	require.NotContains(t, w.Body.String(), "not supported")
	require.NotContains(t, w.Body.String(), "OpenAI-compatible endpoint")
	require.NotContains(t, w.Body.String(), "composite groups")
}

func TestGatewayRoutesCompositeChatCompletionsWithGrokModelUsesOpenAIGateway(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)

	for _, path := range []string{"/v1/chat/completions", "/chat/completions"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"grok-4.3","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)

		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s", path)
		require.NotContains(t, w.Body.String(), "not supported")
		require.NotContains(t, w.Body.String(), "OpenAI-compatible endpoint")
		require.NotContains(t, w.Body.String(), "composite groups")
	}
}

func TestGatewayRoutesNonGrokVideosAreRejectedAtPlatformGate(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformOpenAI)

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/v1/videos/generations", `{"model":"grok-imagine-video-1.5","prompt":"waves"}`},
		{http.MethodPost, "/v1/videos", `{"model":"grok-imagine-video-1.5","prompt":"waves"}`},
		{http.MethodPost, "/videos", `{"model":"grok-imagine-video-1.5","prompt":"waves"}`},
		{http.MethodPost, "/videos/generations", `{"model":"grok-imagine-video-1.5","prompt":"waves"}`},
		{http.MethodPost, "/v1/videos/edits", `{"model":"grok-imagine-video","prompt":"waves","video":{"url":"https://example.com/in.mp4"}}`},
		{http.MethodPost, "/videos/edits", `{"model":"grok-imagine-video","prompt":"waves","video":{"url":"https://example.com/in.mp4"}}`},
		{http.MethodPost, "/v1/videos/extensions", `{"model":"grok-imagine-video","prompt":"waves","video":{"url":"https://example.com/in.mp4"}}`},
		{http.MethodPost, "/videos/extensions", `{"model":"grok-imagine-video","prompt":"waves","video":{"url":"https://example.com/in.mp4"}}`},
		{http.MethodGet, "/v1/videos/request-123", ""},
		{http.MethodGet, "/videos/request-123", ""},
		{http.MethodGet, "/v1/videos/generations/request-123", ""},
		{http.MethodGet, "/videos/generations/request-123", ""},
		{http.MethodGet, "/v1/videos/edits/request-123", ""},
		{http.MethodGet, "/videos/edits/request-123", ""},
		{http.MethodGet, "/v1/videos/extensions/request-123", ""},
		{http.MethodGet, "/videos/extensions/request-123", ""},
		{http.MethodGet, "/v1/videos/request-123/content", ""},
		{http.MethodGet, "/videos/request-123/content", ""},
		{http.MethodGet, "/v1/videos/generations/request-123/content", ""},
		{http.MethodGet, "/videos/generations/request-123/content", ""},
		{http.MethodGet, "/v1/videos/edits/request-123/content", ""},
		{http.MethodGet, "/videos/edits/request-123/content", ""},
		{http.MethodGet, "/v1/videos/extensions/request-123/content", ""},
		{http.MethodGet, "/videos/extensions/request-123/content", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "method=%s path=%s", tc.method, tc.path)
		require.Contains(t, w.Body.String(), "Videos API is not supported for this platform")
	}
}

func TestGatewayRoutesSmartRoutingGrokVideoAllowed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	groupID := int64(1)
	RegisterGatewayRoutes(
		router,
		&handler.Handlers{
			Gateway:       &handler.GatewayHandler{},
			OpenAIGateway: &handler.OpenAIGatewayHandler{},
			AsyncImage:    handler.NewAsyncImageHandler(nil, nil),
		},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
				GroupID:       &groupID,
				RouteGroupIDs: []int64{1, 2},
				Group:         &service.Group{ID: 1, Platform: service.PlatformOpenAI},
			})
			c.Next()
		}),
		nil,
		nil,
		nil,
		nil,
		nil,
		&config.Config{
			Gateway: config.GatewayConfig{
				MaxBodySize:     1024 * 1024,
				TextMaxBodySize: 1024 * 1024,
			},
		},
	)

	req := httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"grok-imagine-video-1.5","prompt":"waves"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code)
	require.NotContains(t, w.Body.String(), "not supported")
}

func TestGatewayRoutesCompositeVideoGenerationAllowed(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)

	req := httptest.NewRequest(http.MethodPost, "/v1/videos/generations", strings.NewReader(`{"model":"grok-imagine-video-1.5","prompt":"waves"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code)
	require.NotContains(t, w.Body.String(), "not supported")
}

func TestGatewayRoutesCompositeOpenAIOnlyEndpointsRequireOpenAITarget(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformComposite)

	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"gemini-2.5-pro","input":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)

	req = httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"text-embedding-3-small","input":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code)
}

func TestGatewayRoutesDeepseekEmbeddingsIsSupported(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformDeepseek)

	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"deepseek-chat","input":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code)
	require.NotContains(t, w.Body.String(), "Embeddings API is not supported")
}

func TestGatewayRoutesGeminiEmbeddingsStillUnsupported(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformGemini)

	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"gemini-2.5-pro","input":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "Embeddings API is not supported")
}

func TestGatewayRoutesGrokAllowsCLICompatibilityEntrypoints(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformGrok)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/v1/messages"},
		{http.MethodPost, "/v1/chat/completions"},
		{http.MethodPost, "/chat/completions"},
		{http.MethodGet, "/v1/responses"},
		{http.MethodGet, "/responses"},
		{http.MethodGet, "/backend-api/codex/responses"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"model":"grok"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "method=%s path=%s", tc.method, tc.path)
		require.NotContains(t, w.Body.String(), "not supported for Grok groups")
	}

	grokCountTokensCfg := &config.Config{
		RunMode: config.RunModeSimple,
		Gateway: config.GatewayConfig{MaxBodySize: 1024 * 1024},
	}
	grokBillingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, grokCountTokensCfg, nil)
	t.Cleanup(grokBillingCache.Stop)
	countTokensRouter := gin.New()
	RegisterGatewayRoutes(
		countTokensRouter,
		&handler.Handlers{
			Gateway:       &handler.GatewayHandler{},
			OpenAIGateway: handler.NewOpenAIGatewayHandler(nil, service.NewConcurrencyService(nil), grokBillingCache, nil, nil, nil, nil, nil, grokCountTokensCfg),
			AsyncImage:    handler.NewAsyncImageHandler(nil, nil),
		},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			groupID := int64(1)
			user := &service.User{ID: 1, Status: service.StatusActive, Balance: 100, Concurrency: 2}
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
				ID:      1,
				UserID:  user.ID,
				User:    user,
				GroupID: &groupID,
				Group:   &service.Group{ID: groupID, Platform: service.PlatformGrok, Status: service.StatusActive, Hydrated: true},
				Status:  service.StatusActive,
			})
			c.Set(string(servermiddleware.ContextKeyUser), servermiddleware.AuthSubject{UserID: user.ID, Concurrency: user.Concurrency})
			c.Next()
		}),
		nil, nil, nil, nil, nil,
		grokCountTokensCfg,
	)
	for _, path := range []string{"/v1/messages/count_tokens", "/messages/count_tokens"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"grok","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		countTokensRouter.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, "path=%s", path)
		var response struct {
			InputTokens int `json:"input_tokens"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response), "path=%s", path)
		require.Positive(t, response.InputTokens, "path=%s", path)
	}

	for _, path := range []string{
		"/v1/responses",
		"/responses",
		"/backend-api/codex/responses",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"grok","input":"hi"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should still reach Responses handler", path)
	}
}

// TestGatewayRoutesResponsesSubpathRejectsNonConformingSubpaths 端到端锁定不变式：
// /responses/*subpath 的子路径会被转发到上游同名端点之后，因此不合规的子路径必须
// 在入口就被拒绝，不得进入调度与转发流程。
func TestGatewayRoutesResponsesSubpathRejectsNonConformingSubpaths(t *testing.T) {
	router := newGatewayRoutesTestRouter()

	for _, path := range []string{
		"/v1/responses/../../x/y",
		"/v1/responses/..%2f..%2fx/y",
		"/v1/responses/%2e%2e/%2e%2e/x",
		"/responses/%2e%2e%2fx",
		"/backend-api/codex/responses/..%2f..%2fx",
		`/v1/responses/..\..\x`,
		"/v1/responses/%3fa=b",
		"/v1/responses/x%23frag",
		"/v1/responses/compact%2f..",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-5"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "path=%s must be rejected at the edge", path)
		require.Contains(t, w.Body.String(), "Unsupported responses subpath", "path=%s", path)
	}
}

func TestGatewayRoutesOpenAICountTokensPathIsRegistered(t *testing.T) {
	router := newGatewayRoutesTestRouter(service.PlatformOpenAI)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code)
}

func TestGatewayRoutesAnthropicPrefixAliases(t *testing.T) {
	t.Run("routes registered and dispatch DeepSeek group through OpenAIGateway", func(t *testing.T) {
		router := newGatewayRoutesTestRouter(service.PlatformDeepseek)
		registered := make(map[string]bool)
		for _, route := range router.Routes() {
			registered[route.Method+" "+route.Path] = true
		}
		for _, routeKey := range []string{
			"GET /anthropic/v1/models",
			"GET /anthropic/v1/models/:model",
			"POST /anthropic/v1/messages",
			"POST /anthropic/messages",
			"POST /anthropic/v1/messages/count_tokens",
			"POST /anthropic/messages/count_tokens",
			"POST /tools/search",
			"POST /tools/fetch",
		} {
			require.True(t, registered[routeKey], "%s should be registered", routeKey)
		}

		// Bare root aliases /tools/search & /tools/fetch dispatch to DeepSeekTools handlers (not 404).
		for _, tc := range []struct {
			path string
			body string
		}{
			{"/tools/search", `{}`},
			{"/tools/fetch", `{}`},
		} {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should reach OpenAIGateway DeepSeekTools", tc.path)
		}

		// Messages routes reach OpenAIGateway.Messages (not 404).
		for _, path := range []string{"/anthropic/v1/messages", "/anthropic/messages"} {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"deepseek-v4.1-flash","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should reach OpenAIGateway.Messages", path)
		}

		// Count tokens routes reach OpenAIGateway.CountTokens (not 404).
		for _, path := range []string{"/anthropic/v1/messages/count_tokens", "/anthropic/messages/count_tokens"} {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.NotEqual(t, http.StatusNotFound, w.Code, "path=%s should reach OpenAIGateway.CountTokens", path)
		}
	})

	t.Run("enforces api key auth and group model allowlist", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		authDeniedRouter := gin.New()
		RegisterGatewayRoutes(
			authDeniedRouter,
			&handler.Handlers{
				Gateway:       &handler.GatewayHandler{},
				OpenAIGateway: &handler.OpenAIGatewayHandler{},
				AsyncImage:    handler.NewAsyncImageHandler(nil, nil),
			},
			servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": gin.H{"type": "authentication_error", "message": "missing key"}})
			}),
			nil, nil, nil, nil, nil,
			&config.Config{Gateway: config.GatewayConfig{MaxBodySize: 1024 * 1024, TextMaxBodySize: 1024 * 1024}},
		)
		aliased := servermiddleware.GatewayPathAlias(authDeniedRouter)
		for _, tc := range []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/anthropic/v1/models"},
			{http.MethodGet, "/anthropic/v1/models/deepseek-flash"},
			{http.MethodPost, "/anthropic/v1/messages"},
			{http.MethodPost, "/anthropic/v1/v1/messages"},
			{http.MethodPost, "/anthropic/messages"},
			{http.MethodPost, "/anthropic/v1/messages/count_tokens"},
			{http.MethodPost, "/anthropic/messages/count_tokens"},
			{http.MethodPost, "/tools/search"},
			{http.MethodPost, "/tools/fetch"},
		} {
			var body io.Reader
			if tc.method == http.MethodPost {
				body = strings.NewReader(`{"model":"deepseek-v4.1-flash"}`)
			}
			req := httptest.NewRequest(tc.method, tc.path, body)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			aliased.ServeHTTP(w, req)
			require.Equal(t, http.StatusUnauthorized, w.Code, "%s %s must enforce auth", tc.method, tc.path)
		}

		allowlistRouter := newGatewayRoutesTestRouterWithGroup(allowlistGroup(service.PlatformDeepseek, true, "deepseek-v4.1-flash"))
		for _, path := range []string{"/anthropic/v1/messages", "/anthropic/messages", "/anthropic/v1/messages/count_tokens"} {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"forbidden-model","messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			allowlistRouter.ServeHTTP(w, req)
			require.Equal(t, http.StatusNotFound, w.Code, "path=%s must enforce group model allowlist", path)
			require.Contains(t, w.Body.String(), "not_found_error", "path=%s", path)
			require.Contains(t, w.Body.String(), "forbidden-model", "path=%s", path)
		}
	})
}

type routesBodyReadCounter struct {
	reader    io.Reader
	bytesRead atomic.Int64
}

func (r *routesBodyReadCounter) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.bytesRead.Add(int64(n))
	return n, err
}

func (r *routesBodyReadCounter) Close() error { return nil }

func TestGatewayRoutesCountTokensEarlyBodyLimit(t *testing.T) {
	largeCfg := &config.Config{
		Gateway: config.GatewayConfig{
			MaxBodySize:     64 << 20,
			TextMaxBodySize: 64 << 20,
		},
	}

	newAllowlistRouter := func(platform string, allowModel string) *gin.Engine {
		gin.SetMode(gin.TestMode)
		router := gin.New()
		group := allowlistGroup(platform, true, allowModel)
		RegisterGatewayRoutes(
			router,
			&handler.Handlers{
				Gateway:       &handler.GatewayHandler{},
				OpenAIGateway: &handler.OpenAIGatewayHandler{},
				AsyncImage:    handler.NewAsyncImageHandler(nil, nil),
			},
			servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
				groupID := group.ID
				c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
					ID:      1,
					UserID:  1,
					GroupID: &groupID,
					Group:   group,
					Status:  service.StatusActive,
				})
				c.Next()
			}),
			nil, nil, nil, nil, nil,
			largeCfg,
		)
		return router
	}

	t.Run("Grok count_tokens rejects >2MiB declared and chunked bodies before reading full payload", func(t *testing.T) {
		router := newAllowlistRouter(service.PlatformGrok, "grok-4")
		oversized := `{"model":"grok-4","messages":[{"role":"user","content":"` + strings.Repeat("G", (2<<20)+512) + `"}]}`

		for _, path := range []string{"/v1/messages/count_tokens", "/messages/count_tokens", "/anthropic/v1/messages/count_tokens"} {
			counter := &routesBodyReadCounter{reader: strings.NewReader(oversized)}
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Body = counter
			req.ContentLength = int64(len(oversized))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			require.Equal(t, http.StatusRequestEntityTooLarge, w.Code, "path=%s declared oversized Grok body must be rejected 413 early", path)
			require.Contains(t, w.Body.String(), `"type":"error"`, "path=%s", path)
			require.Zero(t, counter.bytesRead.Load(), "path=%s declared oversized Grok body must not be read by pre-read middleware", path)
		}

		// Chunked body (>3 MiB, ContentLength=-1): MaxBytesReader stops groupModelAllowlist/rejectConflictingFields at 2 MiB.
		chunkedPayload := `{"model":"grok-4","messages":[{"role":"user","content":"` + strings.Repeat("C", (3<<20)+1024) + `"}]}`
		chunkedCounter := &routesBodyReadCounter{reader: strings.NewReader(chunkedPayload)}
		req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)
		req.Body = chunkedCounter
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
		require.LessOrEqual(t, chunkedCounter.bytesRead.Load(), routeGrokCountTokensMaxBodySize+(64<<10),
			"chunked Grok body must stop reading right around the 2MiB cap, not buffer all 3MiB+")
	})

	t.Run("Anthropic and OpenAI count_tokens allow >2MiB up to 16MiB and reject >16MiB early", func(t *testing.T) {
		anthropicRouter := newAllowlistRouter(service.PlatformAnthropic, "claude-sonnet-4-5")
		// 3 MiB Anthropic count_tokens body passes the 16 MiB cap and reaches allowlist (rejected 404 for forbidden model, proving it was NOT blocked with 413).
		threeMiB := `{"model":"forbidden-model","messages":[{"role":"user","content":"` + strings.Repeat("A", 3<<20) + `"}]}`
		reqOK := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", strings.NewReader(threeMiB))
		reqOK.Header.Set("Content-Type", "application/json")
		wOK := httptest.NewRecorder()
		anthropicRouter.ServeHTTP(wOK, reqOK)
		require.Equal(t, http.StatusNotFound, wOK.Code, "3MiB Anthropic count_tokens must pass the 16MiB early limit")

		// >16 MiB declared Anthropic count_tokens rejected 413 with 0 bytes read.
		counterAnthropic := &routesBodyReadCounter{reader: strings.NewReader(`{}`)}
		reqBigAnthropic := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)
		reqBigAnthropic.Body = counterAnthropic
		reqBigAnthropic.ContentLength = routeCountTokensMaxBodySize + 1
		reqBigAnthropic.Header.Set("Content-Type", "application/json")
		wBigAnthropic := httptest.NewRecorder()
		anthropicRouter.ServeHTTP(wBigAnthropic, reqBigAnthropic)
		require.Equal(t, http.StatusRequestEntityTooLarge, wBigAnthropic.Code)
		require.Contains(t, wBigAnthropic.Body.String(), `"type":"error"`)
		require.Zero(t, counterAnthropic.bytesRead.Load())

		// >16 MiB declared OpenAI /v1/responses/input_tokens rejected 413 with OpenAI envelope and 0 bytes read.
		openaiRouter := newAllowlistRouter(service.PlatformOpenAI, "gpt-5.4")
		counterOpenAI := &routesBodyReadCounter{reader: strings.NewReader(`{}`)}
		reqBigOpenAI := httptest.NewRequest(http.MethodPost, "/v1/responses/input_tokens", nil)
		reqBigOpenAI.Body = counterOpenAI
		reqBigOpenAI.ContentLength = routeCountTokensMaxBodySize + 1
		reqBigOpenAI.Header.Set("Content-Type", "application/json")
		wBigOpenAI := httptest.NewRecorder()
		openaiRouter.ServeHTTP(wBigOpenAI, reqBigOpenAI)
		require.Equal(t, http.StatusRequestEntityTooLarge, wBigOpenAI.Code)
		require.NotContains(t, wBigOpenAI.Body.String(), `"type":"error"`)
		require.Contains(t, wBigOpenAI.Body.String(), `"invalid_request_error"`)
		require.Zero(t, counterOpenAI.bytesRead.Load())
	})

	t.Run("gzip-compressed payloads honor per-route decompressed limits (1MiB Grok allowed, 3MiB/32MiB Grok & 20MiB Anthropic/OpenAI rejected 413)", func(t *testing.T) {
		gzipBytes := func(t *testing.T, raw string) []byte {
			t.Helper()
			var buf bytes.Buffer
			gw := gzip.NewWriter(&buf)
			_, err := gw.Write([]byte(raw))
			require.NoError(t, err)
			require.NoError(t, gw.Close())
			return buf.Bytes()
		}

		// Build a full Grok count_tokens router with real GrokCountTokens handler + billing cache.
		grokCfg := &config.Config{
			RunMode: config.RunModeSimple,
			Gateway: config.GatewayConfig{MaxBodySize: 64 << 20, TextMaxBodySize: 64 << 20},
		}
		grokBilling := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, grokCfg, nil)
		t.Cleanup(grokBilling.Stop)
		grokRouter := gin.New()
		RegisterGatewayRoutes(
			grokRouter,
			&handler.Handlers{
				Gateway:       &handler.GatewayHandler{},
				OpenAIGateway: handler.NewOpenAIGatewayHandler(nil, service.NewConcurrencyService(nil), grokBilling, nil, nil, nil, nil, nil, grokCfg),
				AsyncImage:    handler.NewAsyncImageHandler(nil, nil),
			},
			servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
				groupID := int64(1)
				user := &service.User{ID: 1, Status: service.StatusActive, Balance: 100, Concurrency: 2}
				c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{
					ID:      1,
					UserID:  user.ID,
					User:    user,
					GroupID: &groupID,
					Group:   &service.Group{ID: groupID, Platform: service.PlatformGrok, Status: service.StatusActive, Hydrated: true},
					Status:  service.StatusActive,
				})
				c.Set(string(servermiddleware.ContextKeyUser), servermiddleware.AuthSubject{UserID: user.ID, Concurrency: user.Concurrency})
				c.Next()
			}),
			nil, nil, nil, nil, nil,
			grokCfg,
		)

		// 1. Legitimate 1 MiB gzip-compressed Grok count_tokens payload succeeds (200).
		oneMiBJSON := `{"model":"grok-4","messages":[{"role":"user","content":"` + strings.Repeat("a", 1<<20) + `"}]}`
		oneMiBGz := gzipBytes(t, oneMiBJSON)
		require.Less(t, len(oneMiBGz), 64<<10, "sanity check: 1MiB compresses tiny")
		req1 := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewReader(oneMiBGz))
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set("Content-Encoding", "gzip")
		w1 := httptest.NewRecorder()
		grokRouter.ServeHTTP(w1, req1)
		require.Equal(t, http.StatusOK, w1.Code, "1MiB gzip Grok count_tokens must be allowed")
		require.Contains(t, w1.Body.String(), `"input_tokens"`)

		// 2. 3 MiB and 32 MiB gzip bombs (small wire size, > 2 MiB decompressed) rejected 413 on Grok both without and with allowlist.
		for _, size := range []int{3 << 20, 32 << 20} {
			bombJSON := `{"model":"grok-4","messages":[{"role":"user","content":"` + strings.Repeat("Z", size) + `"}]}`
			bombGz := gzipBytes(t, bombJSON)
			require.Less(t, len(bombGz), 256<<10, "gzip bomb must fit well under compressed 2MiB cap")

			reqNoAllow := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewReader(bombGz))
			reqNoAllow.Header.Set("Content-Type", "application/json")
			reqNoAllow.Header.Set("Content-Encoding", "gzip")
			wNoAllow := httptest.NewRecorder()
			grokRouter.ServeHTTP(wNoAllow, reqNoAllow)
			require.Equal(t, http.StatusRequestEntityTooLarge, wNoAllow.Code, "size=%d gzip bomb must be rejected 413 before handler", size)
			require.Contains(t, wNoAllow.Body.String(), `"type":"error"`)

			allowRouter := newAllowlistRouter(service.PlatformGrok, "grok-4")
			reqAllow := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewReader(bombGz))
			reqAllow.Header.Set("Content-Type", "application/json")
			reqAllow.Header.Set("Content-Encoding", "gzip")
			wAllow := httptest.NewRecorder()
			allowRouter.ServeHTTP(wAllow, reqAllow)
			require.Equal(t, http.StatusRequestEntityTooLarge, wAllow.Code, "size=%d gzip bomb must be rejected 413 in groupModelAllowlist", size)
		}

		// 3. 3 MiB gzip on Anthropic passes 16 MiB limit (reaches allowlist 404), while 20 MiB gzip bomb is rejected 413 on Anthropic & OpenAI.
		anthropicRouter := newAllowlistRouter(service.PlatformAnthropic, "claude-sonnet-4-5")
		threeMiBGz := gzipBytes(t, `{"model":"forbidden-model","messages":[{"role":"user","content":"`+strings.Repeat("A", 3<<20)+`"}]}`)
		req3 := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewReader(threeMiBGz))
		req3.Header.Set("Content-Type", "application/json")
		req3.Header.Set("Content-Encoding", "gzip")
		w3 := httptest.NewRecorder()
		anthropicRouter.ServeHTTP(w3, req3)
		require.Equal(t, http.StatusNotFound, w3.Code, "3MiB gzip Anthropic count_tokens must pass 16MiB decompressed limit")

		twentyMiBGz := gzipBytes(t, `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"`+strings.Repeat("B", 20<<20)+`"}]}`)
		req20A := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewReader(twentyMiBGz))
		req20A.Header.Set("Content-Type", "application/json")
		req20A.Header.Set("Content-Encoding", "gzip")
		w20A := httptest.NewRecorder()
		anthropicRouter.ServeHTTP(w20A, req20A)
		require.Equal(t, http.StatusRequestEntityTooLarge, w20A.Code, "20MiB gzip Anthropic count_tokens must be rejected 413")

		openaiRouter := newAllowlistRouter(service.PlatformOpenAI, "gpt-5.4")
		req20O := httptest.NewRequest(http.MethodPost, "/v1/responses/input_tokens", bytes.NewReader(twentyMiBGz))
		req20O.Header.Set("Content-Type", "application/json")
		req20O.Header.Set("Content-Encoding", "gzip")
		w20O := httptest.NewRecorder()
		openaiRouter.ServeHTTP(w20O, req20O)
		require.Equal(t, http.StatusRequestEntityTooLarge, w20O.Code, "20MiB gzip OpenAI input_tokens must be rejected 413")
	})
}
