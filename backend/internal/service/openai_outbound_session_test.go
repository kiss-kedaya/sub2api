package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newOutboundSessionTestService() *OpenAIGatewayService {
	return &OpenAIGatewayService{
		cfg: &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{Enabled: false},
			},
		},
	}
}

func newOutboundSessionTestContext(t *testing.T, path string, apiKeyID int64, headers map[string]string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	for k, v := range headers {
		c.Request.Header.Set(k, v)
	}
	if apiKeyID > 0 {
		c.Set("api_key", &APIKey{ID: apiKeyID})
	}
	return c
}

func TestOpenAIAPIKeyOutboundSessionHeaders_NormalizesAllInboundHeaders(t *testing.T) {
	svc := newOutboundSessionTestService()
	account := &Account{
		ID:          34763,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://relay.example.com/v1"},
	}
	body := []byte(`{"model":"gpt-5.4","input":[{"role":"user","content":"hello"}]}`)

	nonCanonicalHeaders := []string{
		"session-id",
		openCodeSessionAffinityHeader,
		openCodeSessionIDHeader,
		openCodeNativeSessionHeader,
		codeBuddyConversationHeader,
	}

	for _, hdr := range nonCanonicalHeaders {
		t.Run("non-passthrough_"+hdr, func(t *testing.T) {
			c := newOutboundSessionTestContext(t, "/v1/responses", 77, map[string]string{hdr: "private-conv-123"})
			req, err := svc.buildUpstreamRequest(context.Background(), c, account, body, "test-token", false, "", false)
			require.NoError(t, err)

			want := isolateOpenAISessionID(77, "private-conv-123")
			require.Equal(t, want, req.Header.Get("session_id"))
			require.Equal(t, want, req.Header.Get("conversation_id"))
			// Privacy check: raw private header value must never leak, and X-OpenCode-Session must not be forwarded.
			require.NotContains(t, req.Header.Get("session_id"), "private-conv-123")
			require.Empty(t, req.Header.Get(openCodeNativeSessionHeader))
		})

		t.Run("passthrough_"+hdr, func(t *testing.T) {
			c := newOutboundSessionTestContext(t, "/v1/responses", 77, map[string]string{hdr: "private-conv-123"})
			req, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, account, body, "test-token")
			require.NoError(t, err)

			want := isolateOpenAISessionID(77, "private-conv-123")
			require.Equal(t, want, req.Header.Get("session_id"))
			require.Equal(t, want, req.Header.Get("conversation_id"))
			require.NotContains(t, req.Header.Get("session_id"), "private-conv-123")
			require.Empty(t, req.Header.Get(openCodeNativeSessionHeader))
		})
	}

	t.Run("canonical session_id mirrors to conversation_id", func(t *testing.T) {
		c := newOutboundSessionTestContext(t, "/v1/responses", 77, map[string]string{"session_id": "canonical-sess-1"})
		req, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, account, body, "test-token")
		require.NoError(t, err)
		require.Equal(t, "canonical-sess-1", req.Header.Get("session_id"))
		require.Equal(t, "canonical-sess-1", req.Header.Get("conversation_id"))
	})

	t.Run("body prompt_cache_key propagates to session_id and conversation_id", func(t *testing.T) {
		bodyWithPCK := []byte(`{"model":"gpt-5.4","prompt_cache_key":"pck-abc","input":[{"role":"user","content":"hello"}]}`)
		c := newOutboundSessionTestContext(t, "/v1/responses", 88, nil)
		req, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, account, bodyWithPCK, "test-token")
		require.NoError(t, err)

		want := isolateOpenAISessionID(88, "pck-abc")
		require.Equal(t, want, req.Header.Get("session_id"))
		require.Equal(t, want, req.Header.Get("conversation_id"))
	})
}

