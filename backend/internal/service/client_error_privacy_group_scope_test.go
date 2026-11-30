package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestContextShouldRedactUpstreamErrorsRespectsGroupPolicyAndFailsClosed(t *testing.T) {
	// No group bound -> fail closed (true).
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	require.True(t, ContextShouldRedactUpstreamErrors(c))

	// Anthropic group (default false) -> skip redaction.
	anthropicGroup := &Group{ID: 10, Platform: PlatformAnthropic, RedactUpstreamErrors: false}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, anthropicGroup))
	require.False(t, ContextShouldRedactUpstreamErrors(c))

	// OpenAI group (default true) -> redact enabled.
	openAIGroup := &Group{ID: 11, Platform: PlatformOpenAI, RedactUpstreamErrors: true}
	c.Request = c.Request.WithContext(context.WithValue(context.Background(), ctxkey.Group, openAIGroup))
	require.True(t, ContextShouldRedactUpstreamErrors(c))

	// Fallback to api_key.Group when ctxkey.Group is absent.
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c2.Set("api_key", &APIKey{Group: &Group{ID: 12, Platform: PlatformGemini, RedactUpstreamErrors: false}})
	require.False(t, ContextShouldRedactUpstreamErrors(c2))
}

func TestAnthropicErrorBoundaryHonorsGroupRedactUpstreamErrorsToggle(t *testing.T) {
	const bodyWithPrivateHost = `{"type":"error","error":{"type":"invalid_request_error","message":"messages.0.foo_unknown_field: Extra inputs are not permitted; upstream https://private-relay.example.test/v1; see https://platform.claude.com/docs/en/build-with-claude/extended-thinking"}}`

	t.Run("disabled_for_anthropic_group_preserves_body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
			ID: 1, Platform: PlatformAnthropic, RedactUpstreamErrors: false,
		}))
		c.Request = req
		svc := &GatewayService{}
		resp := &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(bodyWithPrivateHost))}
		_, err := svc.handleErrorResponse(req.Context(), resp, c, &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeAPIKey})
		require.Error(t, err)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, bodyWithPrivateHost, rec.Body.String())
	})

	t.Run("enabled_for_group_redacts_private_url_but_keeps_claude_docs_and_json_paths", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
			ID: 2, Platform: PlatformOpenAI, RedactUpstreamErrors: true,
		}))
		c.Request = req
		svc := &GatewayService{}
		resp := &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(bodyWithPrivateHost))}
		_, err := svc.handleErrorResponse(req.Context(), resp, c, &Account{ID: 2, Platform: PlatformAnthropic, Type: AccountTypeAPIKey})
		require.Error(t, err)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.NotContains(t, rec.Body.String(), "private-relay.example.test")
		require.Contains(t, rec.Body.String(), "messages.0.foo_unknown_field: Extra inputs are not permitted")
		require.Contains(t, rec.Body.String(), "https://platform.claude.com/docs/en/build-with-claude/extended-thinking")
	})

	t.Run("financial_errors_stay_shielded_even_when_redaction_disabled", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
			ID: 3, Platform: PlatformAnthropic, RedactUpstreamErrors: false,
		}))
		c.Request = req
		status, errType, _, msg := WrapUpstreamErrorForClientWithContext(c, http.StatusPaymentRequired, []byte(`{"error":{"message":"Your credit balance is too low to access the Anthropic API"}}`))
		require.Equal(t, http.StatusBadGateway, status)
		require.Equal(t, "upstream_error", errType)
		require.Equal(t, UpstreamUnavailableMessage, msg)
	})
}
