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
