//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type staticHTTPUpstream struct {
	statusCode  int
	contentType string
	body        string
	calls       int
	lastBody    []byte
	lastURL     string
}

func (u *staticHTTPUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.calls++
	if req != nil {
		if req.URL != nil {
			u.lastURL = req.URL.String()
		}
		if req.Body != nil {
			raw, _ := io.ReadAll(req.Body)
			u.lastBody = raw
		}
	}
	ct := u.contentType
	if ct == "" {
		ct = "application/json"
	}
	return &http.Response{
		StatusCode: u.statusCode,
		Header: http.Header{
			"Content-Type": {ct},
			"X-Request-Id": {"req_ds_safety_test"},
		},
		Body: io.NopCloser(strings.NewReader(u.body)),
	}, nil
}

func (u *staticHTTPUpstream) DoWithTLS(req *http.Request, proxy string, account int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, account, concurrency)
}

func newDeepSeekSafetyTestAccount(protocol string) *Account {
	creds := map[string]any{
		"api_key":      "test-upstream-credential",
		"base_url":     "https://api.deepseek.com",
		"api_protocol": protocol,
	}
	extra := map[string]any{
		"api_base_urls": map[string]any{
			"anthropic":        "https://api.deepseek.com/anthropic",
			"responses":        "https://api.deepseek.com/v1",
			"chat_completions": "https://api.deepseek.com/v1",
		},
		"openai_responses_supported": true,
	}
	if protocol == APIProtocolResponses {
		extra["openai_passthrough"] = false
	}
	return &Account{
		ID:          34747,
		Name:        "ds-official-test",
		Platform:    PlatformDeepseek,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: creds,
		Extra:       extra,
	}
}

func TestDeepSeekSafetyExtractCodexFinalResponse_Incomplete(t *testing.T) {
	sseBody := strings.Join([]string{
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"blocked sensitive draft"}`,
		``,
		`event: response.incomplete`,
		`data: {"type":"response.incomplete","response":{"id":"resp_ds_cf_1","object":"response","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[],"usage":{"input_tokens":120,"output_tokens":30,"output_tokens_details":{"safety_tokens":10}}}}`,
		``,
	}, "\n")

	finalJSON, ok := extractCodexFinalResponse(sseBody)
	require.True(t, ok, "extractCodexFinalResponse must extract response.incomplete")
	require.Equal(t, "incomplete", gjson.GetBytes(finalJSON, "status").String())
	require.Equal(t, "content_filter", gjson.GetBytes(finalJSON, "incomplete_details.reason").String())
	require.Empty(t, gjson.GetBytes(finalJSON, "output").Array())
}

func TestDeepSeekSafetyNormalizeResponsesTerminal_ContentFilterNeverReinjects(t *testing.T) {
	acc := apicompat.NewBufferedResponseAccumulator()
	acc.ProcessEvent(&apicompat.ResponsesStreamEvent{Type: "response.reasoning_text.delta", Delta: "hidden thought"})
	acc.ProcessEvent(&apicompat.ResponsesStreamEvent{Type: "response.output_text.delta", Delta: "blocked sensitive draft"})

	doneItems := newResponsesStreamOutputItems()
	doneItems.Observe([]byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"blocked sensitive draft"}]}}`))

	terminal := []byte(`{"type":"response.incomplete","response":{"id":"resp_ds_cf_2","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}}`)
	normalized, changed := normalizeResponsesStreamingTerminalOutput(terminal, acc, doneItems, nil)
	require.False(t, changed, "content_filter terminal must never be overwritten with accumulated deltas/items")
	require.Empty(t, gjson.GetBytes(normalized, "response.output").Array())
}

func TestDeepSeekSafetySSEToJSON_ContentFilterNeverReinjects(t *testing.T) {
	sseBody := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_ds_cf_3","status":"in_progress","output":[]}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"sensitive text cleared by final moderation"}`,
		``,
		`event: response.incomplete`,
		`data: {"type":"response.incomplete","response":{"id":"resp_ds_cf_3","object":"response","model":"deepseek-v4.1-flash","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[],"usage":{"input_tokens":100,"output_tokens":45,"output_tokens_details":{"reasoning_tokens":10,"safety_tokens":15}}}}`,
		``,
	}, "\n")

	for _, passthrough := range []bool{false, true} {
		t.Run("passthrough="+map[bool]string{false: "false", true: "true"}[passthrough], func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			account := newDeepSeekSafetyTestAccount(APIProtocolResponses)
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseBody)),
			}

			var usage *OpenAIUsage
			if passthrough {
				res, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, account, "deepseek-v4.1-flash", "deepseek-v4.1-flash")
				require.NoError(t, err)
				require.NotNil(t, res)
				usage = res.usage
			} else {
				res, err := svc.handleNonStreamingResponse(context.Background(), resp, c, account, "deepseek-v4.1-flash", "deepseek-v4.1-flash")
				require.NoError(t, err)
				require.NotNil(t, res)
				usage = res.usage
			}

			require.Equal(t, http.StatusOK, rec.Code)
			require.True(t, gjson.Valid(rec.Body.String()), "response must be JSON, not raw SSE: %s", rec.Body.String())
			require.Equal(t, "incomplete", gjson.Get(rec.Body.String(), "status").String())
			require.Equal(t, "content_filter", gjson.Get(rec.Body.String(), "incomplete_details.reason").String())
			require.Empty(t, gjson.Get(rec.Body.String(), "output").Array(), "must never re-inject cleared text into output")
			require.NotContains(t, rec.Body.String(), "sensitive text cleared")
			// output_tokens (45) already includes safety_tokens (15): never double-count.
			require.Equal(t, 100, usage.InputTokens)
			require.Equal(t, 45, usage.OutputTokens)
		})
	}
}

