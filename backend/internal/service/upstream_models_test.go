package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type upstreamModelMetadataRepoStub struct {
	AccountRepository
	accountID int64
	updates   map[string]any
	err       error
}

func headerValuesEqualFold(header http.Header, name string) []string {
	for key, values := range header {
		if strings.EqualFold(key, name) {
			return values
		}
	}
	return nil
}

func (r *upstreamModelMetadataRepoStub) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.accountID = id
	r.updates = updates
	return r.err
}

func upstreamModelSyncTestConfig() *config.Config {
	return &config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{Enabled: false},
		},
	}
}

func grokOAuthModelSyncTestAccount(baseURL string) *Account {
	credentials := map[string]any{
		"access_token":  "oauth-access-token",
		"refresh_token": "oauth-refresh-token",
		"expires_at":    time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		"sub":           "grok-user-id",
		"email":         "grok-user@example.com",
	}
	if strings.TrimSpace(baseURL) != "" {
		credentials["base_url"] = baseURL
	}
	return &Account{
		ID:          10,
		Platform:    PlatformGrok,
		Type:        AccountTypeOAuth,
		Credentials: credentials,
	}
}

func TestBuildV1ModelsURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		base string
		want string
	}{
		{name: "origin", base: "https://x", want: "https://x/v1/models"},
		{name: "origin trailing slash", base: "https://x/", want: "https://x/v1/models"},
		{name: "version suffix", base: "https://x/v1", want: "https://x/v1/models"},
		{name: "version suffix trailing slash", base: "https://x/v1/", want: "https://x/v1/models"},
		{name: "versioned prefix", base: "https://x/api/openai/v1", want: "https://x/api/openai/v1/models"},
		{name: "plain prefix", base: "https://x/prefix", want: "https://x/prefix/v1/models"},
		{name: "already complete", base: "https://x/v1/models", want: "https://x/v1/models"},
		{name: "antigravity prefix", base: "https://gateway.example.com/antigravity/", want: "https://gateway.example.com/antigravity/v1/models"},
		{name: "query preserved", base: "https://x/v1?tenant=a", want: "https://x/v1/models?tenant=a"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tt.want, buildV1ModelsURL(tt.base))
		})
	}
}

func TestBuildOpenAIModelsURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		base string
		want string
	}{
		{
			name: "zhipu v4 coding base url",
			base: "https://open.bigmodel.cn/api/coding/paas/v4",
			want: "https://open.bigmodel.cn/api/coding/paas/v4/models",
		},
		{
			name: "openai v1 base url",
			base: "https://api.openai.com/v1",
			want: "https://api.openai.com/v1/models",
		},
		{
			name: "models url unchanged",
			base: "https://api.openai.com/v1/models",
			want: "https://api.openai.com/v1/models",
		},
		{
			name: "host fallback uses v1",
			base: "https://api.openai.com",
			want: "https://api.openai.com/v1/models",
		},
		{
			name: "trailing slash on v4",
			base: "https://open.bigmodel.cn/api/coding/paas/v4/",
			want: "https://open.bigmodel.cn/api/coding/paas/v4/models",
		},
		{
			name: "v2 base url",
			base: "https://gateway.example.com/openai/v2",
			want: "https://gateway.example.com/openai/v2/models",
		},
		{
			name: "v3 base url",
			base: "https://gateway.example.com/openai/v3",
			want: "https://gateway.example.com/openai/v3/models",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tt.want, buildOpenAIModelsURL(tt.base))
		})
	}
}

func TestBuildGeminiModelsURL(t *testing.T) {
	t.Parallel()

	require.Equal(t, "https://generativelanguage.googleapis.com/v1beta/models", buildGeminiModelsURL("https://generativelanguage.googleapis.com"))
	require.Equal(t, "https://generativelanguage.googleapis.com/v1beta/models", buildGeminiModelsURL("https://generativelanguage.googleapis.com/v1beta"))
	require.Equal(t, "https://generativelanguage.googleapis.com/v1beta/models", buildGeminiModelsURL("https://generativelanguage.googleapis.com/v1beta/models"))
}

func TestExtractUpstreamModelIDs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "openai and anthropic data array",
			body: `{"data":[{"id":"claude-sonnet-4-5"},{"id":"gpt-5"},{"id":"gpt-5"},{"id":""}]}`,
			want: []string{"claude-sonnet-4-5", "gpt-5"},
		},
		{
			name: "gemini models array strips prefix",
			body: `{"models":[{"name":"models/gemini-2.5-pro"},{"name":"gemini-2.5-flash"}]}`,
			want: []string{"gemini-2.5-flash", "gemini-2.5-pro"},
		},
		{
			name: "top level array",
			body: `[{"id":"z-model"},{"name":"models/a-model"}]`,
			want: []string{"a-model", "z-model"},
		},
		{
			name: "standard id wins over provider-specific model field",
			body: `{"data":[{"id":"canonical-id","model":"display-model"}]}`,
			want: []string{"canonical-id"},
		},
		{
			name: "codex manifest uses slug",
			body: `{"models":[{"slug":"gpt-5.6-sol"},{"slug":"gpt-5.5-codex"}]}`,
			want: []string{"gpt-5.5-codex", "gpt-5.6-sol"},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := extractUpstreamModelIDs([]byte(tt.body))
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestBuildUpstreamModelsRequestSupportsOpenAIOAuth(t *testing.T) {
	svc := &AccountTestService{cfg: upstreamModelSyncTestConfig()}
	account := &Account{
		ID:       11,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token":       "openai-oauth-token",
			"chatgpt_account_id": "chatgpt-account",
		},
	}

	req, err := svc.buildUpstreamModelsRequest(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, chatgptCodexModelsURL, req.URL.Scheme+"://"+req.URL.Host+req.URL.Path)
	require.NotEmpty(t, req.URL.Query().Get("client_version"))
	require.Equal(t, "Bearer openai-oauth-token", req.Header.Get("Authorization"))
	require.Equal(t, "chatgpt-account", req.Header.Get("chatgpt-account-id"))
	require.NotEmpty(t, req.Header.Get("Originator"))
	require.NotEmpty(t, req.Header.Get("User-Agent"))
	require.NotEmpty(t, req.Header.Get("Version"))
}

