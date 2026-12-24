//go:build unit

package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const solToolsTestResponse = `{"id":"resp_tools","object":"response","model":"gpt-6.1-sol","status":"completed","output":[{"id":"fc_lookup","type":"function_call","call_id":"call_lookup","name":"lookup","arguments":"{}","status":"completed"}],"usage":{"input_tokens":1,"output_tokens":1}}`

// A Sol/Terra tool request that lands on a Chat-Completions-only account must be
// retried on the next account instead of committing the 400: mixed groups must
// reach a Responses-capable account even with group conversion enabled.
func TestResponsesSolToolsSwitchAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			accounts := solToolsTestAccounts(true, false)
			before, err := json.Marshal(accounts)
			require.NoError(t, err)
			response := solToolsTestResponse
			contentType := "application/json"
			if stream {
				contentType = "text/event-stream"
				response = "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_tools\",\"status\":\"in_progress\"}}\n\n" +
					"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"fc_lookup\",\"output_index\":0,\"delta\":\"{}\"}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":" + solToolsTestResponse + "}\n\n"
			}
			upstream := newAstraProCapturedUpstream(&http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{contentType}},
				Body: io.NopCloser(strings.NewReader(response)),
			})
			h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
			body := solToolsTestRequest(stream)
			c, rec := newAstraProFailoverContext(t, body)

			h.Responses(c)

			urls, accountIDs, bodies := upstream.snapshot()
			require.Equal(t, []int64{2}, accountIDs, "the first account is incompatible, not an upstream attempt")
			require.Equal(t, []string{"https://upstream.example/v1/responses"}, urls)
			require.Len(t, bodies, 1)
			require.Equal(t, "gpt-6.1-sol", gjson.GetBytes(bodies[0], "model").String())
			require.JSONEq(t, gjson.Get(body, "tools").Raw, gjson.GetBytes(bodies[0], "tools").Raw)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, rec.Body.String(), "function_call")
			require.NotContains(t, rec.Body.String(), "response.failed")
			require.NotContains(t, rec.Body.String(), "only supports Chat Completions")
			require.GreaterOrEqual(t, repo.selectorCalls(), 1)
			require.Empty(t, repo.errorIDs())
			require.Empty(t, repo.rateLimitedAccountIDs())
			after, err := json.Marshal(accounts)
			require.NoError(t, err)
			require.JSONEq(t, string(before), string(after), "routing must not change capability flags, models or scheduling")
		})
	}
}

// When every account is Chat-Completions-only the client still receives exactly
// one error, in the right protocol shape, and the accounts keep their state.
func TestResponsesSolToolsFailoverExhausted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name           string
		stream         bool
		started        bool
		maxSwitches    int
		wantSelections int
	}{
		{"json", false, false, 10, 3},
		{"stream_not_started", true, false, 10, 3},
		{"stream_keepalive", true, true, 10, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := newAstraProCapturedUpstream()
			accounts := solToolsTestAccounts(true, true)
			before, err := json.Marshal(accounts)
			require.NoError(t, err)
			h, repo := newSolToolsFailoverHandler(t, accounts, upstream)
			h.maxAccountSwitches = tc.maxSwitches
			c, rec := newAstraProFailoverContext(t, solToolsTestRequest(tc.stream))
			if tc.started {
				_, err := c.Writer.WriteString(": keepalive\n\n")
				require.NoError(t, err)
				c.Writer.Flush()
			}

			h.Responses(c)

			_, accountIDs, _ := upstream.snapshot()
			require.Empty(t, accountIDs)
			if tc.started {
				require.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.failed\n"))
				require.True(t, strings.HasPrefix(rec.Body.String(), ": keepalive\n\nevent: response.failed\n"))
			} else {
				require.Equal(t, http.StatusBadRequest, rec.Code)
				require.True(t, json.Valid(rec.Body.Bytes()), "must not append SSE to a JSON error")
				require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
			}
			require.Contains(t, rec.Body.String(), "gpt-6.1-sol")
			_, hasUpstreamError := c.Get(service.OpsUpstreamStatusCodeKey)
			require.False(t, hasUpstreamError, "local incompatibility must not be recorded as an upstream HTTP failure")
			require.Equal(t, tc.wantSelections, repo.selectorCalls())
			require.Empty(t, repo.errorIDs())
			require.Empty(t, repo.rateLimitedAccountIDs())
			after, err := json.Marshal(accounts)
			require.NoError(t, err)
			require.JSONEq(t, string(before), string(after), "exhaustion must not change account state")
		})
	}
}

