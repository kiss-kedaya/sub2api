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
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newAnthropicPassthroughTestContext(method, path string, redact bool) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(method, path, nil)
	group := &Group{
		ID:                   118,
		Platform:             PlatformAnthropic,
		RedactUpstreamErrors: redact,
	}
	req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, group))
	c.Request = req
	c.Set("api_key", &APIKey{ID: 1, GroupID: &group.ID, Group: group})
	return c, rec
}

func TestAnthropicPassthrough_ForwardsBodyAndBetaHeaderVerbatim(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name       string
		clientBeta string
		body       string
	}{
		{
			name:       "context_management without beta header",
			clientBeta: "",
			body:       `{"model":"claude-sonnet-4-6","max_tokens":64,"context_management":{"edits":[{"type":"clear_thinking_20251015"}]},"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:       "thinking.block_binding without thinking-binding-controls beta",
			clientBeta: "",
			body:       `{"model":"claude-sonnet-4-6","max_tokens":64,"thinking":{"type":"adaptive","block_binding":"strict"},"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:       "thinking.display updates without thinking-display-updates beta",
			clientBeta: "interleaved-thinking-2025-05-14",
			body:       `{"model":"claude-sonnet-4-6","max_tokens":64,"thinking":{"type":"adaptive","display":"updates"},"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:       "fallbacks and fallback_credit_token without server-side-fallback beta",
			clientBeta: "",
			body:       `{"model":"claude-opus-4-7","max_tokens":64,"fallbacks":["claude-sonnet-4-6"],"fallback_credit_token":"tok_123","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:       "messages[].output_config and empty system control message without beta",
			clientBeta: "",
			body:       `{"model":"claude-opus-5","max_tokens":64,"messages":[{"role":"system","content":[],"output_config":{"effort":"high"}},{"role":"user","content":"hi"}]}`,
		},
		{
			name:       "mid-conversation system role without beta",
			clientBeta: "",
			body:       `{"model":"claude-sonnet-4-6","max_tokens":64,"messages":[{"role":"user","content":"start"},{"role":"system","content":"respond PINEAPPLE"},{"role":"user","content":"go"}]}`,
		},
		{
			name:       "mid-conversation system role with mid-conversation-system beta",
			clientBeta: "mid-conversation-system-2026-04-07",
			body:       `{"model":"claude-sonnet-4-6","max_tokens":64,"messages":[{"role":"user","content":"start"},{"role":"system","content":"respond PINEAPPLE"},{"role":"user","content":"go"}]}`,
		},
		{
			name:       "empty text block and web_search history blocks preserved verbatim",
			clientBeta: "",
			body:       `{"model":"glm-4.7","max_tokens":64,"messages":[{"role":"user","content":[{"type":"text","text":""},{"type":"text","text":"search"}]},{"role":"assistant","content":[{"type":"server_tool_use","id":"srvtoolu_emul_1","name":"web_search","input":{"query":"go"}},{"type":"web_search_tool_result","tool_use_id":"srvtoolu_emul_1","content":[]}]}]}`,
		},
		{
			name:       "deferred tool cache_control and 5m-then-1h TTL order without extended-cache-ttl beta",
			clientBeta: "",
			body:       `{"model":"claude-sonnet-4-6","max_tokens":64,"tools":[{"name":"deferred","defer_loading":true,"cache_control":{"type":"ephemeral","ttl":"5m"}}],"system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral","ttl":"5m"}}],"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}]}`,
		},
		{
			name:       "unknown top-level fields anthropic_beta content blocks and tool types",
			clientBeta: "future-beta-2027-01-01",
			body:       `{"model":"claude-sonnet-4-6","max_tokens":64,"anthropic_beta":["future-body-beta"],"future_top_level":{"enabled":true},"tools":[{"type":"future_tool_20270101","name":"fx"}],"messages":[{"role":"user","content":[{"type":"future_block_2027","data":"opaque"}]}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
			if tc.clientBeta != "" {
				c.Request.Header.Set("Anthropic-Beta", tc.clientBeta)
			}

			upstream := &anthropicHTTPUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"msg_ok","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":5,"output_tokens":2}}`)),
				},
			}
			svc := &GatewayService{
				cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
				httpUpstream:     upstream,
				rateLimitService: &RateLimitService{},
			}
			account := newAnthropicAPIKeyAccountForTest()
			parsed := &ParsedRequest{
				Body:   NewRequestBodyRef([]byte(tc.body)),
				Model:  gjson.Get(tc.body, "model").String(),
				Stream: false,
			}

			res, err := svc.Forward(context.Background(), c, account, parsed)
			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, tc.body, string(upstream.lastBody), "passthrough must forward request body byte-for-byte verbatim")
			require.Equal(t, tc.clientBeta, getHeaderRaw(upstream.lastReq.Header, "anthropic-beta"), "passthrough must forward anthropic-beta header verbatim without injection")
		})
	}
}

