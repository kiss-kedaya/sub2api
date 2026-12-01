//go:build unit

package service

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestHoistAnthropicSystemRoleMessages_NoOpFastPathAndZeroAllocs(t *testing.T) {
	body := []byte(`{"model":"claude-opus-5-5","system":[{"type":"text","text":"You are Claude."}],"messages":[{"role":"user","content":"tell me about system role"},{"role":"assistant","content":"sure, system works like this"}]}`)
	orig := append([]byte(nil), body...)

	out, changed := hoistAnthropicSystemRoleMessages(body, "")
	require.False(t, changed)
	require.Equal(t, orig, out)
	require.Equal(t, orig, body, "must never mutate input slice in place")

	if !raceDetectorEnabled() {
		allocs := testing.AllocsPerRun(200, func() {
			_, _ = hoistAnthropicSystemRoleMessages(body, "")
		})
		require.Zero(t, allocs, "fast path without role=system must allocate zero bytes")
	}
}

func TestHoistAnthropicSystemRoleMessages_TopLevelSystemMergeVariants(t *testing.T) {
	t.Run("no top-level system creates array and preserves message order", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"system","content":"Rule 1"},{"role":"user","content":"hi"},{"role":"system","content":[{"type":"text","text":"Rule 2"},{"type":"text","text":""},{"type":"input_text","text":"Rule 3"}]},{"role":"assistant","content":"ok"}]}`)
		orig := append([]byte(nil), body...)

		out, changed := hoistAnthropicSystemRoleMessages(body, "")
		require.True(t, changed)
		require.Equal(t, orig, body, "must not mutate original slice")

		sys := gjson.GetBytes(out, "system").Array()
		require.Len(t, sys, 3)
		require.Equal(t, "text", sys[0].Get("type").String())
		require.Equal(t, "Rule 1", sys[0].Get("text").String())
		require.Equal(t, "Rule 2", sys[1].Get("text").String())
		require.Equal(t, "text", sys[2].Get("type").String())
		require.Equal(t, "Rule 3", sys[2].Get("text").String())

		msgs := gjson.GetBytes(out, "messages").Array()
		require.Len(t, msgs, 2)
		require.Equal(t, "user", msgs[0].Get("role").String())
		require.Equal(t, "assistant", msgs[1].Get("role").String())

		// Idempotent on second call.
		out2, changed2 := hoistAnthropicSystemRoleMessages(out, "")
		require.False(t, changed2)
		require.Equal(t, out, out2)
	})

	t.Run("string top-level system preserved first and hoisted blocks appended", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5-5","system":"Base prompt","messages":[{"role":"system","content":"Extra rule"},{"role":"user","content":"hi"}]}`)
		out, changed := hoistAnthropicSystemRoleMessages(body, "")
		require.True(t, changed)

		sys := gjson.GetBytes(out, "system").Array()
		require.Len(t, sys, 2)
		require.Equal(t, "Base prompt", sys[0].Get("text").String())
		require.Equal(t, "Extra rule", sys[1].Get("text").String())
		require.Len(t, gjson.GetBytes(out, "messages").Array(), 1)
	})

	t.Run("array top-level system preserves billing header and cache prefix verbatim", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5-5","system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.332;"},{"type":"text","text":"Base prompt","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"u1"},{"role":"system","content":"Mid reminder","cache_control":{"type":"ephemeral"}},{"role":"assistant","content":"a1"}]}`)
		out, changed := hoistAnthropicSystemRoleMessages(body, "")
		require.True(t, changed)

		sys := gjson.GetBytes(out, "system").Array()
		require.Len(t, sys, 3)
		require.Equal(t, "x-anthropic-billing-header: cc_version=2.1.332;", sys[0].Get("text").String())
		require.Equal(t, "Base prompt", sys[1].Get("text").String())
		require.Equal(t, "ephemeral", sys[1].Get("cache_control.type").String())
		require.Equal(t, "Mid reminder", sys[2].Get("text").String())
		require.Equal(t, "ephemeral", sys[2].Get("cache_control.type").String())

		msgs := gjson.GetBytes(out, "messages").Array()
		require.Len(t, msgs, 2)
		require.Equal(t, "user", msgs[0].Get("role").String())
		require.Equal(t, "assistant", msgs[1].Get("role").String())
	})

	t.Run("empty system messages are dropped without adding empty top-level system", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"system","content":""},{"role":"system","content":null},{"role":"system","content":[]},{"role":"system","content":[{"type":"text","text":""}]},{"role":"system"},{"role":"user","content":"hello"}]}`)
		out, changed := hoistAnthropicSystemRoleMessages(body, "")
		require.True(t, changed)
		require.False(t, gjson.GetBytes(out, "system").Exists())
		msgs := gjson.GetBytes(out, "messages").Array()
		require.Len(t, msgs, 1)
		require.Equal(t, "user", msgs[0].Get("role").String())
	})
}