func TestFetchUpstreamSupportedModelsParsesOpenAIOAuthManifest(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"models":[{"slug":"gpt-5.6-sol"},{"slug":"gpt-5.5-codex"}]}`)),
	}}
	svc := &AccountTestService{
		httpUpstream: upstream,
		cfg:          upstreamModelSyncTestConfig(),
	}

	models, err := svc.FetchUpstreamSupportedModels(context.Background(), &Account{
		ID:       12,
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "openai-oauth-token",
		},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-5.5-codex", "gpt-5.6-sol"}, models)
	require.Equal(t, "Bearer openai-oauth-token", upstream.lastReq.Header.Get("Authorization"))
}

func TestExtractGrokUpstreamModelIDs(t *testing.T) {
	t.Parallel()

	models, err := extractGrokUpstreamModelIDs([]byte(`{"data":[{"id":"display-id","model":"grok-4.5"},{"modelId":"grok-build-0.1"},{"model_id":"grok-composer-2.5-fast"},{"name":"Grok Meta Display Name","_meta":{"model":"grok-meta"}},{"name":"grok-name"},{"id":"grok-safe","_meta":"not-an-object"}]}`))
	require.NoError(t, err)
	require.Equal(t, []string{"grok-4.5", "grok-build-0.1", "grok-composer-2.5-fast", "grok-meta", "grok-name", "grok-safe"}, models)
}

func TestBuildUpstreamModelsRequestsForAPIKeyAccounts(t *testing.T) {
	t.Parallel()

	svc := &AccountTestService{cfg: upstreamModelSyncTestConfig()}
	ctx := context.Background()

	anthropicReq, err := svc.buildAnthropicUpstreamModelsRequest(ctx, &Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "anthropic-key",
			"base_url": "https://anthropic.example.com/v1",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "https://anthropic.example.com/v1/models", anthropicReq.URL.String())
	require.Equal(t, "anthropic-key", anthropicReq.Header.Get("x-api-key"))
	require.Equal(t, "2023-06-01", anthropicReq.Header.Get("anthropic-version"))

	anthropicBearerReq, err := svc.buildAnthropicUpstreamModelsRequest(ctx, &Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "ollama-key",
			"base_url": "https://ollama.com",
		},
		Extra: map[string]any{
			"anthropic_apikey_auth_scheme": AnthropicAPIKeyAuthSchemeAuthorizationBearer,
		},
	})
	require.NoError(t, err)
	require.Equal(t, "https://ollama.com/v1/models", anthropicBearerReq.URL.String())
	require.Equal(t, "Bearer ollama-key", anthropicBearerReq.Header.Get("Authorization"))
	require.Empty(t, anthropicBearerReq.Header.Get("x-api-key"))
	require.Equal(t, "2023-06-01", anthropicBearerReq.Header.Get("anthropic-version"))

	openAIReq, err := svc.buildOpenAIUpstreamModelsRequest(ctx, &Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "openai-key",
			"base_url": "https://openai.example.com",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "https://openai.example.com/v1/models", openAIReq.URL.String())
	require.Equal(t, "Bearer openai-key", openAIReq.Header.Get("Authorization"))

	grokReq, err := svc.buildUpstreamModelsRequest(ctx, &Account{
		Platform: PlatformGrok,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "xai-key",
			"base_url": "https://xai.example.com/v1",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "https://xai.example.com/v1/models", grokReq.URL.String())
	require.Equal(t, "Bearer xai-key", grokReq.Header.Get("Authorization"))

	geminiProtocolReq, err := svc.buildUpstreamModelsRequest(ctx, &Account{
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":      "gemini-key",
			"base_url":     "https://custom-relay.example.com",
			"api_protocol": APIProtocolResponses,
		},
	})
	require.NoError(t, err)
	require.Equal(t, "https://custom-relay.example.com/v1/models", geminiProtocolReq.URL.String())
	require.Equal(t, "Bearer gemini-key", geminiProtocolReq.Header.Get("Authorization"))
	require.Empty(t, geminiProtocolReq.Header.Get("x-goog-api-key"))

	geminiCustomNoProtocolReq, err := svc.buildUpstreamModelsRequest(ctx, &Account{
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "gemini-key",
			"base_url": "https://custom-relay.example.com/v1",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "https://custom-relay.example.com/v1/models", geminiCustomNoProtocolReq.URL.String())
	require.Equal(t, "Bearer gemini-key", geminiCustomNoProtocolReq.Header.Get("Authorization"))
	require.Empty(t, geminiCustomNoProtocolReq.Header.Get("x-goog-api-key"))

	geminiReq, err := svc.buildGeminiUpstreamModelsRequest(ctx, &Account{
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "gemini-key",
			"base_url": "https://generativelanguage.googleapis.com/v1beta",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "https://generativelanguage.googleapis.com/v1beta/models", geminiReq.URL.String())
	require.Equal(t, "gemini-key", geminiReq.Header.Get("x-goog-api-key"))

	antigravityReq, err := svc.buildAntigravityAPIKeyModelsRequest(ctx, &Account{
		Platform: PlatformAntigravity,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "antigravity-key",
			"base_url": "https://gateway.example.com/antigravity",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "https://gateway.example.com/antigravity/v1/models", antigravityReq.URL.String())
	require.Equal(t, "antigravity-key", antigravityReq.Header.Get("x-api-key"))
}

func TestBuildUpstreamModelsRequestSupportsGrokOAuth(t *testing.T) {
	t.Parallel()

	svc := &AccountTestService{
		cfg:               upstreamModelSyncTestConfig(),
		grokTokenProvider: NewGrokTokenProvider(nil, nil),
	}
	req, err := svc.buildUpstreamModelsRequest(context.Background(), grokOAuthModelSyncTestAccount(""))
	require.NoError(t, err)
	require.Equal(t, "https://cli-chat-proxy.grok.com/v1/models", req.URL.String())
	require.Equal(t, "Bearer oauth-access-token", req.Header.Get("Authorization"))
	require.Equal(t, grokCLIVersion, req.Header.Get("X-Grok-Client-Version"))
	require.Equal(t, "interactive", req.Header.Get("X-Grok-Client-Mode"))
	require.Equal(t, defaultGrokUpstreamUserAgent(), req.Header.Get("User-Agent"))
	require.Equal(t, "grok-user-id", req.Header.Get("X-UserID"))
	require.Equal(t, "grok-user@example.com", req.Header.Get("X-Email"))
	require.NotContains(t, req.Header.Get("Authorization"), "oauth-refresh-token")
}

func TestBuildUpstreamModelsRequestGrokOAuthRequiresTokenProvider(t *testing.T) {
	t.Parallel()

	svc := &AccountTestService{cfg: upstreamModelSyncTestConfig()}
	_, err := svc.buildUpstreamModelsRequest(context.Background(), grokOAuthModelSyncTestAccount(""))
	require.Error(t, err)

	var syncErr *UpstreamModelSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, UpstreamModelSyncErrorConfiguration, syncErr.Kind)
	require.Contains(t, syncErr.SafeMessage(), "token provider")
}

func TestBuildAntigravityAPIKeyModelsRequestRejectsOfficialCloudCodeBase(t *testing.T) {
	t.Parallel()

	svc := &AccountTestService{cfg: upstreamModelSyncTestConfig()}
	_, err := svc.buildAntigravityAPIKeyModelsRequest(context.Background(), &Account{
		Platform: PlatformAntigravity,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "antigravity-key",
			"base_url": "https://cloudcode-pa.googleapis.com",
		},
	})
	require.Error(t, err)

	var syncErr *UpstreamModelSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, UpstreamModelSyncErrorUnsupported, syncErr.Kind)
	require.Contains(t, syncErr.SafeMessage(), "compatible gateway")
}

func TestBuildAnthropicUpstreamModelsRequestRejectsBedrock(t *testing.T) {
	t.Parallel()

	svc := &AccountTestService{cfg: upstreamModelSyncTestConfig()}
	_, err := svc.buildAnthropicUpstreamModelsRequest(context.Background(), &Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeBedrock,
	})
	require.Error(t, err)

	var syncErr *UpstreamModelSyncError
	require.True(t, errors.As(err, &syncErr))
	require.Equal(t, UpstreamModelSyncErrorUnsupported, syncErr.Kind)
}

func TestFetchUpstreamSupportedModelsParsesOpenAIResponse(t *testing.T) {
	t.Parallel()

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"gpt-5"},{"id":"gpt-5"},{"name":"o3"}]}`)),
	}}
	svc := &AccountTestService{
		httpUpstream: upstream,
		cfg:          upstreamModelSyncTestConfig(),
	}

	models, err := svc.FetchUpstreamSupportedModels(context.Background(), &Account{
		ID:       7,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "openai-key",
			"base_url": "https://openai.example.com/v1",
		},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-5", "o3"}, models)
	require.Equal(t, "https://openai.example.com/v1/models", upstream.lastReq.URL.String())
	require.Equal(t, "Bearer openai-key", upstream.lastReq.Header.Get("Authorization"))
}

// Scenario: ID-only 模型列表从 Models.dev 补齐能力。
func TestSyncUpstreamModelCatalogEnrichesOpenCodeIDOnlyListAndPersistsSnapshot(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"object":"list","data":[{"id":"x-preview-f-free","object":"model"}]}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"opencode": {
					"id": "opencode",
					"name": "OpenCode Zen",
					"api": "https://opencode.ai/zen/v1",
					"models": {
						"x-preview-f-free": {
							"id": "x-preview-f-free",
							"name": "Ox Alpha Free (Unlimited)",
							"description": "Stealth reasoning model for coding, agentic tasks, and tool use",
							"reasoning": true,
							"reasoning_options": [{"type":"effort","values":["low","high","max"]}],
							"modalities": {"input":["text","image","video","pdf"],"output":["text"]},
							"limit": {"context":1000000,"output":131072}
						}
					}
				}
			}`)),
		},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{
		accountRepo:  repo,
		httpUpstream: upstream,
		cfg:          upstreamModelSyncTestConfig(),
	}
	account := &Account{
		ID:       91,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":                 "opencode-key",
			"base_url":                "https://opencode.ai/zen/v1",
			"header_override_enabled": true,
			"header_overrides": map[string]any{
				"X-Custom-Account-Header": "account-secret",
			},
		},
	}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, []string{"x-preview-f-free"}, catalog.Models)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "https://opencode.ai/zen/v1/models", upstream.requests[0].URL.String())
	require.Equal(t, []string{"account-secret"}, headerValuesEqualFold(upstream.requests[0].Header, "X-Custom-Account-Header"))
	require.Equal(t, modelsDevRegistryURL, upstream.requests[1].URL.String())
	require.Empty(t, upstream.requests[1].Header.Get("Authorization"))
	require.Empty(t, upstream.requests[1].Header.Get("x-api-key"))
	require.Empty(t, headerValuesEqualFold(upstream.requests[1].Header, "X-Custom-Account-Header"))

	metadata := catalog.Metadata["x-preview-f-free"]
	require.Equal(t, "Ox Alpha Free (Unlimited)", metadata.DisplayName)
	require.NotNil(t, metadata.Reasoning)
	require.True(t, *metadata.Reasoning)
	require.Equal(t, []string{"low", "high", "max"}, metadata.SupportedReasoningLevels)
	require.Equal(t, []string{"text", "image", "video"}, metadata.InputModalities)
	require.Equal(t, int64(1_000_000), metadata.ContextWindow)
	require.Equal(t, int64(131_072), metadata.MaxOutputTokens)
	require.Equal(t, int64(91), repo.accountID)

	rawSnapshot, ok := repo.updates[UpstreamModelMetadataExtraKey]
	require.True(t, ok)
	encoded, err := json.Marshal(rawSnapshot)
	require.NoError(t, err)
	var snapshot UpstreamModelMetadataSnapshot
	require.NoError(t, json.Unmarshal(encoded, &snapshot))
	require.Equal(t, "models.dev", snapshot.Source)
	require.Equal(t, metadata, snapshot.Models["x-preview-f-free"])
}

// Scenario: 不提供 /models 的兼容上游使用管理员已配置模型继续同步能力。
func TestSyncUpstreamModelCatalogUsesConfiguredModelsWhenListEndpointUnsupported(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"not found"}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"configured-provider": {
					"id": "configured-provider",
					"name": "Configured Provider",
					"api": "https://provider.example/v1",
					"models": {
						"glm-5.3": {
							"id": "glm-5.3",
							"name": "GLM-5.3",
							"reasoning": true,
							"reasoning_options": [{"type":"effort","values":["low","medium","high"]}],
							"modalities": {"input":["text"],"output":["text"]},
							"limit": {"context":1000000,"output":131072}
						}
					}
				}
			}`)),
		},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
	account := &Account{
		ID: 97, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "key",
			"base_url": "https://provider.example/v1",
			"model_mapping": map[string]any{
				"public-glm": "glm-5.3",
				"duplicate":  "glm-5.3",
				"wildcard":   "glm-*",
				"empty":      "",
			},
		},
	}

	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{
		"old-live-model": {ID: "old-live-model", ContextWindow: 256000},
	}})
	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
	require.NoError(t, err)
	require.Contains(t, account.GetUpstreamModelMetadataSnapshot().Models, "old-live-model", "an unavailable model-list endpoint is not evidence of removal")
	require.Equal(t, []string{"glm-5.3"}, catalog.Models)
	require.Empty(t, catalog.Warnings)
	require.Len(t, upstream.requests, 2)
	require.Equal(t, "https://provider.example/v1/models", upstream.requests[0].URL.String())
	require.Equal(t, modelsDevRegistryURL, upstream.requests[1].URL.String())
	metadata := catalog.Metadata["glm-5.3"]
	require.Equal(t, []string{"low", "medium", "high"}, metadata.SupportedReasoningLevels)
	require.Equal(t, []string{"text"}, metadata.InputModalities)
	require.Equal(t, int64(1_000_000), metadata.ContextWindow)
	require.NotNil(t, repo.updates)
}

