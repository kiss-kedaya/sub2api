//go:build unit

package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIsOfficialAnthropicAPIBaseURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		want    bool
	}{
		{name: "empty defaults to official", baseURL: "", want: true},
		{name: "whitespace defaults to official", baseURL: "   ", want: true},
		{name: "official https", baseURL: "https://api.anthropic.com", want: true},
		{name: "official trailing slash", baseURL: "https://api.anthropic.com/", want: true},
		{name: "official with port", baseURL: "https://api.anthropic.com:443", want: true},
		{name: "official with custom port and path", baseURL: "https://api.anthropic.com:8443/v1", want: true},
		{name: "official uppercase with trailing dot", baseURL: "HTTPS://API.ANTHROPIC.COM.", want: true},
		{name: "third party relay", baseURL: "https://cc-relay.example.com", want: false},
		{name: "third party relay with path", baseURL: "https://relay.example.com/anthropic", want: false},
		{name: "lookalike suffix host", baseURL: "https://api.anthropic.com.evil.example", want: false},
		{name: "lookalike prefix host", baseURL: "https://not-api.anthropic.com", want: false},
		{name: "subdomain", baseURL: "https://sub.api.anthropic.com", want: false},
		{name: "cloudflare ai gateway", baseURL: "https://gateway.ai.cloudflare.com/v1/acc/gw/anthropic", want: false},
		{name: "missing scheme", baseURL: "api.anthropic.com", want: false},
		{name: "invalid url", baseURL: "://bad-url", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isOfficialAnthropicAPIBaseURL(tt.baseURL))
		})
	}
}

func TestClaudeAccountTestAPIKeyUsesStandardAPI(t *testing.T) {
	for _, tt := range []struct {
		name        string
		credentials map[string]any
	}{
		{name: "explicit official base_url", credentials: map[string]any{"base_url": "https://api.anthropic.com"}},
		{name: "default empty base_url", credentials: map[string]any{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			account := &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Credentials: tt.credentials}
			payload, err := createClaudeAccountTestPayload(account, "claude-sonnet-4-6")
			require.NoError(t, err)
			require.Equal(t, "claude-sonnet-4-6", payload["model"])
			require.Equal(t, true, payload["stream"])
			require.Equal(t, 128, payload["max_tokens"])
			require.NotContains(t, payload, "system")
			require.NotContains(t, payload, "metadata")
			require.NotContains(t, payload, "temperature")
			encoded, err := json.Marshal(payload)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), "Claude Code")
			require.NotContains(t, string(encoded), "cache_control")

			req, err := http.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", nil)
			require.NoError(t, err)
			applyClaudeAccountTestHeaders(req, account, "test-api-key")
			require.Equal(t, "application/json", req.Header.Get("Content-Type"))
			require.Equal(t, "2023-06-01", req.Header.Get("anthropic-version"))
			require.Equal(t, "test-api-key", req.Header.Get("x-api-key"))
			require.Empty(t, req.Header.Get("Authorization"))
			require.Empty(t, req.Header.Get("anthropic-beta"))
			require.Empty(t, req.Header.Get("X-App"))
			require.Empty(t, req.Header.Get("X-Stainless-Lang"))
			require.NotContains(t, req.Header.Get("User-Agent"), "claude-cli")
		})
	}
}

func TestClaudeAccountTestThirdPartyRelayAPIKeyPreservesClaudeCode(t *testing.T) {
	for _, baseURL := range []string{
		"https://cc-relay.example.com",
		"https://api.anthropic.com.evil.example",
	} {
		t.Run(baseURL, func(t *testing.T) {
			account := &Account{
				Platform:    PlatformAnthropic,
				Type:        AccountTypeAPIKey,
				Credentials: map[string]any{"base_url": baseURL},
			}
			payload, err := createClaudeAccountTestPayload(account, "claude-sonnet-4-6")
			require.NoError(t, err)
			require.Contains(t, payload, "metadata")
			require.Contains(t, payload, "system")
			encoded, err := json.Marshal(payload)
			require.NoError(t, err)
			require.Contains(t, string(encoded), claudeCodeSystemPrompt)

			req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/messages?beta=true", nil)
			require.NoError(t, err)
			applyClaudeAccountTestHeaders(req, account, "relay-api-key")
			require.Equal(t, "relay-api-key", req.Header.Get("x-api-key"))
			require.Empty(t, req.Header.Get("Authorization"))
			require.Equal(t, claude.APIKeyBetaHeader, req.Header.Get("anthropic-beta"))
			for key, value := range claude.DefaultHeaders {
				require.Equal(t, value, req.Header.Get(key))
			}

			var decoded map[string]any
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			require.True(t, NewClaudeCodeValidator().Validate(req, decoded))
		})
	}
}