func TestAnthropicPassthrough_ExplicitKeyCacheTTL1hOverrideStillAppliesBeta(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
	c.Set("api_key", &APIKey{
		ID:                    1,
		AnthropicCacheTTLMode: AnthropicCacheTTLMode1h,
		Group:                 &Group{ID: 118, Platform: PlatformAnthropic, RedactUpstreamErrors: false},
	})

	svc := &GatewayService{cfg: &config.Config{}}
	account := newAnthropicAPIKeyAccountForTest()
	body := []byte(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"sys","cache_control":{"type":"ephemeral","ttl":"5m"}}],"messages":[{"role":"user","content":"hi"}]}`)

	req, wireBody, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, account, body, "upstream-key")
	require.NoError(t, err)
	require.Equal(t, "1h", gjson.GetBytes(wireBody, "system.0.cache_control.ttl").String())
	require.Equal(t, claude.BetaExtendedCacheTTL, getHeaderRaw(req.Header, "anthropic-beta"))
}

func TestAnthropicPassthrough_ResponseHeadersPreserveAnthropicMetadataAndProtectRedactedGroups(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeUpstreamHeaders := func() http.Header {
		h := http.Header{}
		h.Set("Content-Type", "application/json")
		h.Set("Request-Id", "req_011Cxyz")
		h.Set("X-Request-Id", "xreq_011Cxyz")
		h.Set("Anthropic-Ratelimit-Requests-Limit", "1000")
		h.Set("Anthropic-Ratelimit-Tokens-Remaining", "399000")
		h.Set("Anthropic-Ratelimit-Input-Tokens-Reset", "2026-12-02T12:00:00Z")
		h.Set("Anthropic-Ratelimit-Output-Tokens-Limit", "80000")
		h.Set("Anthropic-Organization-Id", "org_011Ctenant")
		h.Set("Set-Cookie", "session=secret")
		h.Set("Location", "https://internal.upstream/redirect")
		return h
	}

	t.Run("unredacted non-streaming preserves request-id ratelimit and org id", func(t *testing.T) {
		c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
		svc := &GatewayService{cfg: &config.Config{}, rateLimitService: &RateLimitService{}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     makeUpstreamHeaders(),
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","type":"message","usage":{"input_tokens":5,"output_tokens":2}}`)),
		}
		_, err := svc.handleNonStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, newAnthropicAPIKeyAccountForTest(), "claude-sonnet-4-6")
		require.NoError(t, err)
		require.Equal(t, "req_011Cxyz", rec.Header().Get("Request-Id"))
		require.Equal(t, "xreq_011Cxyz", rec.Header().Get("X-Request-Id"))
		require.Equal(t, "1000", rec.Header().Get("Anthropic-Ratelimit-Requests-Limit"))
		require.Equal(t, "399000", rec.Header().Get("Anthropic-Ratelimit-Tokens-Remaining"))
		require.Equal(t, "2026-12-02T12:00:00Z", rec.Header().Get("Anthropic-Ratelimit-Input-Tokens-Reset"))
		require.Equal(t, "80000", rec.Header().Get("Anthropic-Ratelimit-Output-Tokens-Limit"))
		require.Equal(t, "org_011Ctenant", rec.Header().Get("Anthropic-Organization-Id"))
		require.Empty(t, rec.Header().Get("Set-Cookie"))
		require.Empty(t, rec.Header().Get("Location"))
	})

	t.Run("redacted group keeps request-id and ratelimit but withholds anthropic-organization-id", func(t *testing.T) {
		c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", true)
		svc := &GatewayService{cfg: &config.Config{}, rateLimitService: &RateLimitService{}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     makeUpstreamHeaders(),
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","type":"message","usage":{"input_tokens":5,"output_tokens":2}}`)),
		}
		_, err := svc.handleNonStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, newAnthropicAPIKeyAccountForTest(), "claude-sonnet-4-6")
		require.NoError(t, err)
		require.Equal(t, "req_011Cxyz", rec.Header().Get("Request-Id"))
		require.Equal(t, "1000", rec.Header().Get("Anthropic-Ratelimit-Requests-Limit"))
		require.Empty(t, rec.Header().Get("Anthropic-Organization-Id"))
	})

	t.Run("force_remove blocks anthropic-organization-id and request-id even when unredacted", func(t *testing.T) {
		c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
		cfg := &config.Config{
			Security: config.SecurityConfig{
				ResponseHeaders: config.ResponseHeaderConfig{
					Enabled:     true,
					ForceRemove: []string{"anthropic-organization-id", "request-id"},
				},
			},
		}
		svc := &GatewayService{
			cfg:                  cfg,
			responseHeaderFilter: compileResponseHeaderFilter(cfg),
			rateLimitService:     &RateLimitService{},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     makeUpstreamHeaders(),
			Body:       io.NopCloser(strings.NewReader(`{"id":"msg_1","type":"message","usage":{"input_tokens":5,"output_tokens":2}}`)),
		}
		_, err := svc.handleNonStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, newAnthropicAPIKeyAccountForTest(), "claude-sonnet-4-6")
		require.NoError(t, err)
		require.Empty(t, rec.Header().Get("Request-Id"))
		require.Empty(t, rec.Header().Get("Anthropic-Organization-Id"))
		require.Equal(t, "1000", rec.Header().Get("Anthropic-Ratelimit-Requests-Limit"))
	})

	t.Run("unredacted streaming preserves request-id ratelimit and org id", func(t *testing.T) {
		c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
		svc := &GatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			rateLimitService: &RateLimitService{},
		}
		headers := makeUpstreamHeaders()
		headers.Set("Content-Type", "text/event-stream")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     headers,
			Body: io.NopCloser(strings.NewReader(strings.Join([]string{
				`data: {"type":"message_start","message":{"usage":{"input_tokens":4}}}`,
				"",
				`data: {"type":"message_delta","usage":{"output_tokens":2}}`,
				"",
				`data: {"type":"message_stop"}`,
				"",
			}, "\n"))),
		}
		_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, newAnthropicAPIKeyAccountForTest(), time.Now(), "claude-sonnet-4-6")
		require.NoError(t, err)
		require.Equal(t, "req_011Cxyz", rec.Header().Get("Request-Id"))
		require.Equal(t, "1000", rec.Header().Get("Anthropic-Ratelimit-Requests-Limit"))
		require.Equal(t, "org_011Ctenant", rec.Header().Get("Anthropic-Organization-Id"))
	})
}

