//go:build unit

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newAnthropicOutboundSessionTestContext(t *testing.T, apiKeyID int64, headers map[string]string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	for k, v := range headers {
		c.Request.Header.Set(k, v)
	}
	if apiKeyID > 0 {
		c.Set("api_key", &APIKey{ID: apiKeyID})
	}
	return c
}

func newSub2APIAnthropicAccount(platform string, passthrough bool) *Account {
	extra := map[string]any{
		UpstreamBillingProbeExtraKey: map[string]any{
			"status":        UpstreamBillingProbeStatusOK,
			"upstream_kind": UpstreamKindSub2API,
		},
	}
	if passthrough {
		extra["anthropic_passthrough"] = true
	}
	return &Account{
		ID:          35073,
		Platform:    platform,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://relay.example.com", "api_key": "test-upstream-key"},
		Extra:       extra,
	}
}

func TestAnthropicSub2APIOutboundSessionHeaders_PropagatesAcrossAllNativeBuilders(t *testing.T) {
	gwSvc := &GatewayService{cfg: &config.Config{}}
	openAISvc := newOutboundSessionTestService()
	body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`)

	inboundHeaders := []string{
		openCodeSessionIDHeader,     // X-Session-Id
		"session_id",                // session_id
		"session-id",                // session-id
		openCodeNativeSessionHeader, // X-OpenCode-Session
	}

	for _, hdr := range inboundHeaders {
		t.Run("native_anthropic_"+hdr, func(t *testing.T) {
			acc := newSub2APIAnthropicAccount(PlatformOpenAI, false)
			c := newAnthropicOutboundSessionTestContext(t, 77, map[string]string{hdr: "private-ai-sdk-sess-1"})
			req, wireBody, err := openAISvc.buildNativeAnthropicUpstreamRequest(
				context.Background(), c, acc, body, "test-upstream-key", "https://relay.example.com/v1/messages",
			)
			require.NoError(t, err)
			require.NotEmpty(t, wireBody)

			want := isolateOpenAISessionID(77, "private-ai-sdk-sess-1")
			require.Equal(t, want, getHeaderRaw(req.Header, openCodeSessionIDHeader))
			require.NotContains(t, getHeaderRaw(req.Header, openCodeSessionIDHeader), "private-ai-sdk-sess-1")
			require.Empty(t, getHeaderRaw(req.Header, claudeCodeSessionHeader), "must not spoof X-Claude-Code-Session-Id")
			require.Empty(t, getHeaderRaw(req.Header, openCodeNativeSessionHeader))
		})

		t.Run("anthropic_passthrough_"+hdr, func(t *testing.T) {
			acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
			c := newAnthropicOutboundSessionTestContext(t, 77, map[string]string{hdr: "private-ai-sdk-sess-1"})
			req, wireBody, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(
				context.Background(), c, acc, body, "test-upstream-key",
			)
			require.NoError(t, err)
			require.Equal(t, string(body), string(wireBody), "anthropic_passthrough=true must keep body bytes verbatim")

			want := isolateOpenAISessionID(77, "private-ai-sdk-sess-1")
			require.Equal(t, want, getHeaderRaw(req.Header, openCodeSessionIDHeader))
			require.NotContains(t, getHeaderRaw(req.Header, openCodeSessionIDHeader), "private-ai-sdk-sess-1")
			require.Empty(t, getHeaderRaw(req.Header, claudeCodeSessionHeader))
		})

		t.Run("anthropic_standard_apikey_"+hdr, func(t *testing.T) {
			acc := newSub2APIAnthropicAccount(PlatformAnthropic, false)
			c := newAnthropicOutboundSessionTestContext(t, 77, map[string]string{hdr: "private-ai-sdk-sess-1"})
			req, _, err := gwSvc.buildUpstreamRequest(
				context.Background(), c, acc, body, "test-upstream-key", "apikey", "claude-sonnet-4-5", false, false,
			)
			require.NoError(t, err)

			want := isolateOpenAISessionID(77, "private-ai-sdk-sess-1")
			require.Equal(t, want, getHeaderRaw(req.Header, openCodeSessionIDHeader))
			require.Empty(t, getHeaderRaw(req.Header, claudeCodeSessionHeader))
		})
	}

	t.Run("tenant isolation across API keys", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		c1 := newAnthropicOutboundSessionTestContext(t, 101, map[string]string{openCodeSessionIDHeader: "shared-thread"})
		c2 := newAnthropicOutboundSessionTestContext(t, 202, map[string]string{openCodeSessionIDHeader: "shared-thread"})

		req1, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c1, acc, body, "test-upstream-key")
		require.NoError(t, err)
		req2, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c2, acc, body, "test-upstream-key")
		require.NoError(t, err)

		require.NotEmpty(t, getHeaderRaw(req1.Header, openCodeSessionIDHeader))
		require.NotEqual(t, getHeaderRaw(req1.Header, openCodeSessionIDHeader), getHeaderRaw(req2.Header, openCodeSessionIDHeader))
	})
}

func TestAnthropicSub2APIOutboundSessionHeaders_HeaderlessSlidingBreakpointsAndGuards(t *testing.T) {
	gwSvc := &GatewayService{cfg: &config.Config{}}
	openAISvc := newOutboundSessionTestService()

	turn1 := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"system":"You are helpful.","messages":[{"role":"user","content":[{"type":"text","text":"Fix bug X","cache_control":{"type":"ephemeral"}}]}]}`)
	turn2 := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"system":"You are helpful.","messages":[{"role":"user","content":[{"type":"text","text":"Fix bug X"}]},{"role":"assistant","content":[{"type":"text","text":"Checking...","cache_control":{"type":"ephemeral"}}]},{"role":"user","content":[{"type":"text","text":"Run tests","cache_control":{"type":"ephemeral"}}]}]}`)
	turn3 := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"system":"You are helpful.","messages":[{"role":"user","content":"Fix bug X"},{"role":"assistant","content":"Checking..."},{"role":"user","content":"Run tests"},{"role":"assistant","content":[{"type":"text","text":"Done","cache_control":{"type":"ephemeral"}}]},{"role":"user","content":[{"type":"text","text":"Ship it","cache_control":{"type":"ephemeral"}}]}]}`)

	t.Run("headerless sliding cache_control produces identical X-Session-Id across turns", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		c1 := newAnthropicOutboundSessionTestContext(t, 501, nil)
		c2 := newAnthropicOutboundSessionTestContext(t, 501, nil)
		c3 := newAnthropicOutboundSessionTestContext(t, 501, nil)
		cOther := newAnthropicOutboundSessionTestContext(t, 502, nil)

		r1, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c1, acc, turn1, "test-upstream-key")
		require.NoError(t, err)
		r2, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c2, acc, turn2, "test-upstream-key")
		require.NoError(t, err)
		r3, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c3, acc, turn3, "test-upstream-key")
		require.NoError(t, err)
		rOther, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), cOther, acc, turn1, "test-upstream-key")
		require.NoError(t, err)

		s1 := getHeaderRaw(r1.Header, openCodeSessionIDHeader)
		require.NotEmpty(t, s1)
		require.Equal(t, s1, getHeaderRaw(r2.Header, openCodeSessionIDHeader))
		require.Equal(t, s1, getHeaderRaw(r3.Header, openCodeSessionIDHeader))
		require.NotEqual(t, s1, getHeaderRaw(rOther.Header, openCodeSessionIDHeader))
	})

	t.Run("system-only empty messages does not synthesize tenant-wide session header", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		emptyBody := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"system":"Shared system","messages":[]}`)
		c := newAnthropicOutboundSessionTestContext(t, 501, nil)
		req, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, emptyBody, "test-upstream-key")
		require.NoError(t, err)
		require.Empty(t, getHeaderRaw(req.Header, openCodeSessionIDHeader))
	})

	t.Run("existing X-Claude-Code-Session-Id is preserved without injecting X-Session-Id", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		c := newAnthropicOutboundSessionTestContext(t, 501, map[string]string{
			claudeCodeSessionHeader: "11111111-2222-4333-8444-555555555555",
			openCodeSessionIDHeader: "ignored-secondary",
		})
		req, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, turn1, "test-upstream-key")
		require.NoError(t, err)
		require.Equal(t, "11111111-2222-4333-8444-555555555555", getHeaderRaw(req.Header, claudeCodeSessionHeader))
		require.Empty(t, getHeaderRaw(req.Header, openCodeSessionIDHeader))
	})

	t.Run("existing valid metadata.user_id session UUID skips X-Session-Id injection", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		metaUID := "user_" + strings.Repeat("a", 64) + "_account__session_11111111-2222-4333-8444-555555555555"
		bodyWithMeta := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"metadata":{"user_id":"` + metaUID + `"},"messages":[{"role":"user","content":"hi"}]}`)
		c := newAnthropicOutboundSessionTestContext(t, 501, map[string]string{openCodeSessionIDHeader: "client-sess"})
		req, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, bodyWithMeta, "test-upstream-key")
		require.NoError(t, err)
		require.Empty(t, getHeaderRaw(req.Header, openCodeSessionIDHeader))
	})

	t.Run("non-sub2api upstream never receives injected X-Session-Id", func(t *testing.T) {
		officialAcc := &Account{
			ID:          99,
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"base_url": "https://api.anthropic.com", "api_key": "test-official-key"},
			Extra:       map[string]any{"anthropic_passthrough": true},
		}
		nativeOfficialAcc := &Account{
			ID:          100,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"base_url": "https://strict-thirdparty.example.com", "api_key": "test-official-key"},
		}
		c := newAnthropicOutboundSessionTestContext(t, 501, map[string]string{
			openCodeSessionIDHeader:     "private-sess",
			openCodeNativeSessionHeader: "private-oc",
		})

		reqPass, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, officialAcc, turn1, "test-official-key")
		require.NoError(t, err)
		require.Empty(t, getHeaderRaw(reqPass.Header, openCodeSessionIDHeader))
		require.Empty(t, getHeaderRaw(reqPass.Header, openCodeNativeSessionHeader))

		reqNative, _, err := openAISvc.buildNativeAnthropicUpstreamRequest(context.Background(), c, nativeOfficialAcc, turn1, "test-official-key", "https://strict-thirdparty.example.com/v1/messages")
		require.NoError(t, err)
		require.Empty(t, getHeaderRaw(reqNative.Header, openCodeSessionIDHeader))
		require.Empty(t, getHeaderRaw(reqNative.Header, openCodeNativeSessionHeader))
	})

	t.Run("account header override wins over injected X-Session-Id", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		acc.Credentials[credKeyHeaderOverrideEnabled] = true
		acc.Credentials[credKeyHeaderOverrides] = map[string]any{
			"X-Session-Id": "admin-pinned-session",
		}
		c := newAnthropicOutboundSessionTestContext(t, 501, map[string]string{openCodeSessionIDHeader: "client-sess"})
		req, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, turn1, "test-upstream-key")
		require.NoError(t, err)
		require.Equal(t, "admin-pinned-session", getHeaderRaw(req.Header, openCodeSessionIDHeader))
	})

	t.Run("account session-id header override suppresses competing X-Session-Id injection", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		acc.Credentials[credKeyHeaderOverrideEnabled] = true
		acc.Credentials[credKeyHeaderOverrides] = map[string]any{
			"session-id": "admin-pinned-dash-session",
		}
		c := newAnthropicOutboundSessionTestContext(t, 501, map[string]string{openCodeSessionIDHeader: "client-sess"})
		req, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, turn1, "test-upstream-key")
		require.NoError(t, err)
		require.Empty(t, getHeaderRaw(req.Header, openCodeSessionIDHeader), "must not inject higher-priority X-Session-Id when admin pinned session-id")
		require.Equal(t, "admin-pinned-dash-session", getHeaderRaw(req.Header, "session-id"))
	})

	t.Run("OAuth account never receives injected X-Session-Id", func(t *testing.T) {
		oauthAcc := &Account{
			ID:       55,
			Platform: PlatformAnthropic,
			Type:     AccountTypeOAuth,
			Extra: map[string]any{
				UpstreamBillingProbeExtraKey: map[string]any{
					"status":        UpstreamBillingProbeStatusOK,
					"upstream_kind": UpstreamKindSub2API,
				},
			},
		}
		c := newAnthropicOutboundSessionTestContext(t, 501, map[string]string{openCodeSessionIDHeader: "client-sess"})
		req, _, err := gwSvc.buildUpstreamRequest(
			context.Background(), c, oauthAcc, turn1, "oauth-token", "oauth", "claude-sonnet-4-5", false, true,
		)
		require.NoError(t, err)
		require.Empty(t, getHeaderRaw(req.Header, openCodeSessionIDHeader))
	})

	t.Run("UTF-8 BOM and [1m] model suffix still derive stable header and honor metadata.user_id", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		bomTurn1 := append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"model":"claude-sonnet-4-5[1m]","max_tokens":64,"system":"You are helpful.","messages":[{"role":"user","content":[{"type":"text","text":"Fix bug X","cache_control":{"type":"ephemeral"}}]}]}`)...)
		c1 := newAnthropicOutboundSessionTestContext(t, 501, nil)
		c2 := newAnthropicOutboundSessionTestContext(t, 501, nil)
		r1, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c1, acc, bomTurn1, "test-upstream-key")
		require.NoError(t, err)
		r2, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c2, acc, turn2, "test-upstream-key")
		require.NoError(t, err)
		require.NotEmpty(t, getHeaderRaw(r1.Header, openCodeSessionIDHeader))
		require.Equal(t, getHeaderRaw(r1.Header, openCodeSessionIDHeader), getHeaderRaw(r2.Header, openCodeSessionIDHeader))

		metaUID := "user_" + strings.Repeat("b", 64) + "_account__session_22222222-3333-4444-8555-666666666666"
		bomMeta := append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"metadata":{"user_id":"`+metaUID+`"},"messages":[{"role":"user","content":"hi"}]}`)...)
		cMeta := newAnthropicOutboundSessionTestContext(t, 501, map[string]string{openCodeSessionIDHeader: "client-sess"})
		rMeta, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), cMeta, acc, bomMeta, "test-upstream-key")
		require.NoError(t, err)
		require.Empty(t, getHeaderRaw(rMeta.Header, openCodeSessionIDHeader))
	})

	t.Run("malformed high-priority session header falls through to valid secondary header", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		c := newAnthropicOutboundSessionTestContext(t, 77, map[string]string{
			"session-id":                "bad\r\ninjected",
			codeBuddyConversationHeader: "valid-conv-fallback",
		})
		req, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, turn1, "test-upstream-key")
		require.NoError(t, err)
		require.Equal(t, isolateOpenAISessionID(77, "valid-conv-fallback"), getHeaderRaw(req.Header, openCodeSessionIDHeader))
	})

	t.Run("messages with only system role and no user message do not synthesize session header", func(t *testing.T) {
		acc := newSub2APIAnthropicAccount(PlatformAnthropic, true)
		sysOnlyMsgs := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"system","content":"only system"}]}`)
		c := newAnthropicOutboundSessionTestContext(t, 501, nil)
		req, _, err := gwSvc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, acc, sysOnlyMsgs, "test-upstream-key")
		require.NoError(t, err)
		require.Empty(t, getHeaderRaw(req.Header, openCodeSessionIDHeader))
	})
}
