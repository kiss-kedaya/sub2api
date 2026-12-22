//go:build unit

package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	handlerSIWCAgentMessage400 = `{"error":{"code":"subscription_sharing_unsupported_capability","message":"input[190]: SIWC cannot preserve agent_message routing and opaque content","param":"input","type":"invalid_request_error"}}`
	handlerSIWCSearch424       = `{"error":{"code":"siwc_search_incomplete","message":"SIWC search did not finish all steps; prior or uncertain consumption was not replayed","retryable":false,"type":"upstream_error"}}`
	handlerSIWCResponsesOK     = `{"id":"resp_siwc_ok","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"recovered"}]}],"usage":{"input_tokens":10,"output_tokens":5}}`
)

func siwcTestAccounts(count int) []service.Account {
	accounts := make([]service.Account, 0, count)
	for i := 0; i < count; i++ {
		accounts = append(accounts, service.Account{
			ID:          int64(i + 1),
			Name:        fmt.Sprintf("openai-account-%d", i+1),
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Priority:    i,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": fmt.Sprintf("https://upstream-%d.example", i+1),
			},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses),
			},
		})
	}
	return accounts
}

func newSIWCAlphaSearchContext(t *testing.T, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	groupID := int64(109)
	req := httptest.NewRequest(http.MethodPost, "/v1/alpha/search", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = req
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:      99,
		GroupID: &groupID,
		Group: &service.Group{
			ID:       groupID,
			Platform: service.PlatformOpenAI,
			Status:   service.StatusActive,
			Hydrated: true,
		},
		User: &service.User{ID: 100},
	})
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 100, Concurrency: 0})
	return c, rec
}

func TestResponsesSIWCUnsupportedCapabilitySwitchesAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			accounts := siwcTestAccounts(2)
			before, err := json.Marshal(accounts)
			require.NoError(t, err)

			okBody := handlerSIWCResponsesOK
			okContentType := "application/json"
			if stream {
				okContentType = "text/event-stream"
				okBody = "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_siwc_ok\",\"status\":\"in_progress\"}}\n\n" +
					"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"recovered\"}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + handlerSIWCResponsesOK + "}\n\n"
			}

			upstream := newAstraProCapturedUpstream(
				&http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(handlerSIWCAgentMessage400)),
				},
				&http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{okContentType}},
					Body:       io.NopCloser(strings.NewReader(okBody)),
				},
			)
			h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
			reqBody := fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":%t,"input":"hello"}`, stream)
			c, rec := newAstraProFailoverContext(t, reqBody)

			h.Responses(c)

			urls, accountIDs, _ := upstream.snapshot()
			require.Equal(t, []int64{1, 2}, accountIDs, "SIWC 400 must rotate once without replaying account 1")
			require.Equal(t, []string{
				"https://upstream-1.example/v1/responses",
				"https://upstream-2.example/v1/responses",
			}, urls)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, rec.Body.String(), "recovered")
			require.NotContains(t, rec.Body.String(), "subscription_sharing_unsupported_capability")
			require.Empty(t, repo.errorIDs())
			require.Empty(t, repo.rateLimitedAccountIDs())

			after, err := json.Marshal(accounts)
			require.NoError(t, err)
			require.JSONEq(t, string(before), string(after), "SIWC failover must not mutate account state")
		})
	}
}

func TestResponsesSIWCUnsupportedCapabilityExhaustedPreserves400(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name    string
		stream  bool
		started bool
	}{
		{"json", false, false},
		{"stream_not_started", true, false},
		{"stream_keepalive", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts := siwcTestAccounts(2)
			upstream := newAstraProCapturedUpstream(
				&http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(handlerSIWCAgentMessage400)),
				},
				&http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(handlerSIWCAgentMessage400)),
				},
			)
			h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
			reqBody := fmt.Sprintf(`{"model":"gpt-6.3-astra","stream":%t,"input":"hello"}`, tc.stream)
			c, rec := newAstraProFailoverContext(t, reqBody)
			if tc.started {
				_, err := c.Writer.WriteString(": keepalive\n\n")
				require.NoError(t, err)
				c.Writer.Flush()
			}

			h.Responses(c)

			_, accountIDs, _ := upstream.snapshot()
			require.Equal(t, []int64{1, 2}, accountIDs)
			if tc.started {
				require.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.failed\n"))
				require.Contains(t, rec.Body.String(), "subscription_sharing_unsupported_capability")
			} else {
				require.Equal(t, http.StatusBadRequest, rec.Code)
				require.True(t, json.Valid(rec.Body.Bytes()))
				require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
				require.Equal(t, "subscription_sharing_unsupported_capability", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
				require.Equal(t, "input", gjson.GetBytes(rec.Body.Bytes(), "error.param").String())
				require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "SIWC cannot preserve agent_message")
			}
			require.Empty(t, repo.errorIDs())
			require.Empty(t, repo.rateLimitedAccountIDs())
		})
	}
}