// The guard only fires for tool calls: plain-text Sol requests keep using the
// Chat-Completions-only account through the existing bridge.
func TestResponsesSolPlainTextStillUsesChatAccount(t *testing.T) {
	upstream := newAstraProCapturedUpstream(&http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"id":"chat_sol","model":"gpt-6.1-sol","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)),
	})
	h, repo := newSolToolsFailoverHandler(t, solToolsTestAccounts(true), upstream)
	c, rec := newAstraProFailoverContext(t, `{"model":"public-alias","input":"hello","stream":false}`)

	h.Responses(c)

	urls, accountIDs, _ := upstream.snapshot()
	require.Equal(t, []int64{1}, accountIDs)
	require.Equal(t, []string{"https://upstream.example/v1/chat/completions"}, urls)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "ok", gjson.GetBytes(rec.Body.Bytes(), "output.0.content.0.text").String())
	require.Equal(t, 1, repo.selectorCalls())
}

func solToolsTestRequest(stream bool) string {
	return fmt.Sprintf(`{"model":"public-alias","input":"hello","stream":%t,"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`, stream)
}

// /v1/messages exhaustion must surface the local incompatibility once, as an
// Anthropic invalid_request_error, without claiming an upstream HTTP failure.
func TestHandleAnthropicFailoverExhaustedResponsesToolsUnsupported(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, rec := newAstraProFailoverContext(t, `{"model":"public-alias","max_tokens":8,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}]}`)
	h := &OpenAIGatewayHandler{}

	h.handleAnthropicFailoverExhausted(c, &service.UpstreamFailoverError{
		StatusCode:       http.StatusBadRequest,
		Stage:            service.GatewayFailureStageRequestCompatibility,
		Scope:            service.GatewayFailureScopeRequest,
		Reason:           service.OpenAIResponsesToolsUnsupportedReason,
		ClientStatusCode: http.StatusBadRequest,
		ClientMessage:    "gpt-6.1-sol requires Responses for tool calls; this account only supports Chat Completions",
	}, false)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "gpt-6.1-sol requires Responses for tool calls")
	require.NotContains(t, rec.Body.String(), "event:", "a non-streaming client gets JSON only")
	_, hasUpstreamError := c.Get(service.OpsUpstreamStatusCodeKey)
	require.False(t, hasUpstreamError, "local incompatibility must not be recorded as an upstream HTTP failure")
}

// solToolsTestAccounts builds one API-key OpenAI account per flag. false forces
// the Chat-Completions-only bridge (the incompatible case), true forces native
// Responses so the switched-to account can answer a tool request.
func solToolsTestAccounts(chatCompletionsOnly ...bool) []service.Account {
	accounts := make([]service.Account, 0, len(chatCompletionsOnly))
	for i, ccOnly := range chatCompletionsOnly {
		mode := openai_compat.ResponsesSupportModeForceResponses
		if ccOnly {
			mode = openai_compat.ResponsesSupportModeForceChatCompletions
		}
		accounts = append(accounts, service.Account{
			ID: int64(i + 1), Name: fmt.Sprintf("sol-account-%d", i+1),
			Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true, Priority: i,
			Credentials: map[string]any{
				"api_key": "test-key", "base_url": "https://upstream.example",
				"model_mapping": map[string]any{"public-alias": "gpt-6.1-sol"},
			},
			Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(mode)},
		})
	}
	return accounts
}