func TestSyncUpstreamModelCatalogDoesNotUseConfiguredModelsForRealUpstreamFailures(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
	}{
		{name: "unauthorized", statusCode: http.StatusUnauthorized},
		{name: "rate limited", statusCode: http.StatusTooManyRequests},
		{name: "server error", statusCode: http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: tt.statusCode,
				Body:       io.NopCloser(strings.NewReader(`{"error":"failed"}`)),
			}}
			svc := &AccountTestService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

			_, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
				ID: 98, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
				Credentials: map[string]any{
					"api_key":       "key",
					"base_url":      "https://provider.example/v1",
					"model_mapping": map[string]any{"public-glm": "glm-5.3"},
				},
			})
			require.Error(t, err)
			require.Len(t, upstream.requests, 1)
			require.Equal(t, tt.statusCode, upstreamModelSyncStatusCode(err))
		})
	}
}

func TestSyncUpstreamModelCatalogRequiresConfiguredModelsForUnsupportedListEndpoint(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusMethodNotAllowed,
		Body:       io.NopCloser(strings.NewReader(`{"error":"method not allowed"}`)),
	}}
	svc := &AccountTestService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	_, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 99, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "key", "base_url": "https://provider.example/v1"},
	})
	require.Error(t, err)
	require.Equal(t, http.StatusMethodNotAllowed, upstreamModelSyncStatusCode(err))
	require.Len(t, upstream.requests, 1)
}

// Scenario: 完整上游模型清单优先保存能力。
func TestSyncUpstreamModelCatalogPrefersDirectUpstreamMetadata(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"models":[{
			"slug":"custom-thinking-model",
			"display_name":"Upstream Display",
			"description":"Upstream description",
			"default_reasoning_level":"high",
			"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},{"effort":"ultra"}],
			"input_modalities":["text","image"],
			"context_window":256000
		}]}`)),
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 92, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "key", "base_url": "https://provider.example/v1"},
	})
	require.NoError(t, err)
	require.Len(t, upstream.requests, 1, "complete upstream metadata must not be replaced by a registry fetch")
	metadata := catalog.Metadata["custom-thinking-model"]
	require.Equal(t, "Upstream Display", metadata.DisplayName)
	require.Equal(t, "high", metadata.DefaultReasoningLevel)
	require.Equal(t, []string{"low", "high", "ultra"}, metadata.SupportedReasoningLevels)
	require.Equal(t, []string{"text", "image"}, metadata.InputModalities)
	require.Equal(t, int64(256_000), metadata.ContextWindow)
}

// Scenario: 上游 /models 增删型号后，正式同步用最新清单替换能力快照。
func TestSyncUpstreamModelCatalogReplacesSnapshotWhenUpstreamModelsChange(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"data":[
				{"id":"old-model","reasoning":false,"input_modalities":["text"],"context_window":128000},
				{"id":"kept-model","reasoning":false,"input_modalities":["text"],"context_window":128000}
			]}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"data":[
				{"id":"kept-model","reasoning":false,"input_modalities":["text"],"context_window":128000},
				{"id":"new-model","reasoning":false,"input_modalities":["text"],"context_window":256000}
			]}`)),
		},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
	account := &Account{
		ID: 101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "key",
			"base_url": "https://provider.example/v1",
		},
	}

	first, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, []string{"kept-model", "old-model"}, first.Models)

	second, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, []string{"kept-model", "new-model"}, second.Models)
	require.NotContains(t, second.Metadata, "old-model")
	require.Contains(t, second.Metadata, "new-model")

	encoded, err := json.Marshal(repo.updates[UpstreamModelMetadataExtraKey])
	require.NoError(t, err)
	var snapshot UpstreamModelMetadataSnapshot
	require.NoError(t, json.Unmarshal(encoded, &snapshot))
	require.NotContains(t, snapshot.Models, "old-model")
	require.Contains(t, snapshot.Models, "new-model")
}

// Scenario: 上游明确声明无推理能力时保存 false。
func TestSyncUpstreamModelCatalogPersistsExplicitNonReasoningCapability(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"models":[{
			"id":"company-coding-model",
			"display_name":"Company Coding Model",
			"reasoning":false,
			"input_modalities":["text"],
			"context_window":64000
		}]}`)),
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 94, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "key", "base_url": "https://provider.example/v1"},
	})
	require.NoError(t, err)
	require.Len(t, upstream.requests, 1)
	metadata := catalog.Metadata["company-coding-model"]
	require.NotNil(t, metadata.Reasoning)
	require.False(t, *metadata.Reasoning)
	require.Empty(t, metadata.SupportedReasoningLevels)
	require.Equal(t, []string{"text"}, metadata.InputModalities)
	require.Equal(t, int64(64_000), metadata.ContextWindow)
	require.NotNil(t, repo.updates)
}

func TestSyncUpstreamModelCatalogClassifiesSnapshotPersistenceFailureAsInternal(t *testing.T) {
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"models":[{
			"id":"company-coding-model",
			"reasoning":false,
			"input_modalities":["text"],
			"context_window":64000
		}]}`)),
	}}
	repo := &upstreamModelMetadataRepoStub{err: errors.New("database unavailable")}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	_, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 95, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "key", "base_url": "https://provider.example/v1"},
	})
	require.Error(t, err)
	var syncErr *UpstreamModelSyncError
	require.ErrorAs(t, err, &syncErr)
	require.Equal(t, UpstreamModelSyncErrorInternal, syncErr.Kind)
}

// Scenario: 元数据源失败时保留已有快照。
func TestSyncUpstreamModelCatalogDoesNotOverwriteSnapshotWhenRegistryFails(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"x-preview-f-free"}]}`))},
		{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(`{"error":"unavailable"}`))},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 93, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "key", "base_url": "https://opencode.ai/zen/v1"},
		Extra: map[string]any{UpstreamModelMetadataExtraKey: map[string]any{
			"source": "models.dev", "models": map[string]any{"x-preview-f-free": map[string]any{"reasoning": true}},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"x-preview-f-free"}, catalog.Models)
	require.Empty(t, catalog.Metadata)
	require.Equal(t, []UpstreamModelSyncWarning{{
		Code:    UpstreamModelMetadataIncompleteCode,
		Message: "Model IDs were synced, but capability metadata is incomplete.",
	}}, catalog.Warnings)
	require.Nil(t, repo.updates, "a failed metadata enrichment must not erase a previously saved snapshot")
}

func TestSyncUpstreamModelCatalogDoesNotPersistPartialMetadataWhenRegistryFails(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"models":[{
			"id":"partially-described-model",
			"display_name":"Partial Model"
		}]}`))},
		{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(`{"error":"unavailable"}`))},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 96, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "key", "base_url": "https://provider.example/v1"},
		Extra: map[string]any{UpstreamModelMetadataExtraKey: map[string]any{
			"source": "upstream", "models": map[string]any{"partially-described-model": map[string]any{
				"reasoning": true, "supported_reasoning_levels": []any{"low", "high"},
			}},
		}},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"partially-described-model"}, catalog.Models)
	require.Equal(t, "Partial Model", catalog.Metadata["partially-described-model"].DisplayName)
	require.Equal(t, UpstreamModelMetadataIncompleteCode, catalog.Warnings[0].Code)
	require.Nil(t, repo.updates, "partial metadata must not replace a more complete persisted snapshot")
}