func TestDeepSeekSafetyKeepAliveFinalReviewNoFalseSilenceDisconnect(t *testing.T) {
	shortenDeepSeekStreamSilence(t, 160*time.Millisecond)
	ctx, cancel := context.WithCancelCause(context.Background())
	reader, writer := io.Pipe()
	body := newOpenAIStreamSilenceBody(ctx, cancel, reader, nil, true)
	defer func() { require.NoError(t, body.Close()) }()

	done := make(chan error, 1)
	go func() {
		defer func() { _ = writer.Close() }()
		// Emit initial visible output delta.
		if _, err := io.WriteString(writer, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"draft\"}\n\n"); err != nil {
			done <- err
			return
		}
		// Hold open for ~2x silence limit emitting DeepSeek final safety review ": keep-alive" comments.
		for i := 0; i < 12; i++ {
			time.Sleep(25 * time.Millisecond)
			if _, err := io.WriteString(writer, ": keep-alive\n\n"); err != nil {
				done <- err
				return
			}
		}
		// Emit final refusal terminal event.
		if _, err := io.WriteString(writer, "data: {\"type\":\"response.incomplete\",\"response\":{\"id\":\"resp_ka\",\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"content_filter\"},\"output\":[],\"usage\":{\"input_tokens\":50,\"output_tokens\":20,\"output_tokens_details\":{\"safety_tokens\":10}}}}\n\n"); err != nil {
			done <- err
			return
		}
		done <- nil
	}()

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	account := newDeepSeekSafetyTestAccount(APIProtocolResponses)
	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       body,
	}

	res, err := svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "deepseek-v4.1-flash", "deepseek-v4.1-flash")
	require.NoError(t, err, ": keep-alive heartbeats during final safety review must not trigger false stream-silence disconnect")
	require.NoError(t, <-done)
	require.NotNil(t, res)
	require.False(t, res.nonBillableUpstreamError)
	require.Equal(t, 50, res.usage.InputTokens)
	require.Equal(t, 20, res.usage.OutputTokens)
	require.Contains(t, rec.Body.String(), `"content_filter"`)
	require.Contains(t, rec.Body.String(), `"output":[]`)
}

func TestDeepSeekSafety200RefusalNeverDoubleCountsSafetyTokens(t *testing.T) {
	// Responses payload: output_tokens=45 already includes safety_tokens=15.
	responsesPayload := []byte(`{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[],"usage":{"input_tokens":100,"output_tokens":45,"output_tokens_details":{"reasoning_tokens":10,"safety_tokens":15}}}`)
	u1, ok := extractOpenAIUsageFromJSONBytes(responsesPayload)
	require.True(t, ok)
	require.Equal(t, 100, u1.InputTokens)
	require.Equal(t, 45, u1.OutputTokens, "safety_tokens must NOT be added on top of output_tokens")

	// Chat Completions payload: completion_tokens=45 already includes safety_tokens=15.
	ccPayload := []byte(`{"id":"chatcmpl_1","choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"content_filter"}],"usage":{"prompt_tokens":100,"completion_tokens":45,"completion_tokens_details":{"reasoning_tokens":10,"safety_tokens":15}}}`)
	u2, ok := extractOpenAIUsageFromJSONBytes(ccPayload)
	require.True(t, ok)
	require.Equal(t, 100, u2.InputTokens)
	require.Equal(t, 45, u2.OutputTokens, "safety_tokens must NOT be added on top of completion_tokens")

	// Anthropic Messages payload: output_tokens=45 already includes safety_tokens=15.
	var anthUsage apicompat.AnthropicUsage
	require.NoError(t, json.Unmarshal([]byte(`{"input_tokens":100,"output_tokens":45,"output_tokens_details":{"thinking_tokens":10,"safety_tokens":15}}`), &anthUsage))
	var claudeUsage ClaudeUsage
	mergeAnthropicUsage(&claudeUsage, anthUsage)
	u3 := claudeUsageToOpenAIUsage(&claudeUsage)
	require.Equal(t, 100, u3.InputTokens)
	require.Equal(t, 45, u3.OutputTokens, "safety_tokens must NOT be added on top of Anthropic output_tokens")

	// Verify BillingService calculates output cost strictly on 45 tokens (not 60).
	bs := NewBillingService(&config.Config{}, nil)
	pricing := &ModelPricing{
		InputPricePerToken:     1.0e-6,
		OutputPricePerToken:    4.0e-6,
		CacheReadPricePerToken: 0.02e-6,
	}
	cost := bs.computeTokenBreakdown(pricing, UsageTokens{
		InputTokens:  u1.InputTokens,
		OutputTokens: u1.OutputTokens,
	}, 1.0, "", false)
	require.InDelta(t, 45*4.0e-6, cost.OutputCost, 1e-12)
	require.InDelta(t, 100*1.0e-6+45*4.0e-6, cost.TotalCost, 1e-12)
}