func TestAnthropicPassthrough_HandleErrorResponseAndRetryExhausted_RawNon400AndSafetyShields(t *testing.T) {
	gin.SetMode(gin.TestMode)

	svc := &GatewayService{cfg: &config.Config{}}
	passthroughAccount := newAnthropicAPIKeyAccountForTest()

	rawCases := []struct {
		name   string
		status int
		body   string
	}{
		{
			name:   "404 not_found_error preserves request_id",
			status: http.StatusNotFound,
			body:   `{"type":"error","error":{"type":"not_found_error","message":"model: claude-missing"},"request_id":"req_404"}`,
		},
		{
			name:   "413 request_too_large preserves details and request_id",
			status: http.StatusRequestEntityTooLarge,
			body:   `{"type":"error","error":{"type":"request_too_large","message":"Request exceeds max bytes","details":{"limit":1024}},"request_id":"req_413"}`,
		},
		{
			name:   "422 preserves status and raw body instead of rewriting to 502",
			status: http.StatusUnprocessableEntity,
			body:   `{"type":"error","error":{"type":"invalid_request_error","message":"unprocessable schema"},"request_id":"req_422"}`,
		},
		{
			name:   "429 rate_limit_error preserves raw body",
			status: http.StatusTooManyRequests,
			body:   `{"type":"error","error":{"type":"rate_limit_error","message":"slow down"},"request_id":"req_429"}`,
		},
		{
			name:   "502 string error Overloaded passes through verbatim",
			status: http.StatusBadGateway,
			body:   `{"error":"Overloaded"}`,
		},
		{
			name:   "529 overloaded_error preserves request_id",
			status: 529,
			body:   `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"},"request_id":"req_529"}`,
		},
	}

	for _, tc := range rawCases {
		t.Run("handleErrorResponse/"+tc.name, func(t *testing.T) {
			c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
			resp := &http.Response{
				StatusCode: tc.status,
				Header: http.Header{
					"Content-Type":                       []string{"application/json; charset=utf-8"},
					"Request-Id":                         []string{"req_hdr_1"},
					"Anthropic-Ratelimit-Requests-Limit": []string{"1000"},
					"Anthropic-Organization-Id":          []string{"org_118"},
					"Retry-After":                        []string{"12"},
					"Set-Cookie":                         []string{"secret=1"},
				},
				Body: io.NopCloser(bytes.NewBufferString(tc.body)),
			}

			_, err := svc.handleErrorResponse(context.Background(), resp, c, passthroughAccount, "claude-sonnet-4-6")
			require.Error(t, err)
			require.Equal(t, tc.status, rec.Code)
			require.Equal(t, tc.body, rec.Body.String())
			require.Equal(t, "req_hdr_1", rec.Header().Get("Request-Id"))
			require.Equal(t, "1000", rec.Header().Get("Anthropic-Ratelimit-Requests-Limit"))
			require.Equal(t, "org_118", rec.Header().Get("Anthropic-Organization-Id"))
			require.Equal(t, []string{"12"}, rec.Header().Values("Retry-After"))
			require.Empty(t, rec.Header().Get("Set-Cookie"))
		})

		t.Run("handleRetryExhaustedError/"+tc.name, func(t *testing.T) {
			c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
			resp := &http.Response{
				StatusCode: tc.status,
				Header: http.Header{
					"Content-Type": []string{"application/json"},
					"Request-Id":   []string{"req_retry_1"},
					"Retry-After":  []string{"15"},
				},
				Body: io.NopCloser(bytes.NewBufferString(tc.body)),
			}

			_, err := svc.handleRetryExhaustedError(context.Background(), resp, c, passthroughAccount)
			require.Error(t, err)
			require.Equal(t, tc.status, rec.Code)
			require.Equal(t, tc.body, rec.Body.String())
			require.Equal(t, "req_retry_1", rec.Header().Get("Request-Id"))
			require.Equal(t, []string{"15"}, rec.Header().Values("Retry-After"))
		})
	}

	t.Run("financial error is always shielded even on unredacted passthrough", func(t *testing.T) {
		for _, status := range []int{http.StatusPaymentRequired, http.StatusBadRequest, http.StatusTooManyRequests} {
			c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
			raw := `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API"},"request_id":"req_fin"}`
			resp := &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(raw)),
			}
			_, err := svc.handleErrorResponse(context.Background(), resp, c, passthroughAccount, "claude-sonnet-4-6")
			require.Error(t, err)
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
			require.NotContains(t, rec.Body.String(), "credit balance")
		}
	})

	t.Run("request-body budget 503 is always shielded even on unredacted passthrough", func(t *testing.T) {
		c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
		raw := `{"error":{"message":"Request body buffering capacity is exhausted; retry later","type":"overloaded_error"}}`
		resp := &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(raw)),
		}
		_, err := svc.handleErrorResponse(context.Background(), resp, c, passthroughAccount, "claude-sonnet-4-6")
		require.Error(t, err)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Contains(t, rec.Body.String(), UpstreamRequestBodyBudgetClientMessage)
		require.NotContains(t, rec.Body.String(), "buffering capacity")
	})

	t.Run("handleErrorResponse does not raw-passthrough 401 or 403 upstream auth payloads", func(t *testing.T) {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
			raw := `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_auth_direct"}`
			resp := &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/json"}, "Request-Id": []string{"req_hdr_auth"}},
				Body:       io.NopCloser(strings.NewReader(raw)),
			}
			_, err := svc.handleErrorResponse(context.Background(), resp, c, passthroughAccount, "claude-sonnet-4-6")
			require.Error(t, err)
			require.NotContains(t, rec.Body.String(), "req_auth_direct")
			require.Empty(t, rec.Header().Get("Request-Id"))
		}
	})

	t.Run("handleRetryExhaustedError still masks 401 and 403 to 502 on passthrough", func(t *testing.T) {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
			raw := `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_auth"}`
			resp := &http.Response{
				StatusCode: status,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(raw)),
			}
			_, err := svc.handleRetryExhaustedError(context.Background(), resp, c, passthroughAccount)
			require.Error(t, err)
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.NotContains(t, rec.Body.String(), "req_auth")
		}
	})

	t.Run("HTML 502 error page is wrapped to JSON rather than leaked raw", func(t *testing.T) {
		c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
		resp := &http.Response{
			StatusCode: http.StatusBadGateway,
			Header:     http.Header{"Content-Type": []string{"text/html"}},
			Body:       io.NopCloser(strings.NewReader(`<html><body>502 Bad Gateway</body></html>`)),
		}
		_, err := svc.handleErrorResponse(context.Background(), resp, c, passthroughAccount, "claude-sonnet-4-6")
		require.Error(t, err)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.True(t, gjson.ValidBytes(rec.Body.Bytes()), rec.Body.String())
		require.NotContains(t, rec.Body.String(), "<html>")
	})

	t.Run("redacted group does not raw-passthrough non-400 errors", func(t *testing.T) {
		c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", true)
		raw := `{"type":"error","error":{"type":"not_found_error","message":"model missing (request id: Synthetic123)"},"request_id":"req_secret"}`
		resp := &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(raw)),
		}
		_, err := svc.handleErrorResponse(context.Background(), resp, c, passthroughAccount, "claude-sonnet-4-6")
		require.Error(t, err)
		require.Equal(t, http.StatusNotFound, rec.Code)
		require.NotContains(t, rec.Body.String(), "Synthetic123")
		require.NotContains(t, rec.Body.String(), "req_secret")
	})
}