func TestOpenAIAPIKeyOutboundSessionHeaders_Sub2APIRelayHeaderlessAndPromptCacheKeySafety(t *testing.T) {
	svc := newOutboundSessionTestService()
	sub2Account := &Account{
		ID:          34763,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://relay.example.com/v1"},
		Extra: map[string]any{
			UpstreamBillingProbeExtraKey: map[string]any{
				"status":        UpstreamBillingProbeStatusOK,
				"upstream_kind": UpstreamKindSub2API,
			},
		},
	}

	turn1 := []byte(`{"model":"gpt-5.4","input":[{"role":"system","content":"sys"},{"role":"user","content":"hello"}]}`)
	turn2 := []byte(`{"model":"gpt-5.4","input":[{"role":"system","content":"sys"},{"role":"user","content":"hello"},{"role":"assistant","content":"hi"},{"role":"developer","content":"mid-turn reminder"},{"role":"user","content":"next"}]}`)

	c1 := newOutboundSessionTestContext(t, "/v1/responses", 501, nil)
	req1, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c1, sub2Account, turn1, "test-token")
	require.NoError(t, err)

	c2 := newOutboundSessionTestContext(t, "/v1/responses", 501, nil)
	req2, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c2, sub2Account, turn2, "test-token")
	require.NoError(t, err)

	cOtherKey := newOutboundSessionTestContext(t, "/v1/responses", 502, nil)
	reqOtherKey, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), cOtherKey, sub2Account, turn1, "test-token")
	require.NoError(t, err)

	require.NotEmpty(t, req1.Header.Get("session_id"))
	require.Equal(t, req1.Header.Get("session_id"), req1.Header.Get("conversation_id"))
	require.Equal(t, req1.Header.Get("session_id"), req2.Header.Get("session_id"), "multi-turn headerless traffic to sub2api relay must keep identical outbound session_id")
	require.NotEqual(t, req1.Header.Get("session_id"), reqOtherKey.Header.Get("session_id"), "different API keys must stay isolated")

	outBody1, err := io.ReadAll(req1.Body)
	require.NoError(t, err)
	outBody2, err := io.ReadAll(req2.Body)
	require.NoError(t, err)
	require.Equal(t, req1.Header.Get("session_id"), gjson.GetBytes(outBody1, "prompt_cache_key").String())
	require.Equal(t, gjson.GetBytes(outBody1, "prompt_cache_key").String(), gjson.GetBytes(outBody2, "prompt_cache_key").String())

	// Non-GPT5/6 model (e.g. gpt-4o) must still get safe session_id/conversation_id headers on sub2api,
	// but MUST NOT get prompt_cache_key injected into the JSON body.
	gpt4oBody := []byte(`{"model":"gpt-4o","input":[{"role":"user","content":"hello"}]}`)
	c4o := newOutboundSessionTestContext(t, "/v1/responses", 501, nil)
	req4o, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c4o, sub2Account, gpt4oBody, "test-token")
	require.NoError(t, err)
	require.NotEmpty(t, req4o.Header.Get("session_id"))
	out4oBody, err := io.ReadAll(req4o.Body)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(out4oBody, "prompt_cache_key").Exists(), "must not inject prompt_cache_key on non-GPT5/6 models")

	// Generic non-sub2api upstream without explicit header must NOT get unsolicited session_id or prompt_cache_key.
	genericAccount := &Account{
		ID:          99,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://api.openai.com/v1"},
	}
	cGeneric := newOutboundSessionTestContext(t, "/v1/responses", 501, nil)
	reqGeneric, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), cGeneric, genericAccount, turn1, "test-token")
	require.NoError(t, err)
	require.Empty(t, reqGeneric.Header.Get("session_id"))
	outGenericBody, err := io.ReadAll(reqGeneric.Body)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(outGenericBody, "prompt_cache_key").Exists())
}

func TestSendCCUpstreamRequest_Sub2APIPropagatesSessionHeadersOnly(t *testing.T) {
	upstream := &httpUpstreamRecorder{
		responses: []*http.Response{
			{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader([]byte(`{}`))),
			},
			{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader([]byte(`{}`))),
			},
		},
	}
	svc := newOutboundSessionTestService()
	svc.httpUpstream = upstream

	sub2Account := &Account{
		ID:          34763,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://relay.example.com/v1"},
		Extra: map[string]any{
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
				Status:       UpstreamBillingProbeStatusOK,
				UpstreamKind: UpstreamKindSub2API,
			},
		},
	}
	ccBody := []byte(`{"model":"gpt-5.4","messages":[{"role":"system","content":"sys"},{"role":"user","content":"hello"}]}`)
	c := newOutboundSessionTestContext(t, "/v1/chat/completions", 66, nil)
	resp, err := svc.sendCCUpstreamRequest(context.Background(), c, sub2Account, "https://relay.example.com/v1/chat/completions", ccBody, false, "test-token", "", "")
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Len(t, upstream.requests, 1)
	require.NotEmpty(t, upstream.requests[0].Header.Get("session_id"))
	require.Equal(t, upstream.requests[0].Header.Get("session_id"), upstream.requests[0].Header.Get("conversation_id"))
	require.False(t, gjson.GetBytes(upstream.bodies[0], "prompt_cache_key").Exists(), "raw chat/completions must never inject prompt_cache_key into body")

	// Strict third-party (non-sub2api) raw CC must NOT receive injected session headers.
	strictAccount := &Account{
		ID:          101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://strict-thirdparty.example.com/v1"},
	}
	cStrict := newOutboundSessionTestContext(t, "/v1/chat/completions", 66, map[string]string{"X-Session-Id": "client-sess"})
	respStrict, err := svc.sendCCUpstreamRequest(context.Background(), cStrict, strictAccount, "https://strict-thirdparty.example.com/v1/chat/completions", ccBody, false, "test-token", "", "")
	require.NoError(t, err)
	require.NoError(t, respStrict.Body.Close())
	require.Len(t, upstream.requests, 2)
	require.Empty(t, upstream.requests[1].Header.Get("session_id"))
	require.Empty(t, upstream.requests[1].Header.Get("conversation_id"))
}

func TestOpenAIOAuthOutboundSessionHeaders_NormalizesAlternativeInboundHeaders(t *testing.T) {
	svc := newOutboundSessionTestService()
	oauthAccount := &Account{
		ID:          55,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"chatgpt_account_id": "chatgpt-acc-1"},
	}
	body := []byte(`{"model":"gpt-5.4","input":[{"role":"user","content":"hi"}]}`)
	c := newOutboundSessionTestContext(t, "/v1/responses", 42, map[string]string{
		openCodeSessionIDHeader: "ext-sess-99",
	})
	c.Request.Body = io.NopCloser(bytes.NewReader(body))

	reqPass, err := svc.buildUpstreamRequestOpenAIPassthrough(context.Background(), c, oauthAccount, body, "oauth-token")
	require.NoError(t, err)
	want := isolateOpenAIUpstreamSessionID(42, oauthAccount, "ext-sess-99")
	require.Equal(t, want, reqPass.Header.Get("session_id"))
	require.Equal(t, want, reqPass.Header.Get("conversation_id"))

	reqNormal, err := svc.buildUpstreamRequest(context.Background(), c, oauthAccount, body, "oauth-token", false, "", true)
	require.NoError(t, err)
	require.Equal(t, want, reqNormal.Header.Get("session_id"))
	require.Equal(t, want, reqNormal.Header.Get("conversation_id"))
}
