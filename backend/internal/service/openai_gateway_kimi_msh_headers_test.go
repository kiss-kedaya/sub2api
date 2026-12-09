//go:build unit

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
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newKimiTestAccount(protocol string) *Account {
	creds := map[string]any{
		"api_key":      "kimi-test-key",
		"base_url":     "https://api.moonshot.cn/v1",
		"api_protocol": protocol,
	}
	if protocol == APIProtocolAdaptive {
		creds["api_base_urls"] = map[string]any{
			APIProtocolAnthropic:       "https://api.moonshot.cn/anthropic",
			APIProtocolResponses:       "https://api.moonshot.cn/v1",
			APIProtocolChatCompletions: "https://api.moonshot.cn/v1",
		}
	} else if protocol == APIProtocolAnthropic {
		creds["base_url"] = "https://api.moonshot.cn/anthropic"
	}
	return &Account{
		ID:          7001,
		Name:        "kimi-official-test",
		Platform:    PlatformKimi,
		Type:        AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: creds,
		Extra:       map[string]any{"openai_responses_supported": true},
	}
}

func newKimiGatewayTestService(upstream HTTPUpstream, respHdrCfg config.ResponseHeaderConfig) *OpenAIGatewayService {
	cfg := &config.Config{
		Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
		Security: config.SecurityConfig{
			URLAllowlist:    config.URLAllowlistConfig{Enabled: false},
			ResponseHeaders: respHdrCfg,
		},
	}
	return &OpenAIGatewayService{
		cfg:                  cfg,
		httpUpstream:         upstream,
		responseHeaderFilter: compileResponseHeaderFilter(cfg),
	}
}

func TestKimiResponsesForwardPreservesPromptCacheOptionsAndMSHHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("non-streaming forwards MSH headers, injects cache_creation, and bills 1h bucket", func(t *testing.T) {
		respHeaders := mshHeaders("0", "5376")
		respHeaders.Set("Content-Type", "application/json")
		respHeaders.Set("Msh-Context-Cache-Token-Saved", "0")
		upstream := &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     respHeaders,
				Body: io.NopCloser(strings.NewReader(
					`{"id":"resp_kimi_1","object":"response","status":"completed","model":"kimi-k2.5","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":5410,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":5376},"output_tokens":12,"total_tokens":5422}}`,
				)),
			},
		}
		svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
		account := newKimiTestAccount(APIProtocolAdaptive)

		reqBody := []byte(`{"model":"kimi-k2.5","stream":false,"prompt_cache_options":{"mode":"implicit","ttl":"1h"},"input":"hello"}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
		SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)

		res, err := svc.Forward(context.Background(), c, account, reqBody)
		require.NoError(t, err)
		require.NotNil(t, res)

		// Upstream received prompt_cache_options intact.
		require.Equal(t, "1h", gjson.GetBytes(upstream.lastBody, "prompt_cache_options.ttl").String())
		require.Equal(t, "implicit", gjson.GetBytes(upstream.lastBody, "prompt_cache_options.mode").String())

		// Client received MSH headers and injected usage.cache_creation.
		require.Equal(t, "0", rec.Header().Get(mshCacheWrite5mHeader))
		require.Equal(t, "5376", rec.Header().Get(mshCacheWrite1hHeader))
		require.Equal(t, int64(0), gjson.GetBytes(rec.Body.Bytes(), "usage.cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(5376), gjson.GetBytes(rec.Body.Bytes(), "usage.cache_creation.ephemeral_1h_input_tokens").Int())

		// Billing usage recorded exact 1h bucket split.
		require.Equal(t, 5376, res.Usage.CacheCreationInputTokens)
		require.Equal(t, 0, res.Usage.CacheCreation5mTokens)
		require.Equal(t, 5376, res.Usage.CacheCreation1hTokens)
	})

	t.Run("streaming forwards MSH headers, injects response.usage.cache_creation, and bills 1h bucket", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`event: response.created`,
			`data: {"type":"response.created","response":{"id":"resp_kimi_s1","object":"response","status":"in_progress","model":"kimi-k2.5","output":[]}}`,
			``,
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"ok"}`,
			``,
			`event: response.completed`,
			`data: {"type":"response.completed","response":{"id":"resp_kimi_s1","object":"response","status":"completed","model":"kimi-k2.5","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":5410,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":5376},"output_tokens":8,"total_tokens":5418}}}`,
			``,
		}, "\n") + "\n"

		for _, passthrough := range []bool{false, true} {
			name := "standard"
			if passthrough {
				name = "passthrough"
			}
			t.Run(name, func(t *testing.T) {
				respHeaders := mshHeaders("0", "5376")
				respHeaders.Set("Content-Type", "text/event-stream")
				upstream := &httpUpstreamRecorder{
					resp: &http.Response{
						StatusCode: http.StatusOK,
						Header:     respHeaders,
						Body:       io.NopCloser(strings.NewReader(sseBody)),
					},
				}
				svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
				account := newKimiTestAccount(APIProtocolAdaptive)
				if passthrough {
					account.Extra["openai_passthrough"] = true
				}

				reqBody := []byte(`{"model":"kimi-k2.5","stream":true,"prompt_cache_options":{"mode":"implicit","ttl":"1h"},"input":"hello"}`)
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
				SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)

				res, err := svc.Forward(context.Background(), c, account, reqBody)
				require.NoError(t, err)
				require.NotNil(t, res)

				require.Equal(t, "1h", gjson.GetBytes(upstream.lastBody, "prompt_cache_options.ttl").String())
				require.Equal(t, "0", rec.Header().Get(mshCacheWrite5mHeader))
				require.Equal(t, "5376", rec.Header().Get(mshCacheWrite1hHeader))
				require.Contains(t, rec.Body.String(), `"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":5376}`)
				require.Equal(t, 5376, res.Usage.CacheCreationInputTokens)
				require.Equal(t, 0, res.Usage.CacheCreation5mTokens)
				require.Equal(t, 5376, res.Usage.CacheCreation1hTokens)
			})
		}
	})
}