// Scenario: 图片专用模型缺少 context 时，不阻止 agent 模型能力落库，也不误报整批失败。
func TestSyncUpstreamModelCatalogIgnoresDedicatedMediaModelsForCompleteness(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"object":"list","data":[
				{"id":"gpt-6-astra","object":"model"},
				{"id":"gpt-image-2","object":"model"}
			]}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"openai": {
					"id": "openai",
					"models": {
						"gpt-6-astra": {
							"id": "gpt-6-astra",
							"name": "GPT-6 Astra",
							"reasoning": true,
							"reasoning_options": [{"type":"effort","values":["low","medium","high","xhigh","max"]}],
							"modalities": {"input":["text","image"],"output":["text"]},
							"limit": {"context":1050000,"output":128000}
						},
						"gpt-image-2": {
							"id": "gpt-image-2",
							"name": "gpt-image-2",
							"reasoning": false,
							"modalities": {"input":["text","image"],"output":["image"]},
							"limit": {"context":0,"output":0}
						}
					}
				}
			}`)),
		},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 113, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "sk-test",
			"base_url": "https://api.openai.com/v1",
			"model_mapping": map[string]any{
				"gpt-6-astra": "gpt-6-astra",
				"gpt-image-2": "gpt-image-2",
			},
		},
	})
	require.NoError(t, err)
	require.Empty(t, catalog.Warnings, "media generators must not keep agent capability sync in a failed state")
	require.NotNil(t, repo.updates)

	encoded, err := json.Marshal(repo.updates[UpstreamModelMetadataExtraKey])
	require.NoError(t, err)
	var snapshot UpstreamModelMetadataSnapshot
	require.NoError(t, json.Unmarshal(encoded, &snapshot))
	require.Contains(t, snapshot.Models, "gpt-6-astra")
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, snapshot.Models["gpt-6-astra"].SupportedReasoningLevels)
	require.NotContains(t, snapshot.Models, "gpt-image-2")
	require.True(t, upstreamModelMetadataIsComplete(catalog.Metadata["gpt-image-2"]))
	require.Equal(t, int64(16384), catalog.Metadata["gpt-image-2"].ContextWindow)
	require.Equal(t, int64(16384), catalog.Metadata["gpt-image-2"].MaxOutputTokens)
}

func TestFetchUpstreamSupportedModelsUsesConfiguredBodyLimit(t *testing.T) {
	t.Parallel()

	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"gpt-5"}]}`)),
	}}
	cfg := upstreamModelSyncTestConfig()
	cfg.Gateway.ModelsListReadMaxBytes = 8
	svc := &AccountTestService{httpUpstream: upstream, cfg: cfg}

	_, err := svc.FetchUpstreamSupportedModels(context.Background(), &Account{
		ID:       7,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "openai-key",
			"base_url": "https://openai.example.com/v1",
		},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "response exceeds 8 bytes")
}

func TestMatchModelsDevProviderFallsBackToOpenAIProviderWithoutAPIField(t *testing.T) {
	t.Parallel()

	registry := map[string]modelsDevProvider{
		"openai": {
			ID:   "openai",
			Name: "OpenAI",
			// Official models.dev entry currently omits `api`.
			Models: map[string]modelsDevModel{
				"gpt-6-astra": {ID: "gpt-6-astra", Name: "GPT-6 Astra"},
			},
		},
		"opencode": {
			ID:  "opencode",
			API: "https://opencode.ai/zen/v1",
			Models: map[string]modelsDevModel{
				"x-preview-f-free": {ID: "x-preview-f-free", Name: "Ox"},
			},
		},
	}

	for _, baseURL := range []string{
		"https://api.openai.com",
		"https://api.openai.com/v1",
		"https://chatgpt.com/backend-api/codex",
	} {
		provider, ok := matchModelsDevProvider(registry, baseURL)
		require.True(t, ok, baseURL)
		require.Equal(t, "openai", provider.ID, baseURL)
		require.Contains(t, provider.Models, "gpt-6-astra", baseURL)
	}

	_, ok := matchModelsDevProvider(registry, "https://compatible.example/v1")
	require.False(t, ok, "custom hosts must not inherit the official OpenAI provider by name")

	provider, ok := matchModelsDevProvider(registry, "https://opencode.ai/zen/v1")
	require.True(t, ok)
	require.Equal(t, "opencode", provider.ID)
}

// Scenario: 官方 OpenAI ID-only /models + 无 api 字段的 models.dev openai 条目仍能补齐并落库。
func TestSyncUpstreamModelCatalogEnrichesOfficialOpenAIHostWithoutRegistryAPIField(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"object":"list","data":[
				{"id":"gpt-6-astra","object":"model"},
				{"id":"gpt-5.6-sol","object":"model"}
			]}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"openai": {
					"id": "openai",
					"name": "OpenAI",
					"models": {
						"gpt-6-astra": {
							"id": "gpt-6-astra",
							"name": "GPT-6 Astra",
							"description": "OpenAI GPT-6 Astra",
							"reasoning": true,
							"reasoning_options": [{"type":"effort","values":["low","medium","high","xhigh","max"]}],
							"modalities": {"input":["text","image","pdf"],"output":["text"]},
							"limit": {"context":1050000,"output":128000}
						},
						"gpt-5.6-sol": {
							"id": "gpt-5.6-sol",
							"name": "GPT-5.6 Sol",
							"reasoning": true,
							"reasoning_options": [{"type":"effort","values":["low","medium","high","xhigh","max"]}],
							"modalities": {"input":["text","image"],"output":["text"]},
							"limit": {"context":1050000,"output":128000}
						}
					}
				}
			}`)),
		},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 110, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "sk-test",
			"base_url": "https://api.openai.com/v1",
		},
	})
	require.NoError(t, err)
	require.Empty(t, catalog.Warnings)
	require.Equal(t, []string{"gpt-5.6-sol", "gpt-6-astra"}, catalog.Models)

	astra := catalog.Metadata["gpt-6-astra"]
	require.Equal(t, "GPT-6 Astra", astra.DisplayName)
	require.NotNil(t, astra.Reasoning)
	require.True(t, *astra.Reasoning)
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, astra.SupportedReasoningLevels)
	require.Equal(t, []string{"text", "image"}, astra.InputModalities)
	require.Equal(t, int64(1_050_000), astra.ContextWindow)

	require.NotNil(t, repo.updates)
	encoded, err := json.Marshal(repo.updates[UpstreamModelMetadataExtraKey])
	require.NoError(t, err)
	var snapshot UpstreamModelMetadataSnapshot
	require.NoError(t, json.Unmarshal(encoded, &snapshot))
	require.Equal(t, "models.dev", snapshot.Source)
	require.Equal(t, astra, snapshot.Models["gpt-6-astra"])
}

// Scenario: 同一批同步里部分模型能力完整时仍落库完整条目，并对不完整条目告警。
func TestSyncUpstreamModelCatalogPersistsCompleteModelsWhenSomeRemainIncomplete(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{"models":[
				{
					"id":"complete-model",
					"display_name":"Complete",
					"reasoning":true,
					"supported_reasoning_levels":[{"effort":"low"},{"effort":"high"}],
					"input_modalities":["text","image"],
					"context_window":128000
				},
				{
					"id":"incomplete-model",
					"display_name":"Incomplete Only"
				}
			]}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"provider": {
					"id": "provider",
					"api": "https://provider.example/v1",
					"models": {}
				}
			}`)),
		},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 111, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "key", "base_url": "https://provider.example/v1"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"complete-model", "incomplete-model"}, catalog.Models)
	require.Equal(t, UpstreamModelMetadataPartialCode, catalog.Warnings[0].Code)
	require.NotNil(t, repo.updates)

	encoded, err := json.Marshal(repo.updates[UpstreamModelMetadataExtraKey])
	require.NoError(t, err)
	var snapshot UpstreamModelMetadataSnapshot
	require.NoError(t, json.Unmarshal(encoded, &snapshot))
	require.Contains(t, snapshot.Models, "complete-model")
	require.NotContains(t, snapshot.Models, "incomplete-model")
	require.Equal(t, []string{"low", "high"}, snapshot.Models["complete-model"].SupportedReasoningLevels)
}