func TestClaudeAccountTestOAuthPreservesClaudeCode(t *testing.T) {
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	payload, err := createClaudeAccountTestPayload(account, "claude-sonnet-4-6")
	require.NoError(t, err)
	require.Contains(t, payload, "metadata")
	require.Contains(t, payload, "system")
	encoded, err := json.Marshal(payload)
	require.NoError(t, err)
	require.Contains(t, string(encoded), claudeCodeSystemPrompt)

	req, err := http.NewRequest(http.MethodPost, testClaudeAPIURL, nil)
	require.NoError(t, err)
	applyClaudeAccountTestHeaders(req, account, "test-oauth-token")
	require.Equal(t, "Bearer test-oauth-token", req.Header.Get("Authorization"))
	require.Empty(t, req.Header.Get("x-api-key"))
	require.Equal(t, claude.DefaultBetaHeader, req.Header.Get("anthropic-beta"))
	for key, value := range claude.DefaultHeaders {
		require.Equal(t, value, req.Header.Get(key))
	}
}

func TestAccountTestService_ClaudeConnectionTest_OfficialVsRelayEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)
	makeOKStream := func() *http.Response {
		sse := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
	}

	t.Run("official api key sends standard probe without claude code identity", func(t *testing.T) {
		account := &Account{
			ID:          101,
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  "test-official-key",
				"base_url": "https://api.anthropic.com",
			},
		}
		upstream := &anthropicHTTPUpstreamRecorder{resp: makeOKStream()}
		svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/101/test", nil)

		require.NoError(t, svc.testClaudeAccountConnection(c, account, "claude-sonnet-4-6", ""))
		require.Contains(t, rec.Body.String(), `"success":true`)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, "https://api.anthropic.com/v1/messages?beta=true", upstream.lastReq.URL.String())
		require.Equal(t, "test-official-key", upstream.lastReq.Header.Get("x-api-key"))
		require.Empty(t, upstream.lastReq.Header.Get("anthropic-beta"))
		require.Empty(t, upstream.lastReq.Header.Get("X-App"))
		require.NotContains(t, upstream.lastReq.Header.Get("User-Agent"), "claude-cli")
		require.NotContains(t, string(upstream.lastBody), claudeCodeSystemPrompt)
		require.NotContains(t, string(upstream.lastBody), "cache_control")
		require.NotContains(t, string(upstream.lastBody), "metadata")
	})

	t.Run("third party relay api key preserves claude code probe", func(t *testing.T) {
		account := &Account{
			ID:          102,
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  "test-relay-key",
				"base_url": "https://cc-relay.example.com",
			},
		}
		upstream := &anthropicHTTPUpstreamRecorder{resp: makeOKStream()}
		svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/accounts/102/test", nil)

		require.NoError(t, svc.testClaudeAccountConnection(c, account, "claude-sonnet-4-6", ""))
		require.Contains(t, rec.Body.String(), `"success":true`)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, "https://cc-relay.example.com/v1/messages?beta=true", upstream.lastReq.URL.String())
		require.Equal(t, "test-relay-key", upstream.lastReq.Header.Get("x-api-key"))
		require.Equal(t, claude.APIKeyBetaHeader, upstream.lastReq.Header.Get("anthropic-beta"))
		require.Equal(t, "cli", upstream.lastReq.Header.Get("X-App"))
		require.Contains(t, upstream.lastReq.Header.Get("User-Agent"), "claude-cli/")
		require.Contains(t, string(upstream.lastBody), claudeCodeSystemPrompt)

		var decoded map[string]any
		require.NoError(t, json.Unmarshal(upstream.lastBody, &decoded))
		require.True(t, NewClaudeCodeValidator().Validate(upstream.lastReq, decoded))
	})
}