func TestExtractUpstreamErrorMessage_StringErrorField(t *testing.T) {
	body := []byte(`{"error":"Overloaded"}`)
	require.Equal(t, "Overloaded", extractUpstreamErrorMessage(body))

	status, errType, _, msg := WrapUpstreamErrorForClient(http.StatusBadGateway, body)
	require.Equal(t, http.StatusBadGateway, status)
	require.Equal(t, "api_error", errType)
	require.Equal(t, "Overloaded", msg)
}

func TestResolvePassthroughJSONContentType(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "plain application/json", raw: "application/json", want: "application/json"},
		{name: "with charset", raw: "application/json; charset=utf-8", want: "application/json; charset=utf-8"},
		{name: "application problem+json", raw: "application/problem+json; charset=utf-8", want: "application/problem+json; charset=utf-8"},
		{name: "rejects html smuggling +json in parameter", raw: `text/html; profile="+json"`, want: "application/json"},
		{name: "rejects application/json-seq", raw: "application/json-seq", want: "application/json"},
		{name: "rejects text/plain", raw: "text/plain; charset=utf-8", want: "application/json"},
		{name: "rejects CRLF injection", raw: "application/json\r\nX-Test: 1", want: "application/json"},
		{name: "empty defaults", raw: "", want: "application/json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			if tc.raw != "" {
				h.Set("Content-Type", tc.raw)
			}
			require.Equal(t, tc.want, ResolvePassthroughJSONContentType(h))
		})
	}
}

