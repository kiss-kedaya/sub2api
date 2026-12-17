//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestForwardAsChatCompletions_SessionHeaderFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeStreamResp := func() *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(namespaceToolAnthropicStream())),
		}
	}

	forward := func(keyID int64, conversation, claudeSession string, body []byte, passthrough bool) string {
		t.Helper()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
		if keyID > 0 {
			c.Set("api_key", &APIKey{
				ID:    keyID,
				Group: &Group{ID: 1, Platform: PlatformAnthropic, CrossProtocolConversionEnabled: true},
			})
		} else {
			c.Set("api_key", &APIKey{
				ID:    0,
				Group: &Group{ID: 1, Platform: PlatformAnthropic, CrossProtocolConversionEnabled: true},
			})
		}
		if conversation != "" {
			c.Request.Header.Set("X-Conversation-ID", conversation)
		}
		if claudeSession != "" {
			c.Request.Header.Set("X-Claude-Code-Session-Id", claudeSession)
		}
		c.Request.Header.Set("X-Conversation-Request-ID", "request-only")

		upstream := &anthropicHTTPUpstreamRecorder{resp: makeStreamResp()}
		svc := &GatewayService{cfg: &config.Config{}, httpUpstream: upstream}
		var extra map[string]any
		if passthrough {
			extra = map[string]any{"anthropic_passthrough": true}
		}
		account := &Account{
			ID:          1,
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-anthropic-key"},
			Extra:       extra,
		}
		_, err := svc.ForwardAsChatCompletions(context.Background(), c, account, body, nil)
		require.NoError(t, err)
		return gjson.GetBytes(upstream.lastBody, "metadata.user_id").String()
	}

	body := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}],"stream":true}`)
	first := forward(1, "conversation-a", "", body, false)
	require.NotEmpty(t, first)
	require.Equal(t, first, forward(1, "conversation-a", "", body, false))
	require.NotContains(t, first, "conversation-a")
	parsed := ParseMetadataUserID(first)
	require.NotNil(t, parsed)
	require.True(t, parsed.IsNewFormat)

	next := ParseMetadataUserID(forward(1, "conversation-b", "", body, false))
	require.NotNil(t, next)
	require.Equal(t, parsed.DeviceID, next.DeviceID)
	require.NotEqual(t, parsed.SessionID, next.SessionID)

	other := ParseMetadataUserID(forward(2, "conversation-a", "", body, false))
	require.NotNil(t, other)
	require.NotEqual(t, parsed.DeviceID, other.DeviceID)
	require.NotEqual(t, parsed.SessionID, other.SessionID)

	// Guard rails: missing keyID, missing session header, explicit X-Claude-Code-Session-Id, or anthropic_passthrough=true.
	require.Empty(t, forward(0, "conversation-a", "", body, false))
	require.Empty(t, forward(1, "", "", body, false))
	require.Empty(t, forward(1, "conversation-a", "11111111-2222-4333-8444-555555555555", body, false))
	require.Empty(t, forward(1, "conversation-a", "", body, true), "anthropic_passthrough=true must never inject metadata.user_id")

	// Explicit metadata.user_id from client payload is preserved over header fallback.
	const clientUserID = `{"device_id":"abc","session_id":"11111111-2222-4333-8444-555555555555"}`
	withClientMeta := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}],"stream":true,"metadata":{"user_id":"{\"device_id\":\"abc\",\"session_id\":\"11111111-2222-4333-8444-555555555555\"}"}}`)
	require.Equal(t, clientUserID, forward(1, "conversation-a", "", withClientMeta, false))
}
