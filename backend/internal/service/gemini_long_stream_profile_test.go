package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIsOfficialGoogleUpstreamHost(t *testing.T) {
	for _, host := range []string{
		"generativelanguage.googleapis.com",
		"cloudcode-pa.googleapis.com",
		"daily-cloudcode-pa.googleapis.com",
		"autopush-cloudcode-pa.googleapis.com",
		"aiplatform.googleapis.com",
		"us-central1-aiplatform.googleapis.com",
		"GENERATIVELANGUAGE.GOOGLEAPIS.COM.:443",
		"googleapis.com",
	} {
		require.True(t, IsOfficialGoogleUpstreamHost(host), "expected official Google host: %q", host)
	}

	for _, host := range []string{
		"",
		"   ",
		".googleapis.com",
		"..googleapis.com",
		"mygoogleapis.com",
		"relay.example.com",
		"generativelanguage.googleapis.com.relay.example",
		"cloudcode-pa.googleapis.com.evil.test:443",
		"127.0.0.1",
	} {
		require.False(t, IsOfficialGoogleUpstreamHost(host), "expected non-Google host: %q", host)
	}
}

func TestGeminiLongStreamProfileStrictlyGatedToOfficialGoogleHosts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		officialBase = "https://generativelanguage.googleapis.com"
		relayBase    = "https://gemini-relay.example.com"
		geminiOKJSON = `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2}}`
		geminiOKSSE  = "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":4,\"candidatesTokenCount\":2}}}\n\n"
	)

	newAPIKeyAccount := func(baseURL string) *Account {
		return &Account{
			ID:          1,
			Name:        "gemini-apikey",
			Platform:    PlatformGemini,
			Type:        AccountTypeAPIKey,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  "test-gemini-key",
				"base_url": baseURL,
			},
		}
	}

	t.Run("ForwardNative_official_uses_long_stream", func(t *testing.T) {
		stub := &geminiCompatHTTPUpstreamStub{response: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(geminiOKJSON)),
		}}
		svc := &GeminiMessagesCompatService{httpUpstream: stub, cfg: &config.Config{}}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent", bytes.NewReader(body))

		_, err := svc.ForwardNative(context.Background(), c, newAPIKeyAccount(officialBase), "gemini-2.5-flash", "generateContent", false, body)
		require.NoError(t, err)
		require.NotNil(t, stub.lastReq)
		require.Equal(t, HTTPUpstreamProfileLongStream, HTTPUpstreamProfileFromContext(stub.lastReq.Context()))
	})

	t.Run("ForwardNative_third_party_relay_keeps_default_profile", func(t *testing.T) {
		stub := &geminiCompatHTTPUpstreamStub{response: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(geminiOKJSON)),
		}}
		svc := &GeminiMessagesCompatService{httpUpstream: stub, cfg: &config.Config{}}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent", bytes.NewReader(body))

		_, err := svc.ForwardNative(context.Background(), c, newAPIKeyAccount(relayBase), "gemini-2.5-flash", "generateContent", false, body)
		require.NoError(t, err)
		require.NotNil(t, stub.lastReq)
		require.Equal(t, HTTPUpstreamProfileDefault, HTTPUpstreamProfileFromContext(stub.lastReq.Context()))
	})

	t.Run("Forward_ClaudeCompat_official_vs_third_party_relay", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			baseURL string
			want    HTTPUpstreamProfile
		}{
			{"official", officialBase, HTTPUpstreamProfileLongStream},
			{"third_party_relay", relayBase, HTTPUpstreamProfileDefault},
		} {
			t.Run(tc.name, func(t *testing.T) {
				stub := &geminiCompatHTTPUpstreamStub{response: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(geminiOKJSON)),
				}}
				svc := &GeminiMessagesCompatService{httpUpstream: stub, cfg: &config.Config{}}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				body := []byte(`{"model":"gemini-2.5-flash","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))

				_, err := svc.Forward(context.Background(), c, newAPIKeyAccount(tc.baseURL), body)
				require.NoError(t, err)
				require.NotNil(t, stub.lastReq)
				require.Equal(t, tc.want, HTTPUpstreamProfileFromContext(stub.lastReq.Context()))
			})
		}
	})

	t.Run("ForwardAsChatCompletions_oauth_official_vs_relay", func(t *testing.T) {
		oauthStub := &geminiCompatHTTPUpstreamStub{response: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(geminiOKSSE)),
		}}
		svc := &GeminiMessagesCompatService{
			tokenProvider: &GeminiTokenProvider{},
			httpUpstream:  oauthStub,
			cfg:           &config.Config{},
		}
		oauthAcc := &Account{
			ID:          101,
			Platform:    PlatformGemini,
			Type:        AccountTypeOAuth,
			Concurrency: 1,
			Credentials: map[string]any{"access_token": "ya29.test-token", "project_id": "project-1"},
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		body := []byte(`{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hi"}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		_, err := svc.ForwardAsChatCompletions(context.Background(), c, oauthAcc, body)
		require.NoError(t, err)
		require.NotNil(t, oauthStub.lastReq)
		require.Equal(t, HTTPUpstreamProfileLongStream, HTTPUpstreamProfileFromContext(oauthStub.lastReq.Context()))

		relayStub := &geminiCompatHTTPUpstreamStub{response: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(geminiOKJSON)),
		}}
		svcRelay := &GeminiMessagesCompatService{httpUpstream: relayStub, cfg: &config.Config{}}
		c2, _ := gin.CreateTestContext(httptest.NewRecorder())
		c2.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		_, err = svcRelay.ForwardAsChatCompletions(context.Background(), c2, newAPIKeyAccount(relayBase), body)
		require.NoError(t, err)
		require.NotNil(t, relayStub.lastReq)
		require.Equal(t, HTTPUpstreamProfileDefault, HTTPUpstreamProfileFromContext(relayStub.lastReq.Context()))
	})

	t.Run("Antigravity_ForwardGemini_official_google_host_uses_long_stream", func(t *testing.T) {
		var capturedReq *http.Request
		upstream := &queuedHTTPUpstreamStub{
			responses: []*http.Response{{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(geminiOKSSE)),
			}},
			onCall: func(req *http.Request, _ *queuedHTTPUpstreamStub) {
				capturedReq = req
			},
		}
		svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
		account := newAntigravityCompatAccount(AccountTypeOAuth)
		account.Credentials["model_mapping"] = map[string]any{"gemini-2.5-flash": "gemini-2.5-flash"}

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent", bytes.NewReader(body))

		_, err := svc.ForwardGemini(context.Background(), c, account, "gemini-2.5-flash", "generateContent", false, body, false)
		require.NoError(t, err)
		require.NotNil(t, capturedReq)
		require.Equal(t, HTTPUpstreamProfileLongStream, HTTPUpstreamProfileFromContext(capturedReq.Context()))
	})

	t.Run("Antigravity_CreditsOveragesRetry_official_vs_third_party", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			baseURL string
			want    HTTPUpstreamProfile
		}{
			{"official", "https://cloudcode-pa.googleapis.com", HTTPUpstreamProfileLongStream},
			{"third_party_relay", "https://ag-relay.example.com", HTTPUpstreamProfileDefault},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var capturedReq *http.Request
				var capturedBody []byte
				upstream := &queuedHTTPUpstreamStub{
					responses: []*http.Response{{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(geminiOKSSE)),
					}},
					onCall: func(req *http.Request, _ *queuedHTTPUpstreamStub) {
						capturedReq = req
						if req.Body != nil {
							capturedBody, _ = io.ReadAll(req.Body)
						}
					},
				}
				account := &Account{
					ID:          205,
					Name:        "ag-credits",
					Type:        AccountTypeOAuth,
					Platform:    PlatformAntigravity,
					Concurrency: 1,
					Extra:       map[string]any{"allow_overages": true},
				}
				respBody := []byte(`{"error":{"status":"RESOURCE_EXHAUSTED","message":"QUOTA_EXHAUSTED"}}`)
				resp := &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{},
					Body:       io.NopCloser(bytes.NewReader(respBody)),
				}
				params := antigravityRetryLoopParams{
					ctx:            context.Background(),
					prefix:         "[test]",
					account:        account,
					accessToken:    "ya29.test-token",
					action:         "streamGenerateContent",
					body:           []byte(`{"model":"gemini-2.5-flash","request":{}}`),
					httpUpstream:   upstream,
					requestedModel: "gemini-2.5-flash",
					handleError: func(context.Context, string, *Account, int, http.Header, []byte, string, int64, string, bool) *handleModelRateLimitResult {
						return nil
					},
				}
				svc := &AntigravityGatewayService{}
				res := svc.handleSmartRetry(params, resp, respBody, tc.baseURL, 0, []string{tc.baseURL})
				require.NotNil(t, res)
				require.Equal(t, smartRetryActionBreakWithResp, res.action)
				require.NotNil(t, res.resp)
				require.NotNil(t, capturedReq)
				require.Contains(t, string(capturedBody), "enabledCreditTypes")
				require.Equal(t, tc.want, HTTPUpstreamProfileFromContext(capturedReq.Context()))
			})
		}
	})
}
