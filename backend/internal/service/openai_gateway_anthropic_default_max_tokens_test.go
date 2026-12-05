package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestForwardResponsesViaNativeAnthropic_DefaultMaxTokensForMiniMaxAndKimi(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name         string
		platform     string
		modelMapping map[string]any
		reqBody      string
		wantModel    string
		wantMaxTok   int64
	}{
		{
			name:         "MiniMax-M4 omitted max_output_tokens unlocks 131072",
			platform:     PlatformMiniMax,
			modelMapping: map[string]any{"MiniMax-M4": "MiniMax-M4"},
			reqBody:      `{"model":"MiniMax-M4","input":"hi","stream":false}`,
			wantModel:    "MiniMax-M4",
			wantMaxTok:   131072,
		},
		{
			name:         "aliased model mapped to MiniMax-M4 unlocks 131072",
			platform:     PlatformMiniMax,
			modelMapping: map[string]any{"custom-alias": "MiniMax-M4"},
			reqBody:      `{"model":"custom-alias","input":"hi","stream":false}`,
			wantModel:    "MiniMax-M4",
			wantMaxTok:   131072,
		},
		{
			name:         "kimi-k3.1-pro omitted max_output_tokens unlocks 131072",
			platform:     PlatformKimi,
			modelMapping: map[string]any{"kimi-k3.1-pro": "kimi-k3.1-pro"},
			reqBody:      `{"model":"kimi-k3.1-pro","input":"hi","stream":false}`,
			wantModel:    "kimi-k3.1-pro",
			wantMaxTok:   131072,
		},
		{
			name:         "kimi-k2.7-code omitted max_output_tokens unlocks 32768",
			platform:     PlatformKimi,
			modelMapping: map[string]any{"kimi-k2.7-code": "kimi-k2.7-code"},
			reqBody:      `{"model":"kimi-k2.7-code","input":"hi","stream":false}`,
			wantModel:    "kimi-k2.7-code",
			wantMaxTok:   32768,
		},
		{
			name:         "explicit max_output_tokens is preserved",
			platform:     PlatformMiniMax,
			modelMapping: map[string]any{"MiniMax-M4": "MiniMax-M4"},
			reqBody:      `{"model":"MiniMax-M4","input":"hi","max_output_tokens":4096,"stream":false}`,
			wantModel:    "MiniMax-M4",
			wantMaxTok:   4096,
		},
	}

	sseBody := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"MiniMax-M4","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			upstream := &httpUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sseBody)),
				},
			}
			svc := &OpenAIGatewayService{httpUpstream: upstream}
			acct := &Account{
				ID:       101,
				Name:     "anthropic-cn-test",
				Platform: tc.platform,
				Type:     AccountTypeAPIKey,
				Credentials: map[string]any{
					"api_key":       "test-key",
					"api_protocol":  APIProtocolAnthropic,
					"base_url":      "https://upstream.example.com",
					"model_mapping": tc.modelMapping,
				},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(tc.reqBody)))

			_, err := svc.forwardResponsesViaNativeAnthropic(context.Background(), c, acct, []byte(tc.reqBody), "")
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, tc.wantModel, gjson.GetBytes(upstream.lastBody, "model").String())
			require.Equal(t, tc.wantMaxTok, gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
		})
	}
}

func TestForwardChatCompletionsViaNativeAnthropic_DefaultMaxTokensForMiniMaxAndKimi(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	sseBody := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_cc_1","type":"message","role":"assistant","model":"kimi-k3.1-pro","content":[],"usage":{"input_tokens":8,"output_tokens":0}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		},
	}
	svc := &OpenAIGatewayService{httpUpstream: upstream}
	acct := &Account{
		ID:       102,
		Name:     "kimi-anthropic-test",
		Platform: PlatformKimi,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":       "test-key",
			"api_protocol":  APIProtocolAnthropic,
			"base_url":      "https://upstream.example.com",
			"model_mapping": map[string]any{"kimi-alias": "kimi-k3.1-pro"},
		},
	}
	reqBody := []byte(`{"model":"kimi-alias","messages":[{"role":"user","content":"hi"}],"stream":false}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))

	_, err := svc.forwardChatCompletionsViaNativeAnthropic(context.Background(), c, acct, reqBody, "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "kimi-k3.1-pro", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, int64(131072), gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
}