func TestHandleAnthropicFailoverExhaustedSIWC(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("400_capability", func(t *testing.T) {
		c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6.3-astra","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`)
		h := &OpenAIGatewayHandler{}
		h.handleAnthropicFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:       http.StatusBadRequest,
			ResponseBody:     []byte(handlerSIWCAgentMessage400),
			Stage:            service.GatewayFailureStageRequestCompatibility,
			Scope:            service.GatewayFailureScopeRequest,
			Reason:           service.OpenAISubscriptionSharingUnsupportedCapabilityReason,
			ClientStatusCode: http.StatusBadRequest,
			ClientMessage:    "input[190]: SIWC cannot preserve agent_message routing and opaque content",
		}, false)

		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
		require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "SIWC cannot preserve agent_message")
	})

	t.Run("424_search_incomplete", func(t *testing.T) {
		c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6.3-astra","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`)
		h := &OpenAIGatewayHandler{}
		h.handleAnthropicFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:       http.StatusFailedDependency,
			ResponseBody:     []byte(handlerSIWCSearch424),
			Stage:            service.GatewayFailureStageRequestCompatibility,
			Scope:            service.GatewayFailureScopeRequest,
			Reason:           service.OpenAISIWCSearchIncompleteReason,
			ClientStatusCode: http.StatusFailedDependency,
			ClientMessage:    "SIWC search did not finish all steps; prior or uncertain consumption was not replayed",
		}, false)

		require.Equal(t, http.StatusFailedDependency, rec.Code)
		require.Equal(t, "api_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
		require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "SIWC search did not finish all steps")
	})
}

func TestAlphaSearchSIWCSearchIncompleteSwitchesAccountAndExhausts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reqBody := `{"id":"search-siwc","model":"gpt-6.3-astra","commands":{"search_query":[{"q":"openai status"}]}}`

	t.Run("switches_to_second_account", func(t *testing.T) {
		accounts := siwcTestAccounts(2)
		upstream := newAstraProCapturedUpstream(
			&http.Response{
				StatusCode: http.StatusFailedDependency,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(handlerSIWCSearch424)),
			},
			&http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"output":"search recovered"}`)),
			},
		)
		h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
		c, rec := newSIWCAlphaSearchContext(t, reqBody)

		h.AlphaSearch(c)

		urls, accountIDs, _ := upstream.snapshot()
		require.Equal(t, []int64{1, 2}, accountIDs)
		require.Equal(t, []string{
			"https://upstream-1.example/v1/alpha/search",
			"https://upstream-2.example/v1/alpha/search",
		}, urls)
		require.Equal(t, http.StatusOK, rec.Code)
		require.JSONEq(t, `{"output":"search recovered"}`, rec.Body.String())
		require.Empty(t, repo.errorIDs())
		require.Empty(t, repo.rateLimitedAccountIDs())
	})

	t.Run("exhausted_preserves_424", func(t *testing.T) {
		accounts := siwcTestAccounts(2)
		upstream := newAstraProCapturedUpstream(
			&http.Response{
				StatusCode: http.StatusFailedDependency,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(handlerSIWCSearch424)),
			},
			&http.Response{
				StatusCode: http.StatusFailedDependency,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(handlerSIWCSearch424)),
			},
		)
		h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
		c, rec := newSIWCAlphaSearchContext(t, reqBody)

		h.AlphaSearch(c)

		_, accountIDs, _ := upstream.snapshot()
		require.Equal(t, []int64{1, 2}, accountIDs)
		require.Equal(t, http.StatusFailedDependency, rec.Code)
		require.Equal(t, "siwc_search_incomplete", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
		require.False(t, gjson.GetBytes(rec.Body.Bytes(), "error.retryable").Bool())
		require.Empty(t, repo.errorIDs())
		require.Empty(t, repo.rateLimitedAccountIDs())
	})
}

func TestHandleFailoverExhausted_SIWCResponseEnvelopePreserved(t *testing.T) {
	gin.SetMode(gin.TestMode)
	wrappedBody := []byte(`{"response":{"error":{"code":"subscription_sharing_unsupported_capability","type":"invalid_request_error","param":"input","message":"SIWC wrapped envelope"}}}`)
	c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6.3-astra","stream":false,"input":"hello"}`)
	h := &OpenAIGatewayHandler{}

	h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
		StatusCode:       http.StatusBadRequest,
		ResponseBody:     wrappedBody,
		Stage:            service.GatewayFailureStageRequestCompatibility,
		Scope:            service.GatewayFailureScopeRequest,
		Reason:           service.OpenAISubscriptionSharingUnsupportedCapabilityReason,
		ClientStatusCode: http.StatusBadRequest,
	}, false)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Equal(t, "subscription_sharing_unsupported_capability", gjson.GetBytes(rec.Body.Bytes(), "error.code").String())
	require.Equal(t, "input", gjson.GetBytes(rec.Body.Bytes(), "error.param").String())
	require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "SIWC wrapped envelope")
}