func TestKimiNativeAnthropicMessagesTTLAndMSHHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("non-streaming normalizes top-level ttl-only cache_control, attaches beta, and forwards MSH headers", func(t *testing.T) {
		respHeaders := mshHeaders("0", "5376")
		respHeaders.Set("Content-Type", "application/json")
		upstream := &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     respHeaders,
				Body: io.NopCloser(strings.NewReader(
					`{"id":"msg_kimi_1","type":"message","role":"assistant","model":"kimi-k2.5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":34,"cache_creation_input_tokens":5376,"cache_read_input_tokens":0,"output_tokens":5}}`,
				)),
			},
		}
		svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
		account := newKimiTestAccount(APIProtocolAdaptive)

		reqBody := []byte(`{"model":"kimi-k2.5","max_tokens":64,"stream":false,"cache_control":{"ttl":"1h"},"messages":[{"role":"user","content":"hi"}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))

		res, err := svc.forwardAnthropicViaNativeAnthropicEndpoint(context.Background(), c, account, reqBody, "")
		require.NoError(t, err)
		require.NotNil(t, res)

		// Upstream received normalized top-level cache_control and extended-cache-ttl beta header.
		require.Equal(t, "ephemeral", gjson.GetBytes(upstream.lastBody, "cache_control.type").String())
		require.Equal(t, "1h", gjson.GetBytes(upstream.lastBody, "cache_control.ttl").String())
		require.Contains(t, getHeaderRaw(upstream.lastReq.Header, "anthropic-beta"), claude.BetaExtendedCacheTTL)

		// Client received forwarded MSH headers and injected usage.cache_creation.
		require.Equal(t, "0", rec.Header().Get(mshCacheWrite5mHeader))
		require.Equal(t, "5376", rec.Header().Get(mshCacheWrite1hHeader))
		require.Equal(t, int64(0), gjson.GetBytes(rec.Body.Bytes(), "usage.cache_creation.ephemeral_5m_input_tokens").Int())
		require.Equal(t, int64(5376), gjson.GetBytes(rec.Body.Bytes(), "usage.cache_creation.ephemeral_1h_input_tokens").Int())
		require.Equal(t, 5376, res.Usage.CacheCreationInputTokens)
		require.Equal(t, 0, res.Usage.CacheCreation5mTokens)
		require.Equal(t, 5376, res.Usage.CacheCreation1hTokens)
	})

	t.Run("streaming waits past pre-message_start ping before committing synthetic MSH headers", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`event: ping`,
			`data: {"type":"ping"}`,
			``,
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_kimi_ping","type":"message","role":"assistant","model":"kimi-k2.5","content":[],"usage":{"input_tokens":34,"cache_creation_input_tokens":5376,"cache_read_input_tokens":0,"output_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":5376}}}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
		}, "\n") + "\n"

		upstream := &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseBody)),
			},
		}
		svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
		account := newKimiTestAccount(APIProtocolAdaptive)

		reqBody := []byte(`{"model":"kimi-k2.5","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))

		res, err := svc.forwardAnthropicViaNativeAnthropicEndpoint(context.Background(), c, account, reqBody, "")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, "0", rec.Header().Get(mshCacheWrite5mHeader))
		require.Equal(t, "5376", rec.Header().Get(mshCacheWrite1hHeader))
		require.Contains(t, rec.Body.String(), `"type":"ping"`)
		require.Contains(t, rec.Body.String(), `"type":"message_start"`)
	})

	t.Run("streaming synthesizes MSH headers from message_start cache_creation when relay strips headers", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_kimi_s1","type":"message","role":"assistant","model":"kimi-k2.5","content":[],"usage":{"input_tokens":34,"cache_creation_input_tokens":5376,"cache_read_input_tokens":0,"output_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":5376}}}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
		}, "\n") + "\n"

		upstream := &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				// Relay omitted Msh-Usage-Cache-Write-Tokens-* headers on SSE.
				Header: http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:   io.NopCloser(strings.NewReader(sseBody)),
			},
		}
		svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
		account := newKimiTestAccount(APIProtocolAdaptive)

		reqBody := []byte(`{"model":"kimi-k2.5","max_tokens":64,"stream":true,"prompt_cache_options":{"mode":"implicit","ttl":"1h"},"messages":[{"role":"user","content":"hi"}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))

		res, err := svc.forwardAnthropicViaNativeAnthropicEndpoint(context.Background(), c, account, reqBody, "")
		require.NoError(t, err)
		require.NotNil(t, res)

		// prompt_cache_options promoted to top-level cache_control and dropped.
		require.Equal(t, "1h", gjson.GetBytes(upstream.lastBody, "cache_control.ttl").String())
		require.False(t, gjson.GetBytes(upstream.lastBody, "prompt_cache_options").Exists())

		// Synthetic MSH headers emitted before HTTP 200 stream write.
		require.Equal(t, "0", rec.Header().Get(mshCacheWrite5mHeader))
		require.Equal(t, "5376", rec.Header().Get(mshCacheWrite1hHeader))
		require.Equal(t, 5376, res.Usage.CacheCreationInputTokens)
		require.Equal(t, 0, res.Usage.CacheCreation5mTokens)
		require.Equal(t, 5376, res.Usage.CacheCreation1hTokens)
	})

	t.Run("streaming respects ForceRemove on MSH headers", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_kimi_s2","type":"message","role":"assistant","model":"kimi-k2.5","content":[],"usage":{"input_tokens":10,"cache_creation_input_tokens":100,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":0}}}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
		}, "\n") + "\n"

		upstream := &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseBody)),
			},
		}
		svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{
			Enabled:     true,
			ForceRemove: []string{mshCacheWrite5mHeader, mshCacheWrite1hHeader},
		})
		account := newKimiTestAccount(APIProtocolAdaptive)

		reqBody := []byte(`{"model":"kimi-k2.5","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))

		_, err := svc.forwardAnthropicViaNativeAnthropicEndpoint(context.Background(), c, account, reqBody, "")
		require.NoError(t, err)
		require.Empty(t, rec.Header().Get(mshCacheWrite5mHeader))
		require.Empty(t, rec.Header().Get(mshCacheWrite1hHeader))
	})
}

