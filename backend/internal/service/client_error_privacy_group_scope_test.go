package service

import (
	"context"
	"encoding/json"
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

func TestAPIKeyAuthSnapshotRedactUpstreamErrorsRoundTripAndLegacyFallback(t *testing.T) {
	roundTrip := func(platform string, enabled bool) *APIKey {
		t.Helper()
		groupID := int64(71)
		apiKey := &APIKey{
			ID: 91, UserID: 41, GroupID: &groupID, Key: "test-key-redact-roundtrip", Status: StatusActive,
			User: &User{ID: 41, Status: StatusActive},
			Group: &Group{
				ID: groupID, Name: "redact-policy", Platform: platform, Status: StatusActive,
				Hydrated: true, RedactUpstreamErrors: enabled,
			},
		}
		payload, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: (&APIKeyService{}).snapshotFromAPIKey(context.Background(), apiKey)})
		require.NoError(t, err)
		var cached APIKeyAuthCacheEntry
		require.NoError(t, json.Unmarshal(payload, &cached))
		materialized, used, err := (&APIKeyService{}).applyAuthCacheEntry("test-key-redact-roundtrip", &cached)
		require.NoError(t, err)
		require.True(t, used)
		require.NotNil(t, materialized.Group)
		return materialized
	}

	for _, tc := range []struct {
		platform string
		enabled  bool
	}{
		{PlatformOpenAI, true},
		{PlatformOpenAI, false},
		{PlatformAnthropic, false},
		{PlatformAnthropic, true},
		{PlatformGemini, false},
		{PlatformGemini, true},
	} {
		got := roundTrip(tc.platform, tc.enabled)
		require.Equal(t, tc.enabled, got.Group.RedactUpstreamErrors, "platform=%s enabled=%v", tc.platform, tc.enabled)
	}

	// Legacy snapshots written by older binaries omit redact_upstream_errors:
	// OpenAI groups must fall back to true while non-OpenAI groups fall back to false.
	for _, tc := range []struct {
		platform string
		want     bool
	}{
		{PlatformOpenAI, true},
		{PlatformAnthropic, false},
		{PlatformGemini, false},
	} {
		groupID := int64(72)
		apiKey := &APIKey{
			ID: 92, UserID: 41, GroupID: &groupID, Key: "test-key-redact-legacy", Status: StatusActive,
			User: &User{ID: 41, Status: StatusActive},
			Group: &Group{
				ID: groupID, Name: "redact-legacy", Platform: tc.platform, Status: StatusActive,
				Hydrated: true, RedactUpstreamErrors: !tc.want,
			},
		}
		payload, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: (&APIKeyService{}).snapshotFromAPIKey(context.Background(), apiKey)})
		require.NoError(t, err)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(payload, &raw))
		snap, ok := raw["snapshot"].(map[string]any)
		require.True(t, ok)
		grp, ok := snap["group"].(map[string]any)
		require.True(t, ok)
		delete(grp, "redact_upstream_errors")
		legacyBytes, err := json.Marshal(raw)
		require.NoError(t, err)

		var cached APIKeyAuthCacheEntry
		require.NoError(t, json.Unmarshal(legacyBytes, &cached))
		materialized, used, err := (&APIKeyService{}).applyAuthCacheEntry("test-key-redact-legacy", &cached)
		require.NoError(t, err)
		require.True(t, used)
		require.Equal(t, tc.want, materialized.Group.RedactUpstreamErrors, "legacy platform=%s", tc.platform)
	}
}

func TestImagesCompactAndSynthesizedFailedHonorGroupRedaction(t *testing.T) {
	newCtx := func(redact bool) (*gin.Context, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
			ID: 9, Platform: PlatformAnthropic, RedactUpstreamErrors: redact,
		}))
		c.Request = req
		return c, rec
	}

	const rawMsg = `upstream https://private-relay.example.test/v1 failed`
	rawBody := []byte(`{"error":{"type":"invalid_request_error","message":"` + rawMsg + `"}}`)

	// 1. OpenAI Images HTTP & stream error writers
	upErr := openAIImagesUpstreamErrorFromHTTP(http.StatusBadRequest, nil, rawBody)
	require.NotContains(t, upErr.clientMessage(), "private-relay.example.test")

	cOff, recOff := newCtx(false)
	require.True(t, writeOpenAIImagesUpstreamErrorResponse(cOff, upErr))
	require.Contains(t, recOff.Body.String(), "private-relay.example.test")
	require.Contains(t, string(buildOpenAIImagesStreamErrorBodyFromUpstreamForContext(cOff, upErr)), "private-relay.example.test")

	cOn, recOn := newCtx(true)
	require.True(t, writeOpenAIImagesUpstreamErrorResponse(cOn, upErr))
	require.NotContains(t, recOn.Body.String(), "private-relay.example.test")
	require.NotContains(t, string(buildOpenAIImagesStreamErrorBodyFromUpstreamForContext(cOn, upErr)), "private-relay.example.test")

	// 2. Compact SSE failure path
	cCompactOff, recCompactOff := newCtx(false)
	writeOpenAICompactSSEFailure(cCompactOff, http.StatusBadRequest, rawBody)
	require.Contains(t, recCompactOff.Body.String(), "private-relay.example.test")

	cCompactOn, recCompactOn := newCtx(true)
	writeOpenAICompactSSEFailure(cCompactOn, http.StatusBadRequest, rawBody)
	require.NotContains(t, recCompactOn.Body.String(), "private-relay.example.test")

	// 3. Synthesized response.failed SSE frame
	wireOff := buildOpenAIResponseFailedSSEForContext(cOff, "resp_1", "gpt-5", rawBody, "")
	require.Contains(t, wireOff, "private-relay.example.test")

	wireOn := buildOpenAIResponseFailedSSEForContext(cOn, "resp_1", "gpt-5", rawBody, "")
	require.NotContains(t, wireOn, "private-relay.example.test")
}