// Scenario: 上游清单未包含管理员 mapping 目标时，仍按 mapping 补齐并写入快照。
func TestSyncUpstreamModelCatalogEnrichesConfiguredMappingModelsMissingFromUpstreamList(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"object":"list","data":[{"id":"gpt-5.6-sol","object":"model"}]}`)),
		},
		{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(`{
				"openai": {
					"id": "openai",
					"models": {
						"gpt-5.6-sol": {
							"id": "gpt-5.6-sol",
							"name": "GPT-5.6 Sol",
							"reasoning": true,
							"reasoning_options": [{"type":"effort","values":["low","medium","high","xhigh","max"]}],
							"modalities": {"input":["text","image"],"output":["text"]},
							"limit": {"context":1050000,"output":128000}
						},
						"gpt-6-astra": {
							"id": "gpt-6-astra",
							"name": "GPT-6 Astra",
							"reasoning": true,
							"reasoning_options": [{"type":"effort","values":["low","medium","high","xhigh","max"]}],
							"modalities": {"input":["text","image"],"output":["text"]},
							"limit": {"context":1050000,"output":128000}
						}
					}
				}
			}`)),
		},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 112, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "sk-test",
			"base_url": "https://api.openai.com/v1",
			"model_mapping": map[string]any{
				"gpt-6-astra": "gpt-6-astra",
			},
		},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-5.6-sol"}, catalog.Models, "UI model list stays upstream-only")
	require.Empty(t, catalog.Warnings)
	require.Contains(t, catalog.Metadata, "gpt-6-astra")
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, catalog.Metadata["gpt-6-astra"].SupportedReasoningLevels)

	encoded, err := json.Marshal(repo.updates[UpstreamModelMetadataExtraKey])
	require.NoError(t, err)
	var snapshot UpstreamModelMetadataSnapshot
	require.NoError(t, json.Unmarshal(encoded, &snapshot))
	require.Contains(t, snapshot.Models, "gpt-5.6-sol")
	require.Contains(t, snapshot.Models, "gpt-6-astra")
}

func TestSyncUpstreamModelCatalogAstraPartialRefreshPreservesKnownCapabilities(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[
			{"id":"gpt-6-astra","supports_search_tool":false,"apply_patch_tool_type":null},
			{"id":"still-listed"},{"id":"gpt-image-2"}
		]}`))},
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"openai":{"id":"openai","models":{
			"gpt-6-astra":{"reasoning":true,"reasoning_options":[{"type":"effort","values":["low","medium","high","xhigh","max"]}],"modalities":{"input":["text","image"]},"limit":{"context":1050000,"output":128000}},
			"mapped-only":{"reasoning":false,"modalities":{"input":["text"]},"limit":{"context":64000}},
			"gpt-image-2":{"reasoning":false,"modalities":{"input":["text","image"]},"limit":{"context":0}}
		}}}`))},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
	account := &Account{ID: 114, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test", "base_url": "https://api.openai.com/v1",
			"model_mapping": map[string]any{"public-model": "mapped-only"}},
	}
	old := UpstreamModelMetadata{ID: "still-listed", ContextWindow: 256000}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{
		"still-listed": old, "removed": {ID: "removed", ContextWindow: 128000},
		"gpt-6-astra": {ID: "gpt-6-astra", CodexToolCapabilities: map[string]json.RawMessage{
			"supports_search_tool": json.RawMessage("true"), "apply_patch_tool_type": json.RawMessage(`"freeform"`),
			"comp_hash": json.RawMessage(`"3000"`),
		}},
	}})

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
	require.NoError(t, err)
	require.Equal(t, UpstreamModelMetadataPartialCode, catalog.Warnings[0].Code)
	require.NotContains(t, catalog.Models, "mapped-only", "capability enrichment must not change discovery")
	snapshot := account.GetUpstreamModelMetadataSnapshot()
	require.Equal(t, old, snapshot.Models["still-listed"])
	require.NotContains(t, snapshot.Models, "removed")
	require.NotContains(t, snapshot.Models, "gpt-image-2")
	require.Contains(t, snapshot.Models, "mapped-only")
	astra := snapshot.Models["gpt-6-astra"]
	require.Equal(t, int64(1050000), astra.ContextWindow)
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, astra.SupportedReasoningLevels)
	require.JSONEq(t, "false", string(astra.CodexToolCapabilities["supports_search_tool"]))
	require.JSONEq(t, "null", string(astra.CodexToolCapabilities["apply_patch_tool_type"]))
	require.JSONEq(t, `"3000"`, string(astra.CodexToolCapabilities["comp_hash"]))
	require.NotNil(t, repo.updates)
}

func TestMatchModelsDevProviderOfficialHostsWithoutAPI(t *testing.T) {
	registry := map[string]modelsDevProvider{
		"openai": {ID: "openai", Models: map[string]modelsDevModel{"gpt-6-astra": {ID: "gpt-6-astra"}}},
		"relay":  {ID: "relay", API: "https://relay.example/v1"},
	}
	for _, baseURL := range []string{"https://api.openai.com/v1", "https://chatgpt.com/backend-api/codex"} {
		provider, ok := matchModelsDevProvider(registry, baseURL)
		require.True(t, ok)
		require.Equal(t, "openai", provider.ID)
	}
	for _, baseURL := range []string{"https://api.openai.com.evil.example/v1", "https://unknown.example/v1"} {
		_, ok := matchModelsDevProvider(registry, baseURL)
		require.False(t, ok)
	}
	provider, ok := matchModelsDevProvider(registry, "https://relay.example/v1")
	require.True(t, ok)
	require.Equal(t, "relay", provider.ID)
	metadata := map[string]UpstreamModelMetadata{"gpt-6-astra": {
		Reasoning: new(bool), InputModalities: []string{"text"}, ContextWindow: 1050000,
	}}
	require.False(t, upstreamCatalogNeedsRegistry(capabilitySyncModelIDs([]string{"gpt-6-astra", "gpt-image-2"}), metadata))
}

func TestBuiltinDeepSeekModelMetadataCompletesV4IDs(t *testing.T) {
	cases := []struct {
		id     string
		name   string
		vision bool
	}{
		{"deepseek-v4-flash-0731", "DeepSeek V4 Flash 0731", true},
		{"deepseek-v4-flash-vision-exp", "DeepSeek V4 Flash Vision Exp", true},
		{"deepseek-v4-pro-0813", "DeepSeek V4 Pro 0813", false},
		{"deepseek-v4.1-flash-0910", "DeepSeek V4.1 Flash 0910", true},
		{"deepseek-v4.1-flash-1017", "DeepSeek V4.1 Flash 1017", true},
		{"deepseek-v4.1-flash-expires-on-0910", "DeepSeek V4.1 Flash", true},
		{"deepseek-flash", "DeepSeek V4.1 Flash", true},
		{"deepseek-v4-flash", "DeepSeek V4 Flash", true},
		{"deepseek-v4-pro", "DeepSeek V4 Pro", false},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			got, ok := builtinDeepSeekModelMetadata(tc.id)
			require.True(t, ok)
			require.True(t, upstreamModelMetadataIsComplete(got), "builtin entry must be persistable")
			require.Equal(t, tc.name, got.DisplayName)
			require.Equal(t, int64(1_048_576), got.ContextWindow)
			require.Equal(t, int64(393_216), got.MaxOutputTokens, "384K means 384*1024; GET /models reports 393216")
			require.Equal(t, "high", got.DefaultReasoningLevel)
			require.Equal(t, []string{"none", "low", "high", "max"}, got.SupportedReasoningLevels)
			require.Equal(t, []string{"text"}, got.OutputModalities)
			require.NotNil(t, got.ToolCall)
			require.True(t, *got.ToolCall)
			require.True(t, got.Authoritative)
			if tc.vision {
				require.Equal(t, []string{"text", "image"}, got.InputModalities)
				require.Equal(t, "deepseek-v4.1", got.Family)
			} else {
				require.Equal(t, []string{"text"}, got.InputModalities)
				require.Equal(t, "deepseek-v4-pro", got.Family)
			}
			require.NotEmpty(t, got.Description)
		})
	}
	_, ok := builtinDeepSeekModelMetadata("glm-4.6")
	require.False(t, ok)
}

func TestBuiltinCatalogModelMetadataCompletesMissingOfficialIDs(t *testing.T) {
	falseVal := false
	trueVal := true
	cases := []struct {
		id         string
		name       string
		reasoning  bool
		modalities []string
		context    int64
		maxOutput  int64
		defaultLvl string
		levels     []string
	}{
		{"codex-auto-review", "Codex Auto Review", true, []string{"text", "image"}, 272000, 0, "medium", []string{"low", "medium", "high", "xhigh", "max"}},
		{"gpt-image-2", "GPT Image 2", false, []string{"text", "image"}, 16384, 16384, "", nil},
		{"gpt-image-2-exact", "GPT Image 2 Exact", false, []string{"text", "image"}, 16384, 16384, "", nil},
		{"gpt-image-2.5", "GPT Image 2.5", false, []string{"text", "image"}, 16384, 16384, "", nil},
		{"gpt-image-2.5-flare", "GPT Image 2.5 Flare", false, []string{"text", "image"}, 16384, 16384, "", nil},
		{"gpt-image-2.5-sunburst", "GPT Image 2.5 Sunburst", false, []string{"text", "image"}, 16384, 16384, "", nil},
		{"gpt-image-2.6-flare", "GPT Image 2.6 Flare", false, []string{"text", "image"}, 16384, 16384, "", nil},
		{"gpt-image-2.6-sunburst", "GPT Image 2.6 Sunburst", false, []string{"text", "image"}, 16384, 16384, "", nil},
		{"gpt-image-1k-th", "GPT Image 1K TH", false, []string{"text", "image"}, 16384, 16384, "", nil},
		{"gpt-image-medium", "GPT Image Medium", false, []string{"text", "image"}, 16384, 16384, "", nil},
		{"grok-imagine-image-2.0", "Grok Imagine Image 2.0", false, []string{"text", "image"}, 64000, 16384, "", nil},
		{"grok-imagine-video-1.5", "Grok Imagine Video 1.5", false, []string{"text", "image"}, 1024, 1024, "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			got, ok := builtinCatalogModelMetadata(tc.id)
			require.True(t, ok)
			require.True(t, upstreamModelMetadataIsComplete(got))
			require.Equal(t, tc.name, got.DisplayName)
			require.NotEmpty(t, got.Description)
			require.Equal(t, tc.modalities, got.InputModalities)
			require.Equal(t, tc.context, got.ContextWindow)
			require.Equal(t, tc.maxOutput, got.MaxOutputTokens)
			if tc.reasoning {
				require.Equal(t, &trueVal, got.Reasoning)
				require.Equal(t, tc.defaultLvl, got.DefaultReasoningLevel)
				require.Equal(t, tc.levels, got.SupportedReasoningLevels)
			} else {
				require.Equal(t, &falseVal, got.Reasoning)
			}
		})
	}
}

func TestInheritUpstreamModelVariantMetadataCopiesBaseCapabilities(t *testing.T) {
	reasoning := true
	metadata := map[string]UpstreamModelMetadata{
		"claude-opus-4-5-20251101": {
			ID:                       "claude-opus-4-5-20251101",
			DisplayName:              "claude-opus-4-5-20251101",
			Description:              "Flagship Claude model for deep reasoning, coding, and long-horizon agents",
			Reasoning:                &reasoning,
			InputModalities:          []string{"text", "image"},
			ContextWindow:            200000,
			MaxOutputTokens:          64000,
			SupportedReasoningLevels: []string{"low", "medium", "high"},
			DefaultReasoningLevel:    "high",
		},
		"gemini-3.6-flash": {
			ID:                       "gemini-3.6-flash",
			DisplayName:              "gemini-3.6-flash",
			Description:              "Fast Gemini model balancing multimodal reasoning, tool use, and cost",
			Reasoning:                &reasoning,
			InputModalities:          []string{"text", "image"},
			ContextWindow:            1048576,
			MaxOutputTokens:          65535,
			SupportedReasoningLevels: []string{"none", "low", "medium", "high", "max"},
			DefaultReasoningLevel:    "none",
		},
		"claude-opus-4-5-20251101-thinking": {ID: "claude-opus-4-5-20251101-thinking", DisplayName: "claude-opus-4-5-20251101-thinking"},
		"gemini-3.6-flash-tiered":           {ID: "gemini-3.6-flash-tiered", DisplayName: "gemini-3.6-flash-tiered"},
	}
	inheritUpstreamModelVariantMetadata(metadata, []string{
		"claude-opus-4-5-20251101",
		"claude-opus-4-5-20251101-thinking",
		"gemini-3.6-flash",
		"gemini-3.6-flash-tiered",
	})
	thinking := metadata["claude-opus-4-5-20251101-thinking"]
	require.True(t, upstreamModelMetadataIsComplete(thinking))
	require.Equal(t, int64(200000), thinking.ContextWindow)
	require.Equal(t, int64(64000), thinking.MaxOutputTokens)
	require.Equal(t, []string{"text", "image"}, thinking.InputModalities)
	require.Contains(t, thinking.Description, "extended-thinking")
	tiered := metadata["gemini-3.6-flash-tiered"]
	require.True(t, upstreamModelMetadataIsComplete(tiered))
	require.Equal(t, int64(1048576), tiered.ContextWindow)
	require.Equal(t, []string{"none", "low", "medium", "high", "max"}, tiered.SupportedReasoningLevels)
	require.Contains(t, tiered.Description, "tiered routing")
}

func TestSyncUpstreamModelCatalogFillsDeepSeekV4WhenRegistryMisses(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[
			{"id":"deepseek-v4-flash-0731"},
			{"id":"deepseek-v4-flash-vision-exp"},
			{"id":"deepseek-v4-pro-0813"},
			{"id":"deepseek-v4.1-flash-0910"}
		]}`))},
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"deepseek":{"id":"deepseek","api":"https://api.deepseek.com","models":{}}}`))},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 501, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://api.deepseek.com"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{
		"deepseek-v4-flash-0731",
		"deepseek-v4-flash-vision-exp",
		"deepseek-v4-pro-0813",
		"deepseek-v4.1-flash-0910",
	}, catalog.Models)
	require.Empty(t, catalog.Warnings)
	require.True(t, upstreamModelMetadataIsComplete(catalog.Metadata["deepseek-v4-flash-0731"]))
	require.Equal(t, []string{"text", "image"}, catalog.Metadata["deepseek-v4-flash-0731"].InputModalities)
	require.Equal(t, []string{"text", "image"}, catalog.Metadata["deepseek-v4-flash-vision-exp"].InputModalities)
	require.Equal(t, []string{"text"}, catalog.Metadata["deepseek-v4-pro-0813"].InputModalities)
	require.Equal(t, []string{"none", "low", "high", "max"}, catalog.Metadata["deepseek-v4.1-flash-0910"].SupportedReasoningLevels)
	require.NotEmpty(t, catalog.Metadata["deepseek-v4.1-flash-0910"].Description)
	require.NotNil(t, repo.updates)
}

func TestSyncUpstreamModelCatalogFillsMissingOfficialMetadata(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[
			{"id":"claude-opus-4-5-20251101","name":"Claude 4.5 Opus","description":"Flagship Claude model for deep reasoning, coding, and long-horizon agents","reasoning":true,"reasoning_options":[{"type":"effort","values":["low","medium","high"]}],"modalities":{"input":["text","image"]},"limit":{"context":200000,"output":64000}},
			{"id":"claude-opus-4-5-20251101-thinking"},
			{"id":"codex-auto-review"},
			{"id":"gemini-3.6-flash","name":"gemini-3.6-flash","description":"Fast Gemini model balancing multimodal reasoning, tool use, and cost","reasoning":true,"reasoning_options":[{"type":"effort","values":["none","low","medium","high","max"]}],"modalities":{"input":["text","image"]},"limit":{"context":1048576,"output":65535}},
			{"id":"gemini-3.6-flash-tiered"},
			{"id":"gpt-image-2"},
			{"id":"gpt-image-2-exact"},
			{"id":"gpt-image-2.5"},
			{"id":"gpt-image-2.5-flare"},
			{"id":"gpt-image-2.5-sunburst"},
			{"id":"gpt-image-1k-th"},
			{"id":"grok-imagine-image-2.0"},
			{"id":"grok-imagine-video-1.5"},
			{"id":"deepseek-v4.1-flash-0910"}
		]}`))},
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"openai":{"id":"openai","models":{}}}`))},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 777, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://api.openai.com/v1"},
	})
	require.NoError(t, err)
	for _, id := range []string{
		"claude-opus-4-5-20251101-thinking",
		"codex-auto-review",
		"gemini-3.6-flash-tiered",
		"gpt-image-2",
		"gpt-image-2-exact",
		"gpt-image-2.5",
		"gpt-image-2.5-flare",
		"gpt-image-2.5-sunburst",
		"gpt-image-1k-th",
		"grok-imagine-image-2.0",
		"grok-imagine-video-1.5",
		"deepseek-v4.1-flash-0910",
	} {
		require.True(t, upstreamModelMetadataIsComplete(catalog.Metadata[id]), id)
		require.NotEmpty(t, catalog.Metadata[id].Description, id)
	}
	require.Equal(t, []string{"low", "medium", "high"}, catalog.Metadata["claude-opus-4-5-20251101-thinking"].SupportedReasoningLevels)
	require.Equal(t, int64(200000), catalog.Metadata["claude-opus-4-5-20251101-thinking"].ContextWindow)
	require.Equal(t, int64(16384), catalog.Metadata["gpt-image-2"].MaxOutputTokens)
	require.Equal(t, int64(1024), catalog.Metadata["grok-imagine-video-1.5"].MaxOutputTokens)
}

func TestFilterUpstreamModelsByAccountPlatformKeepsAggregatorModels(t *testing.T) {
	models := []string{"deepseek-v4.1-flash", "glm-5.3", "kimi-k3", "qwen3.8-max"}
	aggregator := &Account{Platform: PlatformKimi, Credentials: map[string]any{"base_url": "https://platform.deepseek.bid/v1"}}
	require.Equal(t, models, filterUpstreamModelsByAccountPlatform(aggregator, models))

	official := &Account{Platform: PlatformKimi, Credentials: map[string]any{"base_url": "https://api.moonshot.cn/v1"}}
	require.Equal(t, []string{"kimi-k3"}, filterUpstreamModelsByAccountPlatform(official, models))
}

func TestFilterUpstreamModelsByAccountPlatformGrokOfficialVsCustomRelay(t *testing.T) {
	models := []string{
		"grok-4.6",
		"xai/grok-4.7-build-fast",
		"grok-imagine-image-pro",
		"imagine-v2",
		"composer-1",
		"gpt-5.4",
		"claude-sonnet-4-5",
	}
	wantOfficial := []string{
		"grok-4.6",
		"xai/grok-4.7-build-fast",
		"grok-imagine-image-pro",
		"imagine-v2",
		"composer-1",
	}
	for _, tc := range []struct {
		name    string
		account *Account
	}{
		{
			name:    "grok oauth empty base_url uses official cli proxy",
			account: grokOAuthModelSyncTestAccount(""),
		},
		{
			name:    "grok oauth explicit cli proxy host",
			account: grokOAuthModelSyncTestAccount("https://cli-chat-proxy.grok.com/v1"),
		},
		{
			name: "grok apikey official x.ai host",
			account: &Account{
				ID:          11,
				Platform:    PlatformGrok,
				Type:        AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "test-xai-key-value", "base_url": "https://api.x.ai/v1"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, wantOfficial, filterUpstreamModelsByAccountPlatform(tc.account, models))
		})
	}

	relay := &Account{
		ID:          12,
		Platform:    PlatformGrok,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-relay-key-value", "base_url": "https://relay.example.com/v1"},
	}
	require.Equal(t, models, filterUpstreamModelsByAccountPlatform(relay, models))
}

func TestSyncUpstreamModelCatalogGrokDoesNotLeakDefaultMappingOn404(t *testing.T) {
	t.Run("no explicit model_mapping returns upstream 404 error instead of default mapping", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{"error":"not found"}`))},
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))},
		}}
		repo := &upstreamModelMetadataRepoStub{}
		svc := &AccountTestService{
			accountRepo:       repo,
			httpUpstream:      upstream,
			cfg:               upstreamModelSyncTestConfig(),
			grokTokenProvider: NewGrokTokenProvider(nil, nil),
		}

		catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), grokOAuthModelSyncTestAccount(""))
		require.Error(t, err)
		require.Nil(t, catalog)
		require.Contains(t, err.Error(), "HTTP 404")
	})

	t.Run("explicit model_mapping still falls back on 404", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{"error":"not found"}`))},
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"xai":{"id":"xai","api":"https://api.x.ai/v1","models":{"grok-4.6":{"id":"grok-4.6","name":"Grok 4.6","reasoning":true,"modalities":{"input":["text","image"]},"limit":{"context":256000,"output":32768}}}}}`))},
		}}
		repo := &upstreamModelMetadataRepoStub{}
		svc := &AccountTestService{
			accountRepo:       repo,
			httpUpstream:      upstream,
			cfg:               upstreamModelSyncTestConfig(),
			grokTokenProvider: NewGrokTokenProvider(nil, nil),
		}
		account := grokOAuthModelSyncTestAccount("")
		account.Credentials["model_mapping"] = map[string]any{"grok-4.6": "grok-4.6"}

		catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
		require.NoError(t, err)
		require.Equal(t, []string{"grok-4.6"}, catalog.Models)
		require.Equal(t, int64(256000), catalog.Metadata["grok-4.6"].ContextWindow)
	})
}