func TestKimiResponsesViaNativeAnthropicMapsTTLAndMirrorsMSHHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	sseBody := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_kimi_r1","type":"message","role":"assistant","model":"kimi-k2.5","content":[],"usage":{"input_tokens":34,"cache_creation_input_tokens":5376,"cache_read_input_tokens":0,"output_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":5376}}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n") + "\n"

	for _, clientStream := range []bool{false, true} {
		name := "buffered"
		if clientStream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			upstream := &httpUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sseBody)),
				},
			}
			svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
			account := newKimiTestAccount(APIProtocolAnthropic)

			streamFlag := "false"
			if clientStream {
				streamFlag = "true"
			}
			reqBody := []byte(`{"model":"kimi-k2.5","stream":` + streamFlag + `,"prompt_cache_options":{"mode":"implicit","ttl":"1h"},"input":"hello"}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))

			res, err := svc.forwardResponsesViaNativeAnthropic(context.Background(), c, account, reqBody, "")
			require.NoError(t, err)
			require.NotNil(t, res)

			require.Equal(t, "ephemeral", gjson.GetBytes(upstream.lastBody, "cache_control.type").String())
			require.Equal(t, "1h", gjson.GetBytes(upstream.lastBody, "cache_control.ttl").String())
			require.Contains(t, getHeaderRaw(upstream.lastReq.Header, "anthropic-beta"), claude.BetaExtendedCacheTTL)

			require.Equal(t, "0", rec.Header().Get(mshCacheWrite5mHeader))
			require.Equal(t, "5376", rec.Header().Get(mshCacheWrite1hHeader))
			require.Contains(t, rec.Body.String(), `"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":5376}`)
			require.Equal(t, 5376, res.Usage.CacheCreationInputTokens)
			require.Equal(t, 0, res.Usage.CacheCreation5mTokens)
			require.Equal(t, 5376, res.Usage.CacheCreation1hTokens)
		})
	}

	t.Run("authoritative message_delta zero clears provisional message_start 1h split", func(t *testing.T) {
		clearedSSE := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_kimi_clear","type":"message","role":"assistant","model":"kimi-k2.5","content":[],"usage":{"input_tokens":34,"cache_creation_input_tokens":600,"cache_read_input_tokens":0,"output_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":600}}}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"cache_creation_input_tokens":0,"cache_read_input_tokens":600,"output_tokens":4}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
		}, "\n") + "\n"

		for _, clientStream := range []bool{false, true} {
			upstream := &httpUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(clearedSSE)),
				},
			}
			svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
			account := newKimiTestAccount(APIProtocolAnthropic)
			streamFlag := "false"
			if clientStream {
				streamFlag = "true"
			}
			reqBody := []byte(`{"model":"kimi-k2.5","stream":` + streamFlag + `,"input":"hello"}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))

			res, err := svc.forwardResponsesViaNativeAnthropic(context.Background(), c, account, reqBody, "")
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, 0, res.Usage.CacheCreationInputTokens)
			require.Equal(t, 0, res.Usage.CacheCreation5mTokens)
			require.Equal(t, 0, res.Usage.CacheCreation1hTokens)
			require.NotContains(t, rec.Body.String(), `"ephemeral_1h_input_tokens":600`)
			if !clientStream {
				require.Equal(t, "0", rec.Header().Get(mshCacheWrite5mHeader))
				require.Equal(t, "0", rec.Header().Get(mshCacheWrite1hHeader))
			}
		}
	})
}