func TestDeepSeekSafetyContentExistsRisk400_DetectionAndZeroPenaltyGuards(t *testing.T) {
	riskBody := []byte(`{"error":{"message":"Content Exists Risk","type":"invalid_request_error","param":"","code":"invalid_request_error"}}`)
	invalidLevelBody := []byte(`{"error":{"message":"safety_check: level must be low or high","type":"invalid_request_error","param":"","code":"invalid_request_error"}}`)

	dsAcc := newDeepSeekSafetyTestAccount(APIProtocolResponses)
	dsAcc.Credentials["pool_mode"] = true
	dsAcc.Credentials["pool_mode_retry_status_codes"] = []any{400, 429, 500}
	require.True(t, dsAcc.IsPoolMode())
	require.True(t, dsAcc.IsPoolModeRetryableStatus(http.StatusBadRequest))
	openaiAcc := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
	grokAcc := &Account{ID: 2, Platform: PlatformGrok, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}
	anthAcc := &Account{ID: 3, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}

	// Scope checks
	require.True(t, isDeepSeekSafetyInputBlocked400(dsAcc, "deepseek-v4.1-flash", "deepseek-v4.1-flash", 400, riskBody))
	require.True(t, isDeepSeekSafetyInputBlocked400(openaiAcc, "deepseek-v4-pro", "deepseek-v4-pro", 400, riskBody))
	require.False(t, isDeepSeekSafetyInputBlocked400(dsAcc, "deepseek-v4.1-flash", "deepseek-v4.1-flash", 400, invalidLevelBody))
	require.False(t, isDeepSeekSafetyInputBlocked400(dsAcc, "deepseek-v4.1-flash", "deepseek-v4.1-flash", 500, riskBody))
	require.False(t, isDeepSeekSafetyInputBlocked400(openaiAcc, "gpt-5", "gpt-5", 400, riskBody))
	require.False(t, isDeepSeekSafetyInputBlocked400(grokAcc, "grok-4", "grok-4", 400, riskBody))
	require.False(t, isDeepSeekSafetyInputBlocked400(anthAcc, "claude-sonnet-4-5", "claude-sonnet-4-5", 400, riskBody))
	// Non-error echoed JSON field must never false-match.
	require.False(t, isDeepSeekSafetyInputBlocked400(dsAcc, "deepseek-v4.1-flash", "deepseek-v4.1-flash", 400, []byte(`{"input":"Content Exists Risk","error":{"message":"invalid json"}}`)))

	// DeepSeek 400 zero-failover guards (even with FailoverOn400=true and pool_mode!)
	compatRiskBody := []byte(`{"error":{"message":"Content Exists Risk in tool_result"}}`)
	require.False(t, shouldFailoverOpenAIPassthroughResponse(dsAcc, http.StatusBadRequest, riskBody, "deepseek-v4.1-flash", "deepseek-v4.1-flash"))
	require.False(t, shouldFailoverOpenAIPassthroughResponse(dsAcc, http.StatusBadRequest, compatRiskBody, "deepseek-v4.1-flash", "deepseek-v4.1-flash"))
	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{FailoverOn400: true}}}
	resp400 := &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}}
	require.Nil(t, svc.failoverOpenAIUpstreamHTTPError(context.Background(), nil, dsAcc, resp400, riskBody, "Content Exists Risk", "deepseek-v4.1-flash", "deepseek-v4.1-flash"))
	require.Nil(t, svc.failoverOpenAIUpstreamHTTPError(context.Background(), nil, dsAcc, resp400, compatRiskBody, "Content Exists Risk", "deepseek-v4.1-flash", "deepseek-v4.1-flash"))

	// Non-DeepSeek upstream returning "Content Exists Risk" on 400/403/502/503 MUST still fail over
	// and MUST NOT be misclassified as a DeepSeek safety 400 or converted from 5xx to 400.
	require.True(t, ShouldFailoverUpstreamResponse(http.StatusBadGateway, nil, riskBody, false))
	require.True(t, ShouldFailoverUpstreamResponse(http.StatusBadRequest, nil, compatRiskBody, true))
	require.True(t, svc.shouldFailoverOpenAIUpstreamResponse(openaiAcc, http.StatusBadRequest, "Content Exists Risk", compatRiskBody))
	require.NotNil(t, svc.failoverOpenAIUpstreamHTTPError(context.Background(), nil, openaiAcc, resp400, compatRiskBody, "Content Exists Risk", "gpt-5", "gpt-5"))
	resp502 := &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{}}
	require.NotNil(t, svc.failoverOpenAIUpstreamHTTPError(context.Background(), nil, openaiAcc, resp502, riskBody, "Content Exists Risk", "gpt-5", "gpt-5"))
	require.NotNil(t, svc.failoverOpenAIUpstreamHTTPError(context.Background(), nil, dsAcc, resp502, riskBody, "Content Exists Risk", "deepseek-v4.1-flash", "deepseek-v4.1-flash"))
	deactivated403 := []byte(`{"error":{"message":"Content Exists Risk","code":"deactivated_workspace"}}`)
	require.True(t, svc.shouldFailoverOpenAIUpstreamResponse(openaiAcc, http.StatusForbidden, "Content Exists Risk", deactivated403))
	require.True(t, shouldFailoverOpenAIPassthroughResponse(openaiAcc, http.StatusForbidden, deactivated403, "gpt-5", "gpt-5"))
	require.NotEqual(t, UpstreamFailureClient, ClassifyUpstreamFailure(http.StatusBadGateway, nil, riskBody, nil).Kind)
	openaiPoolAcc := &Account{
		ID: 4, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"pool_mode": true, "pool_mode_retry_status_codes": []any{400}},
	}
	require.True(t, openaiPoolAcc.IsPoolMode())
	require.True(t, openaiPoolAcc.IsPoolModeRetryableStatus(http.StatusBadRequest))
	require.True(t, shouldFailoverOpenAIPassthroughResponse(openaiPoolAcc, http.StatusBadRequest, riskBody, "gpt-5", "gpt-5"))

	// Zero sticky eviction and zero API-key health failure
	cache := &failedAffinityCacheStub{}
	invalidateUpstreamAffinity(context.Background(), cache, nil, []string{"sticky_session_ds"}, dsAcc, ErrDeepSeekContentExistsRisk)
	require.Empty(t, cache.invalidated)
	_, _, healthEligible := classifyOpenAIAPIKeyHealthFailure(ErrDeepSeekContentExistsRisk)
	require.False(t, healthEligible)
}