func TestResponsesCodexUnsupportedCapabilityAutoDetectsAndBypassesNextRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := siwcTestAccounts(2)
	codex400 := `{"error":{"code":"codex_unsupported_capability","message":"User codex supports text, image, and file input. Remove unsupported content or use an API key instead.","param":"input","type":"invalid_request_error"}}`
	upstream := newAstraProCapturedUpstream(
		&http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(codex400)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(handlerSIWCResponsesOK)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(handlerSIWCResponsesOK)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(handlerSIWCResponsesOK)),
		},
	)
	h, repo := newSolToolsFailoverHandler(t, accounts, upstream)

	audioReq := `{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]}]}`
	textReq := `{"model":"gpt-6.3-astra","stream":false,"input":"plain text works on codex"}`

	// Request 1: audio hits account 1 -> codex_unsupported_capability -> auto-detect + failover to account 2.
	c1, rec1 := newAstraProFailoverContext(t, audioReq)
	h.Responses(c1)
	require.Equal(t, http.StatusOK, rec1.Code)

	// Request 2: subsequent audio request skips account 1 directly and hits account 2.
	c2, rec2 := newAstraProFailoverContext(t, audioReq)
	h.Responses(c2)
	require.Equal(t, http.StatusOK, rec2.Code)

	// Request 3: ordinary text request still uses priority-1 account 1.
	c3, rec3 := newAstraProFailoverContext(t, textReq)
	h.Responses(c3)
	require.Equal(t, http.StatusOK, rec3.Code)

	_, accountIDs, _ := upstream.snapshot()
	require.Equal(t, []int64{1, 2, 2, 1}, accountIDs)
	require.Empty(t, repo.errorIDs())
	require.Empty(t, repo.rateLimitedAccountIDs())
}

func TestResponsesMultimodalUnsupportedAutoDetectsAndBypassesNextRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := siwcTestAccounts(2)
	mm400 := `{"error":{"message":"This upstream does not support image input","type":"invalid_request_error"}}`
	upstream := newAstraProCapturedUpstream(
		&http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(mm400)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(handlerSIWCResponsesOK)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(handlerSIWCResponsesOK)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(handlerSIWCResponsesOK)),
		},
	)
	h, repo := newSolToolsFailoverHandler(t, accounts, upstream)

	imageReq := `{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"describe"},{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`
	textReq := `{"model":"gpt-6.3-astra","stream":false,"input":"plain text works"}`

	// Request 1: image hits account 1 -> 400 unsupported image input -> auto-detect + failover to account 2.
	c1, rec1 := newAstraProFailoverContext(t, imageReq)
	h.Responses(c1)
	require.Equal(t, http.StatusOK, rec1.Code)

	// Request 2: subsequent image request skips account 1 directly and hits account 2.
	c2, rec2 := newAstraProFailoverContext(t, imageReq)
	h.Responses(c2)
	require.Equal(t, http.StatusOK, rec2.Code)

	// Request 3: ordinary text request still uses priority-1 account 1.
	c3, rec3 := newAstraProFailoverContext(t, textReq)
	h.Responses(c3)
	require.Equal(t, http.StatusOK, rec3.Code)

	_, accountIDs, _ := upstream.snapshot()
	require.Equal(t, []int64{1, 2, 2, 1}, accountIDs)
	require.Empty(t, repo.errorIDs())
	require.Empty(t, repo.rateLimitedAccountIDs())
}