func TestKimiResponsesStreamingBodySplitBeatsMSHHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	sseBody := strings.Join([]string{
		`event: response.in_progress`,
		`data: {"type":"response.in_progress","response":{"id":"resp_split_1","status":"in_progress","usage":{"input_tokens":1000,"input_tokens_details":{"cache_write_tokens":100},"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":0}}}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"ok"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_split_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1000,"input_tokens_details":{"cache_write_tokens":100},"output_tokens":5,"total_tokens":1005}}}`,
		``,
	}, "\n") + "\n"

	for _, passthrough := range []bool{false, true} {
		name := "standard"
		if passthrough {
			name = "passthrough"
		}
		t.Run(name, func(t *testing.T) {
			respHeaders := mshHeaders("0", "100")
			respHeaders.Set("Content-Type", "text/event-stream")
			upstream := &httpUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     respHeaders,
					Body:       io.NopCloser(strings.NewReader(sseBody)),
				},
			}
			svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
			account := newKimiTestAccount(APIProtocolAdaptive)
			if passthrough {
				account.Extra["openai_passthrough"] = true
			}
			reqBody := []byte(`{"model":"kimi-k2.5","stream":true,"input":"hello"}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
			SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)

			res, err := svc.Forward(context.Background(), c, account, reqBody)
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, 100, res.Usage.CacheCreationInputTokens)
			require.Equal(t, 100, res.Usage.CacheCreation5mTokens)
			require.Equal(t, 0, res.Usage.CacheCreation1hTokens)
			require.NotContains(t, rec.Body.String(), `"ephemeral_1h_input_tokens":100`)
		})
	}
}

func TestKimiNativeAnthropicStreamingZeroAggregateNotInflatedByMSHHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	sseBody := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_zero_agg","type":"message","role":"assistant","model":"kimi-k2.5","content":[],"usage":{"input_tokens":50,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}}}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n") + "\n"

	respHeaders := mshHeaders("0", "5376")
	respHeaders.Set("Content-Type", "text/event-stream")
	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     respHeaders,
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		},
	}
	svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
	account := newKimiTestAccount(APIProtocolAdaptive)
	reqBody := []byte(`{"model":"kimi-k2.5","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(reqBody))

	res, err := svc.forwardAnthropicViaNativeAnthropicEndpoint(context.Background(), c, account, reqBody, "")
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, 0, res.Usage.CacheCreationInputTokens)
	require.Equal(t, 0, res.Usage.CacheCreation5mTokens)
	require.Equal(t, 0, res.Usage.CacheCreation1hTokens)
	require.NotContains(t, rec.Body.String(), `"ephemeral_1h_input_tokens":5376`)
}

func TestKimiResponsesStreamingCyberPolicyKeepsMSHBucketsBeforeSanitization(t *testing.T) {
	gin.SetMode(gin.TestMode)

	failedSSE := strings.Join([]string{
		`event: response.failed`,
		`data: {"type":"response.failed","response":{"id":"resp_cyber_1","status":"failed","error":{"code":"cyber_policy","message":"blocked"},"usage":{"input_tokens":5410,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":5376},"output_tokens":0,"total_tokens":5410}}}`,
		``,
	}, "\n") + "\n"

	for _, passthrough := range []bool{false, true} {
		name := "standard"
		if passthrough {
			name = "passthrough"
		}
		t.Run(name, func(t *testing.T) {
			respHeaders := mshHeaders("0", "5376")
			respHeaders.Set("Content-Type", "text/event-stream")
			upstream := &httpUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     respHeaders,
					Body:       io.NopCloser(strings.NewReader(failedSSE)),
				},
			}
			svc := newKimiGatewayTestService(upstream, config.ResponseHeaderConfig{})
			account := newKimiTestAccount(APIProtocolAdaptive)
			if passthrough {
				account.Extra["openai_passthrough"] = true
			}
			reqBody := []byte(`{"model":"kimi-k2.5","stream":true,"input":"hello"}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
			SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)

			res, err := svc.Forward(context.Background(), c, account, reqBody)
			require.Error(t, err)
			require.NotNil(t, res)
			require.False(t, res.NonBillableUpstreamError)
			require.Equal(t, 5376, res.Usage.CacheCreationInputTokens)
			require.Equal(t, 0, res.Usage.CacheCreation5mTokens)
			require.Equal(t, 5376, res.Usage.CacheCreation1hTokens)
		})
	}
}