func TestDeepSeekSafetyContentExistsRisk400_AllProtocolsBillableAndSanitized(t *testing.T) {
	// Include secret/host/param/code noise in upstream error to verify zero leakage to client.
	leakedRiskBody := `{"error":{"message":"Content Exists Risk (from https://internal-node.secret.local:8443/v1 request_id=abc123)","type":"invalid_request_error","param":"secret_internal_param","code":"internal_upstream_code"}}`
	riskWithUsageBody := `{"error":{"message":"Content Exists Risk","type":"invalid_request_error"},"usage":{"prompt_tokens":321,"completion_tokens":0}}`
	invalidLevelBody := `{"error":{"message":"safety_check: level must be low or high","type":"invalid_request_error"}}`

	type protocolCase struct {
		name     string
		path     string
		protocol string
		reqBody  string
		invoke   func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error)
	}

	cases := []protocolCase{
		{
			name:     "responses_native",
			path:     "/v1/responses",
			protocol: APIProtocolResponses,
			reqBody:  `{"model":"deepseek-v4.1-flash","input":"Please check this safety test prompt with enough words for token estimation.","safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.Forward(c.Request.Context(), c, acc, body)
			},
		},
		{
			name:     "responses_passthrough",
			path:     "/v1/responses",
			protocol: APIProtocolResponses,
			reqBody:  `{"model":"deepseek-v4.1-flash","input":"Please check this passthrough safety test prompt for token estimation.","safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.forwardOpenAIPassthrough(c.Request.Context(), c, acc, body, body, "deepseek-v4.1-flash", false, nil, false, time.Now())
			},
		},
		{
			name:     "responses_via_raw_cc",
			path:     "/v1/responses",
			protocol: APIProtocolChatCompletions,
			reqBody:  `{"model":"deepseek-v4.1-flash","input":"Responses bridged to raw chat completions safety test prompt.","safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.forwardResponsesViaRawChatCompletions(c.Request.Context(), c, acc, body)
			},
		},
		{
			name:     "responses_via_native_anthropic",
			path:     "/v1/responses",
			protocol: APIProtocolAnthropic,
			reqBody:  `{"model":"deepseek-v4.1-flash","input":"Responses bridged to native anthropic safety test prompt.","safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.forwardResponsesViaNativeAnthropic(c.Request.Context(), c, acc, body, "")
			},
		},
		{
			name:     "chat_raw",
			path:     "/v1/chat/completions",
			protocol: APIProtocolChatCompletions,
			reqBody:  `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"Raw chat completions safety moderation test input."}],"safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.forwardAsRawChatCompletions(c.Request.Context(), c, acc, body, "")
			},
		},
		{
			name:     "chat_via_responses",
			path:     "/v1/chat/completions",
			protocol: APIProtocolResponses,
			reqBody:  `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"Chat completions bridged to responses safety moderation test input."}],"safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.ForwardAsChatCompletions(c.Request.Context(), c, acc, body, "", "")
			},
		},
		{
			name:     "chat_via_native_anthropic",
			path:     "/v1/chat/completions",
			protocol: APIProtocolAnthropic,
			reqBody:  `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"Chat completions bridged to native anthropic safety moderation test."}],"safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.forwardChatCompletionsViaNativeAnthropic(c.Request.Context(), c, acc, body, "")
			},
		},
		{
			name:     "messages_native_anthropic",
			path:     "/anthropic/v1/messages",
			protocol: APIProtocolAnthropic,
			reqBody:  `{"model":"deepseek-v4.1-flash","max_tokens":128,"messages":[{"role":"user","content":"Native anthropic messages safety moderation test prompt."}],"safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.forwardAnthropicViaNativeAnthropicEndpoint(c.Request.Context(), c, acc, body, "")
			},
		},
		{
			name:     "messages_via_responses",
			path:     "/v1/messages",
			protocol: APIProtocolResponses,
			reqBody:  `{"model":"deepseek-v4.1-flash","max_tokens":128,"messages":[{"role":"user","content":"Anthropic messages bridged to responses safety moderation test prompt."}],"safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.ForwardAsAnthropic(c.Request.Context(), c, acc, body, "", "")
			},
		},
		{
			name:     "messages_via_raw_cc",
			path:     "/v1/messages",
			protocol: APIProtocolChatCompletions,
			reqBody:  `{"model":"deepseek-v4.1-flash","max_tokens":128,"messages":[{"role":"user","content":"Anthropic messages bridged to raw chat completions safety test."}],"safety_check":{"level":"high"}}`,
			invoke: func(svc *OpenAIGatewayService, c *gin.Context, acc *Account, body []byte) (*OpenAIForwardResult, error) {
				return svc.forwardAnthropicViaRawChatCompletions(c.Request.Context(), c, acc, body, "")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"/estimated_400_and_redacted", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			body := []byte(tc.reqBody)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(body))
			c.Set(string(contextKeyRedactUpstreamErrorsForTest), true)

			upstream := &staticHTTPUpstream{statusCode: http.StatusBadRequest, body: leakedRiskBody}
			svc := &OpenAIGatewayService{
				cfg: &config.Config{
					Gateway: config.GatewayConfig{FailoverOn400: true},
					Security: config.SecurityConfig{
						URLAllowlist: config.URLAllowlistConfig{Enabled: false},
					},
				},
				httpUpstream: upstream,
			}
			acc := newDeepSeekSafetyTestAccount(tc.protocol)
			result, err := tc.invoke(svc, c, acc, body)
			require.ErrorIs(t, err, ErrDeepSeekContentExistsRisk)
			require.NotNil(t, result, "400 Content Exists Risk must return a billable OpenAIForwardResult")
			require.False(t, result.NonBillableUpstreamError)
			require.Positive(t, result.Usage.InputTokens)
			require.Equal(t, result.Usage.InputTokens, result.Usage.CacheReadInputTokens)
			require.Zero(t, result.Usage.OutputTokens)
			require.True(t, result.Usage.CacheReadEstimated)
			require.Equal(t, 1, upstream.calls, "must not retry or failover")
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Contains(t, rec.Body.String(), "Content Exists Risk")
			require.NotContains(t, rec.Body.String(), "internal-node.secret.local", "must not leak upstream host")
			require.NotContains(t, rec.Body.String(), "secret_internal_param", "must not leak raw upstream error.param")
			require.NotContains(t, rec.Body.String(), "internal_upstream_code", "must not leak raw upstream error.code")
			require.False(t, result.Stream, "non-streaming client request must preserve Stream=false even when upstream forces streaming")
			require.True(t, acc.Schedulable)
			require.Nil(t, acc.TempUnschedulableUntil)
			require.Equal(t, StatusActive, acc.Status)
			// Verify safety_check reached DeepSeek upstream across every protocol bridge.
			require.True(t, gjson.GetBytes(upstream.lastBody, "safety_check.level").String() == "high",
				"upstream body for %s must carry safety_check.level=high: %s", tc.name, string(upstream.lastBody))
		})

		t.Run(tc.name+"/upstream_reported_usage_preferred", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			body := []byte(tc.reqBody)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(body))
			upstream := &staticHTTPUpstream{statusCode: http.StatusBadRequest, body: riskWithUsageBody}
			svc := &OpenAIGatewayService{
				cfg: &config.Config{
					Security: config.SecurityConfig{
						URLAllowlist: config.URLAllowlistConfig{Enabled: false},
					},
				},
				httpUpstream: upstream,
			}
			acc := newDeepSeekSafetyTestAccount(tc.protocol)

			result, err := tc.invoke(svc, c, acc, body)
			require.ErrorIs(t, err, ErrDeepSeekContentExistsRisk)
			require.NotNil(t, result)
			require.Equal(t, 321, result.Usage.InputTokens)
			require.Equal(t, 321, result.Usage.CacheReadInputTokens)
			require.Zero(t, result.Usage.OutputTokens)
		})

		t.Run(tc.name+"/invalid_level_400_remains_zero_billed", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			body := []byte(tc.reqBody)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(body))
			upstream := &staticHTTPUpstream{statusCode: http.StatusBadRequest, body: invalidLevelBody}
			svc := &OpenAIGatewayService{
				cfg: &config.Config{
					Security: config.SecurityConfig{
						URLAllowlist: config.URLAllowlistConfig{Enabled: false},
					},
				},
				httpUpstream: upstream,
			}
			acc := newDeepSeekSafetyTestAccount(tc.protocol)

			result, err := tc.invoke(svc, c, acc, body)
			require.Error(t, err)
			require.False(t, IsDeepSeekContentExistsRiskError(err))
			require.Nil(t, result, "non-risk 400 (invalid safety_check.level) must bill $0")
		})
	}
}

const contextKeyRedactUpstreamErrorsForTest = "redact_upstream_errors"

func TestDeepSeekSafetyContentExistsRisk400_FullBillingLedgerAndFallback(t *testing.T) {
	t.Run("bills 100% as cache_read with off-peak & peak multipliers, group rate, and API key quota", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		userRepo := &openAIRecordUsageUserRepoStub{}
		subRepo := &openAIRecordUsageSubRepoStub{}
		quotaSvc := &openAIRecordUsageAPIKeyQuotaStub{}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, userRepo, subRepo, nil)
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)

		// Pin to Saturday off-peak (1.0x): official deepseek-v4.1-flash cache_read rate applies.
		offPeak := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		groupID := int64(99)

		result := &OpenAIForwardResult{
			RequestID:           "req_ds_risk_ledger_offpeak",
			Model:               "deepseek-v4.1-flash",
			BillingModel:        "deepseek-v4.1-flash",
			PolicyRefusalBilled: true,
			Usage: OpenAIUsage{
				InputTokens:          1000,
				CacheReadInputTokens: 1000,
				OutputTokens:         0,
				CacheReadEstimated:   true,
			},
		}
		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: result,
			APIKey: &APIKey{
				ID:      1001,
				Quota:   100,
				GroupID: &groupID,
				Group:   &Group{ID: groupID, Platform: PlatformDeepseek, RateMultiplier: 0.30},
			},
			User:          &User{ID: 2001},
			Account:       newDeepSeekSafetyTestAccount(APIProtocolResponses),
			APIKeyService: quotaSvc,
			PricingAt:     offPeak,
		})
		require.NoError(t, err)
		require.Equal(t, 1, usageRepo.calls)
		require.Equal(t, 1, billingRepo.calls)

		require.Zero(t, usageRepo.lastLog.InputTokens, "fresh input tokens must be 0")
		require.Equal(t, 1000, usageRepo.lastLog.CacheReadTokens)
		require.Zero(t, usageRepo.lastLog.OutputTokens)
		wantOffPeakTotal := 1000 * deepseekFlashOffPeakCacheRead
		wantOffPeakActual := wantOffPeakTotal * 0.30
		require.InDelta(t, wantOffPeakTotal, usageRepo.lastLog.TotalCost, 1e-12)
		require.InDelta(t, wantOffPeakActual, usageRepo.lastLog.ActualCost, 1e-12)
		require.InDelta(t, wantOffPeakActual, billingRepo.lastCmd.BalanceCost, 1e-12)
		require.InDelta(t, wantOffPeakActual, billingRepo.lastCmd.APIKeyQuotaCost, 1e-12)

		// Pin to Monday 02:00 UTC peak (2.0x): peak multiplier must apply cleanly to cache_read 400 billing.
		peak := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
		result.RequestID = "req_ds_risk_ledger_peak"
		err = svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: result,
			APIKey: &APIKey{
				ID:      1001,
				Quota:   100,
				GroupID: &groupID,
				Group:   &Group{ID: groupID, Platform: PlatformDeepseek, RateMultiplier: 0.30},
			},
			User:          &User{ID: 2001},
			Account:       newDeepSeekSafetyTestAccount(APIProtocolResponses),
			APIKeyService: quotaSvc,
			PricingAt:     peak,
		})
		require.NoError(t, err)
		require.InDelta(t, wantOffPeakTotal*2.0, usageRepo.lastLog.TotalCost, 1e-12)
		require.InDelta(t, wantOffPeakActual*2.0, billingRepo.lastCmd.BalanceCost, 1e-12)
		require.InDelta(t, wantOffPeakActual*2.0, billingRepo.lastCmd.APIKeyQuotaCost, 1e-12)
	})

	t.Run("falls back to inputPrice when cache_read_price <= 0 so it never bills $0 silently", func(t *testing.T) {
		bs := NewBillingService(&config.Config{}, nil)
		inPrice := 1.0e-6
		zeroCacheRead := 0.0
		// Custom channel pricing omits/zeroes cache_read_price while setting input_price.
		cost, err := bs.calculateCostInternal("deepseek-v4.1-flash", UsageTokens{
			InputTokens:        0,
			CacheReadTokens:    500,
			CacheReadEstimated: true,
		}, 1.0, "", &ChannelModelPricing{
			InputPrice:     &inPrice,
			CacheReadPrice: &zeroCacheRead,
		})
		require.NoError(t, err)
		require.InDelta(t, 500*inPrice, cost.CacheReadCost, 1e-12, "missing/zero cache_read_price must fall back to inputPrice")
		require.InDelta(t, 500*inPrice, cost.ActualCost, 1e-12)
	})

	t.Run("PREAUTH=true + Team settles cache_read cost and refunds excess hold", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		svc.resolver = NewModelPricingResolver(nil, svc.billingService)
		offPeak := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
		svc.billingService.now = func() time.Time { return offPeak }

		teamID := int64(99)
		groupID := int64(99)
		wallet := newSpyTeamPreauthWallet(20.0)
		preauthSvc := &BalancePreauthorizationService{
			cfg:             &config.Config{RunMode: config.RunModeStandard, Billing: config.BillingConfig{BalancePreauthorizationEnabled: true}},
			snapshotReader:  &stubTeamSnapshotReader{teamSnap: LiveBalanceInitializationSnapshot{Balance: 20.0}},
			wallet:          wallet,
			watermarkWallet: wallet,
			repo:            newMockTeamPreauthRepo(),
		}
		guard, err := preauthSvc.PreauthorizeDirectPGHoldForTeam(context.Background(), "req_ds_risk_preauth", 1003, 2003, &teamID, 5.0)
		require.NoError(t, err)
		ctx := ContextWithBalancePreauthorizationGuard(context.Background(), guard)

		err = svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:           "req_ds_risk_preauth",
				Model:               "deepseek-v4.1-flash",
				BillingModel:        "deepseek-v4.1-flash",
				PolicyRefusalBilled: true,
				Usage: OpenAIUsage{
					InputTokens:          2000,
					CacheReadInputTokens: 2000,
					OutputTokens:         0,
					CacheReadEstimated:   true,
				},
			},
			APIKey: &APIKey{
				ID:      1003,
				TeamID:  &teamID,
				GroupID: &groupID,
				Group:   &Group{ID: groupID, Platform: PlatformDeepseek, RateMultiplier: 1.0},
			},
			User:      &User{ID: 2003},
			Account:   newDeepSeekSafetyTestAccount(APIProtocolResponses),
			PricingAt: offPeak,
		})
		require.NoError(t, err)
		require.Equal(t, 1, billingRepo.calls)
		require.True(t, billingRepo.lastCmd.BalancePreauthorized)
		wantCost := 2000 * deepseekFlashOffPeakCacheRead
		require.InDelta(t, wantCost, billingRepo.lastCmd.BalanceCost, 1e-12)
		require.InDelta(t, wantCost, billingRepo.lastCmd.TeamUsageActualCost, 1e-12)

		wallet.mu.Lock()
		require.Equal(t, 1, wallet.teamFinalCalls, "preauth guard must finalize and refund excess hold")
		require.InDelta(t, wantCost, wallet.lastTeamActual, 1e-12)
		wallet.mu.Unlock()
	})
}

func TestDeepSeekSafety400InputTokenExtraction_AnthropicExclusiveAndEstimatedFallback(t *testing.T) {
	// Anthropic-style exclusive usage: input_tokens excludes cache_read & cache_creation.
	anth400 := []byte(`{"error":{"type":"invalid_request_error","message":"Content Exists Risk"},"usage":{"input_tokens":100,"cache_read_input_tokens":250,"cache_creation_input_tokens":50,"output_tokens":0}}`)
	n, reported := extractDeepSeekSafety400InputTokensForProtocol(anth400, nil, nil, nil, 0, incompleteProtocolAuto)
	require.True(t, reported)
	require.Equal(t, 400, n, "Anthropic exclusive usage must sum input_tokens + cache_read + cache_creation")

	// OpenAI-style inclusive usage: input_tokens already includes cached_tokens.
	openai400 := []byte(`{"error":{"type":"invalid_request_error","message":"Content Exists Risk"},"usage":{"input_tokens":350,"input_tokens_details":{"cached_tokens":250},"output_tokens":0}}`)
	n2, reported2 := extractDeepSeekSafety400InputTokensForProtocol(openai400, nil, nil, nil, 0, incompleteProtocolAuto)
	require.True(t, reported2)
	require.Equal(t, 350, n2, "OpenAI inclusive usage must not double-count cached_tokens")

	// Released RequestBody (nil) must fall back to stashed EstimatedInputTokens rather than 0.
	noUsage400 := []byte(`{"error":{"type":"invalid_request_error","message":"Content Exists Risk"}}`)
	res := buildDeepSeekSafety400BillingResult(nil, nil, newDeepSeekSafetyTestAccount(APIProtocolResponses), nil, noUsage400, deepSeekSafetyRequestMeta{
		OriginalModel:        "deepseek-v4.1-flash",
		BillingModel:         "deepseek-v4.1-flash",
		UpstreamModel:        "deepseek-v4.1-flash",
		Stream:               false,
		HasStream:            true,
		EstimatedInputTokens: 432,
	})
	require.Equal(t, 432, res.Usage.InputTokens)
	require.Equal(t, 432, res.Usage.CacheReadInputTokens)
	require.True(t, res.PolicyRefusalBilled)
	require.False(t, res.Stream)
}

func TestDeepSeekSafetyHostedSearch_400RiskBillingAndContentFilterOutput(t *testing.T) {
	t.Run("400 Content Exists Risk on hosted search continuation preserves billing and ErrDeepSeekContentExistsRisk", func(t *testing.T) {
		risk400 := `{"error":{"message":"Content Exists Risk","type":"invalid_request_error"}}`
		upstream := &hostedSearchUpstream{
			modelResponses: [][]byte{
				hostedSearchResponse("resp_search_1", 100, 20, hostedSearchCall()),
				[]byte(risk400),
			},
			searchResponse: `{"results":[{"title":"Docs","url":"https://example.test/doc","summary":"summary"}]}`,
		}
		// Wrap upstream so the 2nd model round returns HTTP 400.
		round := 0
		wrapped := &hostedSearchStatusOverrideUpstream{
			inner: upstream,
			modelStatus: func(callIdx int) int {
				round = callIdx
				if callIdx == 1 {
					return http.StatusBadRequest
				}
				return http.StatusOK
			},
		}
		svc, c, rec, account, body := hostedSearchFixture(t, upstream, false, "auto", false)
		svc.httpUpstream = wrapped
		result, err := svc.Forward(context.Background(), c, account, body)
		require.Equal(t, 1, round)
		require.ErrorIs(t, err, ErrDeepSeekContentExistsRisk, "hosted search must preserve ErrDeepSeekContentExistsRisk")
		require.NotNil(t, result)
		require.False(t, result.NonBillableUpstreamError, "400 Content Exists Risk must stay billable (including prior search)")
		require.Equal(t, 1, result.SearchCount)
		require.Positive(t, result.Usage.CacheReadInputTokens)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), "Content Exists Risk")
	})

	t.Run("content_filter incomplete terminal serializes empty output array and strips draft message/reasoning", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		state := &deepSeekHostedSearchState{
			c:      c,
			stream: false,
			outputs: []json.RawMessage{
				json.RawMessage(`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"secret thought"}]}`),
				json.RawMessage(`{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"draft answer"}]}`),
			},
		}
		writer := &deepSeekHostedRoundWriter{
			ResponseWriter: c.Writer,
			state:          state,
			header:         http.Header{"Content-Type": {"application/json"}},
			status:         http.StatusOK,
			response:       []byte(`{"id":"resp_cf_hs","object":"response","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}`),
		}
		require.NoError(t, state.writeFinal(writer))
		require.True(t, gjson.Valid(rec.Body.String()))
		require.Equal(t, "[]", gjson.Get(rec.Body.String(), "output").Raw, "content_filter output must be [] (never null and never leaked draft)")
	})
}