func newSolToolsFailoverHandler(t *testing.T, accounts []service.Account, upstream service.HTTPUpstream) (*OpenAIGatewayHandler, *grokCredentialHandlerRepo) {
	t.Helper()
	cfg := &config.Config{RunMode: config.RunModeSimple}
	repo := &grokCredentialHandlerRepo{accounts: accounts}
	gateway := service.NewOpenAIGatewayService(
		repo, nil, nil, nil, nil, nil, nil, cfg,
		nil, nil, nil, nil, nil, upstream, nil, nil, nil, nil, nil, nil, nil, nil,
	)
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	h := NewOpenAIGatewayHandler(
		gateway, service.NewConcurrencyService(nil), billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil, cfg,
	)
	h.maxAccountSwitches = 10
	return h, repo
}

// Regression test for Ticket #528: when an upstream relay returns 404
// `Model "gpt-6.3-astra" is not supported by any configured account in this group`,
// the gateway must NOT falsely downgrade /v1/responses to /v1/chat/completions
// (which emits bogus 400 "only supports Chat Completions"); it must fail over to
// another healthy Responses account in the group, or return the genuine 404 when
// all accounts fail.
func TestResponsesUpstreamRelayModel404FailsOverInsteadOfFalseChatFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const relayModel404 = `{"error":{"message":"Model \"gpt-6.3-astra\" is not supported by any configured account in this group","type":"not_found_error"}}`
	const astraOK = `{"id":"resp_astra_ok","object":"response","model":"gpt-6.3-astra","status":"completed","output":[{"id":"fc_lookup","type":"function_call","call_id":"call_lookup","name":"lookup","arguments":"{}","status":"completed"}],"usage":{"input_tokens":1,"output_tokens":1}}`
	const reqBody = `{"model":"gpt-6.3-astra","input":"hello","stream":false,"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`

	makeAccounts := func() []service.Account {
		return []service.Account{
			{
				ID: 1, Name: "relay-1", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true, Priority: 0,
				Credentials: map[string]any{"api_key": "test-key-1", "base_url": "https://upstream.example"},
			},
			{
				ID: 2, Name: "relay-2", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true, Priority: 1,
				Credentials: map[string]any{"api_key": "test-key-2", "base_url": "https://upstream.example"},
			},
		}
	}

	t.Run("rotates to healthy account and succeeds", func(t *testing.T) {
		upstream := newAstraProCapturedUpstream(
			&http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(relayModel404)),
			},
			&http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(astraOK)),
			},
		)
		h, _ := newSolToolsFailoverHandler(t, makeAccounts(), upstream)
		c, rec := newAstraProFailoverContext(t, reqBody)

		h.Responses(c)

		urls, accountIDs, _ := upstream.snapshot()
		require.Equal(t, []int64{1, 2}, accountIDs)
		require.Equal(t, []string{"https://upstream.example/v1/responses", "https://upstream.example/v1/responses"}, urls)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "function_call")
		require.NotContains(t, rec.Body.String(), "only supports Chat Completions")
	})

	t.Run("exhausted returns genuine upstream 404 never chat-only 400", func(t *testing.T) {
		upstream := newAstraProCapturedUpstream(
			&http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(relayModel404)),
			},
			&http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(relayModel404)),
			},
		)
		h, _ := newSolToolsFailoverHandler(t, makeAccounts(), upstream)
		c, rec := newAstraProFailoverContext(t, reqBody)

		h.Responses(c)

		urls, accountIDs, _ := upstream.snapshot()
		require.Equal(t, []int64{1, 2}, accountIDs)
		require.Equal(t, []string{"https://upstream.example/v1/responses", "https://upstream.example/v1/responses"}, urls)
		require.Equal(t, http.StatusNotFound, rec.Code)
		require.Contains(t, rec.Body.String(), "is not supported by any configured account in this group")
		require.NotContains(t, rec.Body.String(), "only supports Chat Completions")
	})
}