func TestAnthropicPassthrough_FailoverStampsAnthropicPassthroughAndCountTokensErrorPassthrough(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("forward passthrough 502 failover carries AnthropicPassthrough and headers", func(t *testing.T) {
		c, _ := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages", false)
		raw := `{"error":"Overloaded"}`
		upstream := &anthropicHTTPUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusBadGateway,
				Header: http.Header{
					"Content-Type": []string{"application/json"},
					"Request-Id":   []string{"req_failover_502"},
				},
				Body: io.NopCloser(strings.NewReader(raw)),
			},
		}
		svc := &GatewayService{
			cfg:          &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			httpUpstream: upstream,
		}
		account := newAnthropicAPIKeyAccountForTest()
		// Configure 502 as handled so it hits direct failover without 5x retry sleep.
		account.Credentials["custom_error_codes_enabled"] = true
		account.Credentials["custom_error_codes"] = []any{float64(http.StatusBadGateway)}
		parsed := &ParsedRequest{
			Body:  NewRequestBodyRef([]byte(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)),
			Model: "claude-sonnet-4-6",
		}

		res, err := svc.Forward(context.Background(), c, account, parsed)
		require.Nil(t, res)
		require.Error(t, err)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.True(t, failoverErr.AnthropicPassthrough)
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
		require.Equal(t, raw, string(failoverErr.ResponseBody))
		require.Equal(t, "req_failover_502", failoverErr.ResponseHeaders.Get("Request-Id"))
	})

	t.Run("count_tokens passthrough preserves raw JSON error and shields financial errors", func(t *testing.T) {
		c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages/count_tokens", false)
		raw := `{"type":"error","error":{"type":"invalid_request_error","message":"bad messages"},"request_id":"req_ct_400"}`
		upstream := &anthropicHTTPUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusBadRequest,
				Header: http.Header{
					"Content-Type": []string{"application/json"},
					"Request-Id":   []string{"req_ct_400"},
				},
				Body: io.NopCloser(strings.NewReader(raw)),
			},
		}
		svc := &GatewayService{
			cfg:          &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			httpUpstream: upstream,
		}
		parsed := &ParsedRequest{
			Body:  NewRequestBodyRef([]byte(`{"model":"claude-sonnet-4-6","messages":[]}`)),
			Model: "claude-sonnet-4-6",
		}
		err := svc.ForwardCountTokens(context.Background(), c, newAnthropicAPIKeyAccountForTest(), parsed)
		require.Error(t, err)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, raw, rec.Body.String())
		require.Equal(t, "req_ct_400", rec.Header().Get("Request-Id"))

		cFin, recFin := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages/count_tokens", false)
		upstreamFin := &anthropicHTTPUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusPaymentRequired,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low"}}`)),
			},
		}
		svcFin := &GatewayService{
			cfg:          &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			httpUpstream: upstreamFin,
		}
		err = svcFin.ForwardCountTokens(context.Background(), cFin, newAnthropicAPIKeyAccountForTest(), parsed)
		require.Error(t, err)
		require.Equal(t, http.StatusBadGateway, recFin.Code)
		require.Contains(t, recFin.Body.String(), UpstreamUnavailableMessage)
		require.NotContains(t, recFin.Body.String(), "credit balance")
	})

	t.Run("count_tokens passthrough unsupported 404 skips HandleUpstreamError and sets exchange deadline", func(t *testing.T) {
		c, rec := newAnthropicPassthroughTestContext(http.MethodPost, "/v1/messages/count_tokens", false)
		raw := `{"type":"error","error":{"type":"not_found_error","message":"count_tokens endpoint not found"}}`
		upstream := &anthropicHTTPUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(raw)),
			},
		}
		repo := &epAccountRepo{}
		account := newAnthropicAPIKeyAccountForTest()
		account.Credentials["temp_unschedulable_enabled"] = true
		account.Credentials["temp_unschedulable_rules"] = []any{
			map[string]any{
				"error_code":       float64(http.StatusNotFound),
				"keywords":         []any{"not found"},
				"duration_minutes": float64(10),
			},
		}
		cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
		svc := &GatewayService{
			cfg:              cfg,
			httpUpstream:     upstream,
			rateLimitService: &RateLimitService{accountRepo: repo, cfg: cfg},
		}
		parsed := &ParsedRequest{
			Body:  NewRequestBodyRef([]byte(`{"model":"claude-sonnet-4-6","messages":[]}`)),
			Model: "claude-sonnet-4-6",
		}
		err := svc.ForwardCountTokens(context.Background(), c, account, parsed)
		require.NoError(t, err)
		require.Equal(t, http.StatusNotFound, rec.Code)
		require.Contains(t, rec.Body.String(), "count_tokens endpoint is not supported by upstream")
		require.Equal(t, 0, repo.tempCalls, "unsupported count_tokens 404 must not trigger temp-unschedulable")
		require.Equal(t, 0, repo.setErrCalls, "unsupported count_tokens 404 must not mark account error")
		require.NotNil(t, upstream.lastReq)
		_, hasDeadline := upstream.lastReq.Context().Deadline()
		require.True(t, hasDeadline, "passthrough count_tokens request must carry a total exchange deadline")
	})
}