func TestHoistAnthropicSystemRoleMessages_PreservesBetaOutputConfigAndNonText(t *testing.T) {
	t.Run("beta authorized output_config system message stays in messages", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5","messages":[{"role":"system","content":[],"output_config":{"effort":"high"}},{"role":"system","content":"Plain system"},{"role":"user","content":"hi"}]}`)
		out, changed := hoistAnthropicSystemRoleMessages(body, "oauth-2025-04-20,"+claude.BetaMidConversationOutputConfig)
		require.True(t, changed)

		msgs := gjson.GetBytes(out, "messages").Array()
		require.Len(t, msgs, 2)
		require.Equal(t, "system", msgs[0].Get("role").String())
		require.Equal(t, "high", msgs[0].Get("output_config.effort").String())
		require.Equal(t, "user", msgs[1].Get("role").String())

		sys := gjson.GetBytes(out, "system").Array()
		require.Len(t, sys, 1)
		require.Equal(t, "Plain system", sys[0].Get("text").String())
	})

	t.Run("non-text system message is left untouched rather than silently dropped", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5","messages":[{"role":"system","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]},{"role":"user","content":"hi"}]}`)
		out, changed := hoistAnthropicSystemRoleMessages(body, "")
		require.False(t, changed)
		require.Equal(t, body, out)
	})
}

func TestHoistAnthropicSystemRoleMessages_EscapedAndBOMAndCacheControl(t *testing.T) {
	t.Run("unicode escaped role and UTF-8 BOM are detected and hoisted", func(t *testing.T) {
		body := append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"model":"claude-opus-5-5","messages":[{"\u0072ole":"\u0073ystem","content":"Escaped rule"},{"role":"SYSTEM","content":"Upper rule"},{"role":"user","content":"hi"}]}`)...)
		out, changed := hoistAnthropicSystemRoleMessages(body, "")
		require.True(t, changed)

		sys := gjson.GetBytes(out, "system").Array()
		require.Len(t, sys, 2)
		require.Equal(t, "Escaped rule", sys[0].Get("text").String())
		require.Equal(t, "Upper rule", sys[1].Get("text").String())
		require.Len(t, gjson.GetBytes(out, "messages").Array(), 1)
	})

	t.Run("array content inherits message-level cache_control on last block when absent", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"system","content":[{"type":"text","text":"part 1"},{"type":"text","text":"part 2"}],"cache_control":{"type":"ephemeral","ttl":"5m"}},{"role":"user","content":"hi"}]}`)
		out, changed := hoistAnthropicSystemRoleMessages(body, "")
		require.True(t, changed)

		sys := gjson.GetBytes(out, "system").Array()
		require.Len(t, sys, 2)
		require.False(t, sys[0].Get("cache_control").Exists())
		require.Equal(t, "5m", sys[1].Get("cache_control.ttl").String())
	})
}

func TestBuildUpstreamRequests_HoistSystemRoleMessagesEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("direct APIKey buildUpstreamRequest hoists system role and keeps TTL order valid", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		account := &Account{
			ID:       702,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-anthropic-key",
				"base_url": "https://api.anthropic.com",
			},
			Status:      StatusActive,
			Schedulable: true,
		}
		// Hoisting the 5m system message ahead of the 1h user message must also
		// normalize TTL order so upstream does not reject 5m-before-1h.
		body := []byte(`{"model":"claude-opus-5-5","messages":[` +
			`{"role":"system","content":"Be concise.","cache_control":{"type":"ephemeral","ttl":"5m"}},` +
			`{"role":"user","content":[{"type":"text","text":"hello","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`)

		svc := &GatewayService{cfg: &config.Config{}}
		req, wireBody, err := svc.buildUpstreamRequest(
			context.Background(), c, account, body,
			"test-anthropic-key", "apikey", "claude-opus-5-5", false, false,
		)
		require.NoError(t, err)
		outBody := readUpstreamBodyForTest(t, req)
		require.Equal(t, outBody, wireBody)

		msgs := gjson.GetBytes(outBody, "messages").Array()
		require.Len(t, msgs, 1)
		require.Equal(t, "user", msgs[0].Get("role").String())

		sys := gjson.GetBytes(outBody, "system").Array()
		require.Len(t, sys, 1)
		require.Equal(t, "Be concise.", sys[0].Get("text").String())
		// After normalizeCacheControlTTLOrder, earlier 5m block promoted to 1h
		// ahead of the trailing 1h breakpoint so tools -> system -> messages stays valid.
		require.Equal(t, "1h", sys[0].Get("cache_control.ttl").String())
		require.Equal(t, "1h", msgs[0].Get("content.0.cache_control.ttl").String())
	})

	t.Run("passthrough APIKey path hoists system role when non-output_config", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		body := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"system","content":"Top rule"},{"role":"user","content":"hi"}]}`)
		svc := &GatewayService{cfg: &config.Config{}}
		req, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(
			context.Background(), c, newAnthropicAPIKeyPassthroughAccountForBetaTest(), body, "test-token",
		)
		require.NoError(t, err)

		outBody := readUpstreamBodyForTest(t, req)
		require.Len(t, gjson.GetBytes(outBody, "messages").Array(), 1)
		require.Equal(t, "user", gjson.GetBytes(outBody, "messages.0.role").String())
		require.Equal(t, "Top rule", gjson.GetBytes(outBody, "system.0.text").String())
	})

	t.Run("count_tokens path hoists system role symmetrically", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", nil)

		account := &Account{
			ID:       702,
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-anthropic-key",
				"base_url": "https://api.anthropic.com",
			},
			Status:      StatusActive,
			Schedulable: true,
		}
		body := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"system","content":"Count me"},{"role":"user","content":"hi"}]}`)
		svc := &GatewayService{cfg: &config.Config{}}
		req, _, err := svc.buildCountTokensRequest(
			context.Background(), c, account, body,
			"test-anthropic-key", "apikey", "claude-opus-5-5", false,
		)
		require.NoError(t, err)

		outBody := readUpstreamBodyForTest(t, req)
		require.Len(t, gjson.GetBytes(outBody, "messages").Array(), 1)
		require.Equal(t, "Count me", gjson.GetBytes(outBody, "system.0.text").String())
	})

	t.Run("Bedrock PrepareBedrockRequestBody hoists system role", func(t *testing.T) {
		body := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"system","content":"Bedrock rule"},{"role":"user","content":"hi"}]}`)
		out, err := PrepareBedrockRequestBody(body, "claude-opus-5-5", "")
		require.NoError(t, err)
		require.Len(t, gjson.GetBytes(out, "messages").Array(), 1)
		require.Equal(t, "Bedrock rule", gjson.GetBytes(out, "system.0.text").String())
	})

	t.Run("native Anthropic path hoists system role", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		account := &Account{
			ID:       901,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key": "test-native-key",
			},
			Status:      StatusActive,
			Schedulable: true,
		}
		body := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"system","content":"Native rule"},{"role":"user","content":"hi"}]}`)
		svc := &OpenAIGatewayService{}
		req, _, err := svc.buildNativeAnthropicUpstreamRequest(
			context.Background(), c, account, body, "test-native-key", "https://api.example.com/v1/messages",
		)
		require.NoError(t, err)

		outBody := readUpstreamBodyForTest(t, req)
		require.Len(t, gjson.GetBytes(outBody, "messages").Array(), 1)
		require.Equal(t, "Native rule", gjson.GetBytes(outBody, "system.0.text").String())
		require.True(t, bytes.Contains(outBody, []byte(`"Native rule"`)))
	})
}