func TestSyncUpstreamModelCatalogGrokFlexiblePayloadsAndModelsDevMatching(t *testing.T) {
	t.Run("parses mixed data objects, non-string model field, xAI capabilities, and avoids default-mapping warnings", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[
				{"id":"grok-4.7","model":{"kind":"chat"},"context_length":262144,"capabilities":{"reasoning_effort":["low","high"],"default_reasoning_effort":"high"},"input_modalities":["text","image"]},
				{"id":"grok-4.6","model":"model","name":"Grok 4.6"},
				"grok-imagine-image-pro",
				{"modelId":"composer-1"}
			]}`))},
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"xai":{"id":"xai","api":"https://api.x.ai/v1","models":{
				"grok-4.7":{"id":"grok-4.7","name":"Grok 4.7","description":"Flagship xAI Grok 4.7 model","reasoning":true,"modalities":{"input":["text","image"]},"limit":{"context":262144,"output":32768}},
				"grok-4.6":{"id":"grok-4.6","name":"Grok 4.6","description":"xAI Grok 4.6 model","reasoning":true,"modalities":{"input":["text","image"]},"limit":{"context":256000,"output":32768}}
			}}}`))},
		}}
		repo := &upstreamModelMetadataRepoStub{}
		svc := &AccountTestService{
			accountRepo:       repo,
			httpUpstream:      upstream,
			cfg:               upstreamModelSyncTestConfig(),
			grokTokenProvider: NewGrokTokenProvider(nil, nil),
		}

		catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), grokOAuthModelSyncTestAccount("https://cli-chat-proxy.grok.com/v1"))
		require.NoError(t, err)
		require.Equal(t, []string{
			"composer-1",
			"grok-4.6",
			"grok-4.7",
			"grok-imagine-image-pro",
		}, catalog.Models)
		require.Equal(t, int64(262144), catalog.Metadata["grok-4.7"].ContextWindow)
		require.Equal(t, []string{"low", "high"}, catalog.Metadata["grok-4.7"].SupportedReasoningLevels)
		require.Equal(t, "high", catalog.Metadata["grok-4.7"].DefaultReasoningLevel)
		require.Equal(t, int64(256000), catalog.Metadata["grok-4.6"].ContextWindow)
		// Default model_mapping models not returned by upstream must not be injected into metadata.
		_, hasLegacy := catalog.Metadata["grok-3-mini"]
		require.False(t, hasLegacy)
	})

	t.Run("parses models envelope and rejects error envelope", func(t *testing.T) {
		ids, err := extractGrokUpstreamModelIDs([]byte(`{"models":[{"model":"grok-4.6"},{"id":"grok-4.7-build-fast"},"grok-code-fast-1"]}`))
		require.NoError(t, err)
		require.Equal(t, []string{"grok-4.6", "grok-4.7-build-fast", "grok-code-fast-1"}, ids)

		_, err = extractGrokUpstreamModelIDs([]byte(`{"error":{"message":"invalid api key"}}`))
		require.Error(t, err)
	})

	t.Run("matches xai models.dev provider for regional and cli-proxy hosts", func(t *testing.T) {
		catalog := map[string]modelsDevProvider{
			"xai": {
				ID:     "xai",
				API:    "https://api.x.ai/v1",
				Models: map[string]modelsDevModel{"grok-4.6": {ID: "grok-4.6"}},
			},
		}
		for _, rawURL := range []string{
			"https://api.x.ai/v1",
			"https://us-east-1.api.x.ai/v1",
			"https://cli-chat-proxy.grok.com/v1",
		} {
			provider, ok := matchModelsDevProviderByKnownHost(catalog, rawURL)
			require.True(t, ok, rawURL)
			require.Equal(t, "xai", provider.ID, rawURL)
		}
	})

	t.Run("supports Grok upstream account type with API key and custom relay base URL", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{responses: []*http.Response{
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"object":"list","data":[{"id":"grok-4.7","object":"model"},{"id":"grok-4.7-build-fast","object":"model"}]}`))},
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))},
		}}
		svc := &AccountTestService{
			httpUpstream: upstream,
			cfg:          upstreamModelSyncTestConfig(),
		}
		account := &Account{
			Platform: PlatformGrok,
			Type:     AccountTypeUpstream,
			Credentials: map[string]any{
				"api_key":  "test-grok-upstream-key",
				"base_url": "https://relay.example.test",
			},
		}
		catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
		require.NoError(t, err)
		require.Equal(t, []string{"grok-4.7", "grok-4.7-build-fast"}, catalog.Models)
		require.GreaterOrEqual(t, len(upstream.requests), 1)
		require.Equal(t, "https://relay.example.test/v1/models", upstream.requests[0].URL.String())
		require.Equal(t, "Bearer test-grok-upstream-key", upstream.requests[0].Header.Get("Authorization"))
	})

	t.Run("rejects plaintext http base URL for credentialed Grok model sync", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{}
		svc := &AccountTestService{
			httpUpstream: upstream,
			cfg:          upstreamModelSyncTestConfig(),
		}
		account := &Account{
			Platform: PlatformGrok,
			Type:     AccountTypeUpstream,
			Credentials: map[string]any{
				"api_key":  "test-grok-upstream-key",
				"base_url": "http://relay.example.test",
			},
		}
		_, err := svc.SyncUpstreamModelCatalog(context.Background(), account)
		require.Error(t, err)
		require.Empty(t, upstream.requests)
	})
}

func TestBuiltinDeepSeekV41Flash1214Metadata(t *testing.T) {
	t.Parallel()

	m1214, ok := builtinModelCatalogMetadata("deepseek-v4.1-flash-1214")
	require.True(t, ok)
	require.Equal(t, "DeepSeek V4.1 Flash 1214", m1214.DisplayName)
	require.Equal(t, int64(1_048_576), m1214.ContextWindow)
	require.Equal(t, int64(393_216), m1214.MaxOutputTokens)
	require.Equal(t, "2026-12-14", m1214.ReleaseDate)
	require.True(t, m1214.Authoritative)
	require.NotNil(t, m1214.ReferencePricing)
	require.InDelta(t, 0.15, *m1214.ReferencePricing.Input, 1e-9)
	require.InDelta(t, 0.60, *m1214.ReferencePricing.Output, 1e-9)
	require.InDelta(t, 0.003, *m1214.ReferencePricing.CacheRead, 1e-9)

	alias, ok := builtinModelCatalogMetadata("deepseek-flash")
	require.True(t, ok)
	require.Equal(t, "2026-12-14", alias.ReleaseDate)
	require.Equal(t, int64(393_216), alias.MaxOutputTokens)
	require.NotNil(t, alias.ReferencePricing)
	require.InDelta(t, 0.15, *alias.ReferencePricing.Input, 1e-9)

	m1017, ok := builtinModelCatalogMetadata("deepseek-v4.1-flash-1017")
	require.True(t, ok)
	require.Equal(t, "2026-10-17", m1017.ReleaseDate)
	require.Equal(t, int64(393_216), m1017.MaxOutputTokens)

	pro, ok := builtinModelCatalogMetadata("deepseek-v4-pro-0813")
	require.True(t, ok)
	require.Equal(t, "2026-08-13", pro.ReleaseDate)
	require.Equal(t, int64(393_216), pro.MaxOutputTokens)
	require.NotNil(t, pro.ReferencePricing)
	require.InDelta(t, 0.66, *pro.ReferencePricing.Input, 1e-9)
	require.InDelta(t, 1.98, *pro.ReferencePricing.Output, 1e-9)
	require.InDelta(t, 0.022, *pro.ReferencePricing.CacheRead, 1e-9)
}

func TestSyncUpstreamModelCatalog_AuthoritativeDeepSeekOverridesModelsDevReseller(t *testing.T) {
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[
			{"id":"deepseek-v4.1-flash-1017"},
			{"id":"deepseek-v4.1-flash","limit":{"context":1048576,"output":131072}}
		]}`))},
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{
			"reseller": {
				"id": "reseller",
				"models": {
					"deepseek-v4.1-flash-1017": {
						"id": "deepseek-v4.1-flash-1017",
						"name": "Reseller DeepSeek 1017",
						"reasoning": true,
						"tool_call": true,
						"modalities": {"input": ["text"], "output": ["text"]},
						"limit": {"context": 1050000, "output": 65536},
						"knowledge": "2026-06"
					}
				}
			}
		}`))},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID: 502, Platform: PlatformDeepseek, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-ds-key-value", "base_url": "https://api.deepseek.com"},
	})
	require.NoError(t, err)

	// models.dev reseller 65536 / 1050000 must be overridden by authoritative DeepSeek 393216 / 1048576,
	// while registry-only fields like knowledge are preserved.
	m1017 := catalog.Metadata["deepseek-v4.1-flash-1017"]
	require.Equal(t, int64(1_048_576), m1017.ContextWindow)
	require.Equal(t, int64(393_216), m1017.MaxOutputTokens)
	require.Equal(t, []string{"text", "image"}, m1017.InputModalities)
	require.Equal(t, "2026-06", m1017.Knowledge)

	// Direct upstream /models explicit limit is preserved untouched.
	mDirect := catalog.Metadata["deepseek-v4.1-flash"]
	require.Equal(t, int64(131_072), mDirect.MaxOutputTokens)

	// Overlay path also heals stale models.dev snapshots with authoritative 393,216.
	stalePrev := &UpstreamModelMetadataSnapshot{
		Source: "models.dev",
		Models: map[string]UpstreamModelMetadata{
			"deepseek-v4.1-flash-1017": {
				ID:              "deepseek-v4.1-flash-1017",
				ContextWindow:   1_050_000,
				MaxOutputTokens: 65_536,
			},
		},
	}
	overlay, _, _ := resolveUpstreamModelMetadataOverlay(nil, []string{"deepseek-v4.1-flash-1017"}, nil, stalePrev)
	require.Equal(t, int64(1_048_576), overlay["deepseek-v4.1-flash-1017"].ContextWindow)
	require.Equal(t, int64(393_216), overlay["deepseek-v4.1-flash-1017"].MaxOutputTokens)
}

func TestSyncUpstreamModelCatalog_TypeSafeOpenRouterObjectReasoningAndMetadata(t *testing.T) {
	openRouterBody := `{"data":[
		{
			"id":"anthropic/claude-opus-5.6",
			"name":"Claude Opus 5.6",
			"description":"Flagship reasoning model",
			"context_length":1000000,
			"architecture":{"input_modalities":["text","image"],"output_modalities":["text"]},
			"top_provider":{"context_length":1000000,"max_completion_tokens":128000},
			"supported_parameters":["reasoning","reasoning_effort"],
			"reasoning":{"mandatory":true,"supported_efforts":["max","xhigh","high","medium","low"],"default_effort":"medium"}
		},
		{
			"id":"openai/gpt-6.2-cyber",
			"name":"GPT-6.2 Cyber",
			"context_length":256000,
			"architecture":{"input_modalities":["text"],"output_modalities":["text"]},
			"top_provider":{"context_length":null,"max_completion_tokens":32768},
			"supported_parameters":["reasoning"],
			"reasoning":{"mandatory":false}
		},
		{
			"id":"typesafe/jev-router",
			"name":"TypeSafe: Jev Router",
			"context_length":1000000,
			"architecture":{"input_modalities":["audio","file","image","text","video"],"output_modalities":["text"]},
			"top_provider":{"context_length":null,"max_completion_tokens":65536},
			"supported_parameters":["reasoning","reasoning_effort","temperature"]
		}
	]}`
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(openRouterBody))},
		{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(`{}`))},
	}}
	repo := &upstreamModelMetadataRepoStub{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}

	catalog, err := svc.SyncUpstreamModelCatalog(context.Background(), &Account{
		ID:       35060,
		Platform: PlatformTypeSafe,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "openrouter-key-val",
			"base_url": "https://openrouter.ai/api/v1",
		},
	})
	require.NoError(t, err)
	require.NotEmpty(t, upstream.requests)
	require.Equal(t, "https://openrouter.ai/api/v1/models?output_modalities=decisions", upstream.requests[0].URL.String())
	require.Equal(t, "Bearer openrouter-key-val", upstream.requests[0].Header.Get("Authorization"))
	require.Equal(t, []string{"anthropic/claude-opus-5.6", "openai/gpt-6.2-cyber", "typesafe/jev-router"}, catalog.Models)

	opus := catalog.Metadata["anthropic/claude-opus-5.6"]
	require.NotNil(t, opus.Reasoning)
	require.True(t, *opus.Reasoning)
	require.Equal(t, "medium", opus.DefaultReasoningLevel)
	require.Equal(t, []string{"max", "xhigh", "high", "medium", "low"}, opus.SupportedReasoningLevels)
	require.Equal(t, []string{"text", "image"}, opus.InputModalities)
	require.Equal(t, []string{"text"}, opus.OutputModalities)
	require.Equal(t, int64(1_000_000), opus.ContextWindow)
	require.Equal(t, int64(128_000), opus.MaxOutputTokens)

	cyber := catalog.Metadata["openai/gpt-6.2-cyber"]
	require.NotNil(t, cyber.Reasoning)
	require.True(t, *cyber.Reasoning)
	require.Equal(t, int64(256_000), cyber.ContextWindow)
	require.Equal(t, int64(32_768), cyber.MaxOutputTokens)

	router := catalog.Metadata["typesafe/jev-router"]
	require.NotNil(t, router.Reasoning)
	require.True(t, *router.Reasoning)
	require.Equal(t, []string{"audio", "image", "text", "video"}, router.InputModalities)
	require.Equal(t, int64(1_000_000), router.ContextWindow)
	require.Equal(t, int64(65_536), router.MaxOutputTokens)
}

func TestTestTypeSafeAccountConnection_UsesConfiguredModelAndMapping(t *testing.T) {
	var capturedBody []byte
	var capturedURL string
	upstream := &httpUpstreamStubFunc{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		capturedURL = req.URL.String()
		capturedBody, _ = io.ReadAll(req.Body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"model":"typesafe/jev-router","answers":{"connection_test":{"type":"noul","noul":1.0}},"usage":{"input_tokens":5,"output_tokens":2}}`)),
		}, nil
	}}
	svc := &AccountTestService{httpUpstream: upstream, cfg: upstreamModelSyncTestConfig()}
	account := &Account{
		ID:       35060,
		Platform: PlatformTypeSafe,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "openrouter-key-val",
			"base_url": "https://openrouter.ai/api/v1",
			"model_mapping": map[string]any{
				"jev-alias": "typesafe/jev-router",
			},
		},
	}

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/35060/test", nil)
	err := svc.testTypeSafeAccountConnection(c, account, "jev-alias", "ping")
	require.NoError(t, err)
	require.Equal(t, "https://openrouter.ai/api/v1/systemone", capturedURL)

	var reqPayload map[string]any
	require.NoError(t, json.Unmarshal(capturedBody, &reqPayload))
	require.Equal(t, "typesafe/jev-router", reqPayload["model"])
	require.Contains(t, recorder.Body.String(), `"model":"typesafe/jev-router"`)
	require.Contains(t, recorder.Body.String(), `"success":true`)
}

type httpUpstreamStubFunc struct {
	do func(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error)
}

func (f *httpUpstreamStubFunc) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	return f.do(req, proxyURL, accountID, accountConcurrency)
}

func (f *httpUpstreamStubFunc) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return f.do(req, proxyURL, accountID, accountConcurrency)
}