func TestResponsesCodexUpstreamRouteUnavailableSwitchesAndSanitizesExhausted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	route400 := `{"error":{"code":"codex_upstream_route_unavailable","message":"当前账号的请求路径已关闭或不支持所选模型，请启用禁用换号功能并配置可用路径，或新开对话。","type":"invalid_request_error"}}`

	t.Run("switches_to_second_account_without_disabling_first", func(t *testing.T) {
		accounts := siwcTestAccounts(2)
		upstream := newAstraProCapturedUpstream(
			&http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(route400)),
			},
			&http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(handlerSIWCResponsesOK)),
			},
		)
		h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
		c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6.3-astra","stream":false,"input":"hello"}`)

		h.Responses(c)

		_, accountIDs, _ := upstream.snapshot()
		require.Equal(t, []int64{1, 2}, accountIDs)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "recovered")
		require.NotContains(t, rec.Body.String(), "当前账号的请求路径已关闭")
		require.Empty(t, repo.errorIDs())
		require.Empty(t, repo.rateLimitedAccountIDs())
	})

	t.Run("exhausted_returns_sanitized_502_without_leaking_admin_text", func(t *testing.T) {
		accounts := siwcTestAccounts(2)
		upstream := newAstraProCapturedUpstream(
			&http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(route400)),
			},
			&http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(route400)),
			},
		)
		h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
		c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6.3-astra","stream":false,"input":"hello"}`)

		h.Responses(c)

		_, accountIDs, _ := upstream.snapshot()
		require.Equal(t, []int64{1, 2}, accountIDs)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Equal(t, "upstream_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
		require.Equal(t, "Upstream service temporarily unavailable", gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
		require.NotContains(t, rec.Body.String(), "当前账号的请求路径已关闭")
		require.NotContains(t, rec.Body.String(), "禁用换号")
		require.Empty(t, repo.errorIDs())
		require.Empty(t, repo.rateLimitedAccountIDs())
	})

	t.Run("anthropic_exhausted_returns_sanitized_502", func(t *testing.T) {
		c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6.3-astra","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`)
		h := &OpenAIGatewayHandler{}
		h.handleAnthropicFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:       http.StatusBadRequest,
			ResponseBody:     []byte(route400),
			Reason:           service.OpenAICodexUpstreamRouteUnavailableReason,
			ClientStatusCode: http.StatusBadGateway,
			ClientMessage:    "Upstream service temporarily unavailable",
		}, false)

		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Equal(t, "api_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
		require.Equal(t, "Upstream service temporarily unavailable", gjson.GetBytes(rec.Body.Bytes(), "error.message").String())
		require.NotContains(t, rec.Body.String(), "当前账号的请求路径已关闭")
	})
}

func TestResponsesStreamCodexCapabilityFailedEventFailsOverAndAutoDetects(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := siwcTestAccounts(2)
	sseFailed := "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_fail_1\",\"status\":\"failed\",\"error\":{\"code\":\"codex_unsupported_capability\",\"type\":\"invalid_request_error\",\"param\":\"input\",\"message\":\"User codex supports text, image, and file input. Remove unsupported content or use an API key instead.\"}}}\n\n"
	sseOK := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_siwc_ok\",\"status\":\"in_progress\"}}\n\n" +
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"recovered\"}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + handlerSIWCResponsesOK + "}\n\n"

	upstream := newAstraProCapturedUpstream(
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseFailed)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseOK)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseOK)),
		},
	)
	h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
	audioStreamReq := `{"model":"gpt-6.3-astra","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_audio","input_audio":{"data":"AA==","format":"wav"}}]}]}`

	// First request: SSE response.failed on account 1 triggers auto-detect + failover to account 2.
	c1, rec1 := newAstraProFailoverContext(t, audioStreamReq)
	h.Responses(c1)
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Contains(t, rec1.Body.String(), "recovered")
	require.NotContains(t, rec1.Body.String(), "codex_unsupported_capability")

	// Second request: auto-detected UnsupportedInput skips account 1 directly.
	c2, rec2 := newAstraProFailoverContext(t, audioStreamReq)
	h.Responses(c2)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Contains(t, rec2.Body.String(), "recovered")

	_, accountIDs, _ := upstream.snapshot()
	require.Equal(t, []int64{1, 2, 2}, accountIDs)
	require.Empty(t, repo.errorIDs())
	require.Empty(t, repo.rateLimitedAccountIDs())
}

func TestResponsesVideoReadFastFailReturnsImmediateHTTP400AndCleanCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	accounts := siwcTestAccounts(2)
	const videoRead400 = `{"error":{"message":"Unsupported tool type: video_read","type":"invalid_request_error"}}`
	const videoReadReq = `{"model":"gpt-6.3-astra","stream":true,"store":false,"tools":[{"type":"video_read","execution":"client"}],"input":[{"role":"user","content":[{"type":"input_video_reference","execution":"client","video_id":"clip"},{"type":"input_text","text":"inspect"}]}]}`

	upstream := newAstraProCapturedUpstream(
		&http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(videoRead400)),
		},
		&http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(videoRead400)),
		},
	)
	h, repo := newSolToolsFailoverHandler(t, accounts, upstream)

	// Request 1 (cold cache): tries both accounts, learns VideoRead unsupported,
	// and emits video_read_not_supported instead of subscription_sharing_unsupported_capability.
	c1, rec1 := newAstraProFailoverContext(t, videoReadReq)
	h.Responses(c1)
	require.Equal(t, http.StatusBadRequest, rec1.Code)
	require.Equal(t, "invalid_request_error", gjson.GetBytes(rec1.Body.Bytes(), "error.type").String())
	require.Equal(t, "video_read_not_supported", gjson.GetBytes(rec1.Body.Bytes(), "error.code").String())
	require.Equal(t, "Unsupported tool type: video_read", gjson.GetBytes(rec1.Body.Bytes(), "error.message").String())
	require.NotContains(t, rec1.Body.String(), "subscription_sharing_unsupported_capability")

	// Request 2 (warm cache): fast-fails immediately with HTTP 400 and ZERO upstream calls.
	c2, rec2 := newAstraProFailoverContext(t, videoReadReq)
	h.Responses(c2)
	require.Equal(t, http.StatusBadRequest, rec2.Code)
	require.Equal(t, "invalid_request_error", gjson.GetBytes(rec2.Body.Bytes(), "error.type").String())
	require.Equal(t, "video_read_not_supported", gjson.GetBytes(rec2.Body.Bytes(), "error.code").String())
	require.Equal(t, "Unsupported tool type: video_read", gjson.GetBytes(rec2.Body.Bytes(), "error.message").String())

	_, accountIDs, _ := upstream.snapshot()
	require.Equal(t, []int64{1, 2}, accountIDs, "second request must fast-fail without hitting upstream")
	require.Empty(t, repo.errorIDs())
	require.Empty(t, repo.rateLimitedAccountIDs())

	// Post-keepalive stream exhaustion also emits video_read_not_supported (never subscription_sharing_unsupported_capability).
	c3, rec3 := newAstraProFailoverContext(t, videoReadReq)
	h.handleFailoverExhausted(c3, &service.UpstreamFailoverError{
		StatusCode:       http.StatusBadRequest,
		ResponseBody:     []byte(videoRead400),
		Reason:           service.OpenAISubscriptionSharingUnsupportedCapabilityReason,
		ClientStatusCode: http.StatusBadRequest,
		ClientMessage:    "Unsupported tool type: video_read",
	}, true)
	require.Contains(t, rec3.Body.String(), `"code":"video_read_not_supported"`)
	require.NotContains(t, rec3.Body.String(), "subscription_sharing_unsupported_capability")
}

func TestResponsesFakeTTFTSpaceBeforeCodexAudioFailedFailsOverAndFastFails400(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fakeTTFTSSEFailed := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_ft_av","status":"in_progress"}}`,
		"",
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","sequence_number":1,"item":{"id":"item_1","type":"message","role":"assistant","status":"in_progress","content":[]}}`,
		"",
		`event: response.content_part.added`,
		`data: {"type":"response.content_part.added","sequence_number":2,"part":{"type":"output_text","text":""}}`,
		"",
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","sequence_number":3,"delta":" "}`,
		"",
		`event: response.output_text.done`,
		`data: {"type":"response.output_text.done","sequence_number":4,"text":" "}`,
		"",
		`event: response.content_part.done`,
		`data: {"type":"response.content_part.done","sequence_number":5,"part":{"type":"output_text","text":" "}}`,
		"",
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","sequence_number":6,"item":{"id":"item_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":" "}]}}`,
		"",
		`event: response.failed`,
		`data: {"response":{"created_at":1797947338,"error":{"code":"codex_unsupported_capability","message":"codex 暂不支持音频或视频输入"},"id":"resp_ft_av","model":"gpt-6.3-astra","object":"response","output":[{"content":[{"annotations":[],"logprobs":[],"text":" ","type":"output_text"}],"id":"item_1","role":"assistant","status":"completed","type":"message"}],"status":"failed"},"sequence_number":8,"type":"response.failed"}`,
		"",
	}, "\n")
	audioStreamReq := `{"model":"gpt-6.3-astra","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_audio","audio_url":"data:audio/wav;base64,UklG"}]}]}`

	t.Run("recovers_within_same_group", func(t *testing.T) {
		accounts := siwcTestAccounts(2)
		sseOK := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_siwc_ok\",\"status\":\"in_progress\"}}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"recovered\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + handlerSIWCResponsesOK + "}\n\n"
		upstream := newAstraProCapturedUpstream(
			&http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(fakeTTFTSSEFailed)),
			},
			&http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseOK)),
			},
		)
		h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
		c, rec := newAstraProFailoverContext(t, audioStreamReq)
		h.Responses(c)

		_, accountIDs, _ := upstream.snapshot()
		require.Equal(t, []int64{1, 2}, accountIDs)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "recovered")
		require.NotContains(t, rec.Body.String(), `"delta":" "`)
		require.NotContains(t, rec.Body.String(), "codex_unsupported_capability")
		require.Empty(t, repo.errorIDs())
		require.Empty(t, repo.rateLimitedAccountIDs())
	})

	t.Run("all_unsupported_returns_http_400_json_then_fast_fails", func(t *testing.T) {
		accounts := siwcTestAccounts(2)
		codexAV400 := `{"error":{"code":"codex_unsupported_capability","message":"codex 暂不支持音频或视频输入","type":"invalid_request_error"}}`
		upstream := newAstraProCapturedUpstream(
			&http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(codexAV400)),
			},
			&http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(fakeTTFTSSEFailed)),
			},
		)
		h, repo := newSolToolsFailoverHandler(t, accounts, upstream)

		// Request 1: account 1 returns 400 JSON, account 2 sends fake-space SSE + response.failed.
		// Neither leaks HTTP 200 SSE; client gets clean HTTP 400 JSON.
		c1, rec1 := newAstraProFailoverContext(t, audioStreamReq)
		h.Responses(c1)
		require.Equal(t, http.StatusBadRequest, rec1.Code)
		require.True(t, json.Valid(rec1.Body.Bytes()), "must return HTTP 400 JSON instead of 200 SSE response.failed")
		require.Equal(t, "invalid_request_error", gjson.GetBytes(rec1.Body.Bytes(), "error.type").String())
		require.Equal(t, "codex_unsupported_capability", gjson.GetBytes(rec1.Body.Bytes(), "error.code").String())
		require.Contains(t, gjson.GetBytes(rec1.Body.Bytes(), "error.message").String(), "codex 暂不支持音频或视频输入")

		// Request 2: warm cache fast-fails immediately with HTTP 400 JSON and ZERO upstream calls.
		c2, rec2 := newAstraProFailoverContext(t, audioStreamReq)
		h.Responses(c2)
		require.Equal(t, http.StatusBadRequest, rec2.Code)
		require.True(t, json.Valid(rec2.Body.Bytes()))
		require.Equal(t, "invalid_request_error", gjson.GetBytes(rec2.Body.Bytes(), "error.type").String())
		require.Equal(t, "audio_input_not_supported", gjson.GetBytes(rec2.Body.Bytes(), "error.code").String())

		_, accountIDs, _ := upstream.snapshot()
		require.Equal(t, []int64{1, 2}, accountIDs, "second request must fast-fail without hitting upstream")
		require.Empty(t, repo.errorIDs())
		require.Empty(t, repo.rateLimitedAccountIDs())
	})
}