type hostedSearchStatusOverrideUpstream struct {
	inner       *hostedSearchUpstream
	modelStatus func(callIdx int) int
	modelCalls  int
}

func (u *hostedSearchStatusOverrideUpstream) Do(req *http.Request, proxy string, id int64, concurrency int) (*http.Response, error) {
	isModel := !strings.HasSuffix(req.URL.Path, "/tools/search") && !strings.HasSuffix(req.URL.Path, "/tools/fetch")
	idx := u.modelCalls
	if isModel {
		u.modelCalls++
	}
	resp, err := u.inner.Do(req, proxy, id, concurrency)
	if err != nil {
		return nil, err
	}
	if isModel && u.modelStatus != nil {
		resp.StatusCode = u.modelStatus(idx)
	}
	return resp, nil
}

func (u *hostedSearchStatusOverrideUpstream) DoWithTLS(req *http.Request, proxy string, id int64, concurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, id, concurrency)
}

func TestDeepSeekSafety400_RawCCUsesNormalizedBodyAfterStrippingOrphanToolReply(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	hugeOrphan := strings.Repeat("orphan tool payload word ", 400)
	reqBody, err := json.Marshal(map[string]any{
		"model":        "deepseek-v4.1-flash",
		"safety_check": map[string]any{"level": "high"},
		"messages": []map[string]any{
			{"role": "tool", "tool_call_id": "call_orphan_missing", "content": hugeOrphan},
			{"role": "user", "content": "short safety check prompt"},
		},
	})
	require.NoError(t, err)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))

	upstream := &staticHTTPUpstream{
		statusCode: http.StatusBadRequest,
		body:       `{"error":{"message":"Content Exists Risk","type":"invalid_request_error"}}`,
	}
	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Security: config.SecurityConfig{
				URLAllowlist: config.URLAllowlistConfig{Enabled: false},
			},
		},
		httpUpstream: upstream,
	}
	acc := newDeepSeekSafetyTestAccount(APIProtocolChatCompletions)

	result, forwardErr := svc.forwardAsRawChatCompletions(c.Request.Context(), c, acc, reqBody, "")
	require.ErrorIs(t, forwardErr, ErrDeepSeekContentExistsRisk)
	require.NotNil(t, result)
	require.NotContains(t, string(upstream.lastBody), "orphan tool payload", "sendCCUpstreamRequest must strip orphan tool reply")

	unstrippedEst := estimateRequestInputTokensForProtocol(reqBody, incompleteProtocolOpenAIChat)
	sentEst := estimateRequestInputTokensForProtocol(upstream.lastBody, incompleteProtocolOpenAIChat)
	require.Greater(t, unstrippedEst, sentEst*5, "fixture must make stripped vs unstripped estimates clearly distinct")
	require.Equal(t, sentEst, result.Usage.InputTokens, "400 safety billing must estimate from actual normalized upstream body")
	require.Equal(t, sentEst, result.Usage.CacheReadInputTokens)
}
