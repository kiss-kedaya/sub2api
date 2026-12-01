package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const geminiBridgeRequest = `{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"generationConfig":{"maxOutputTokens":64}}`
const geminiBridgeChatUsage = `{"prompt_tokens":1000,"completion_tokens":50,"total_tokens":1050,"prompt_tokens_details":{"cached_tokens":600,"cache_write_tokens":100}}`
const geminiBridgeResponsesUsage = `{"input_tokens":1000,"output_tokens":50,"total_tokens":1050,"input_tokens_details":{"cached_tokens":600,"cache_write_tokens":100}}`

type geminiBridgeUpstream struct {
	HTTPUpstream
	do func(*http.Request) (*http.Response, error)
}

func (u *geminiBridgeUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.do(req)
}

func geminiBridgeAccount(protocol string) *Account {
	return &Account{ID: 9, Platform: PlatformGemini, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"api_key": "local-fake-key", "base_url": "https://upstream.invalid/v1", "api_protocol": protocol,
	}}
}

func geminiBridgeContext() (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent", nil)
	return c, rec
}

func geminiBridgeResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"X-Request-Id": {"bridge-upstream-id"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func requireGeminiBridgeBilling(t *testing.T, result *ForwardResult, account *Account, free bool) {
	t.Helper()
	require.Equal(t, free, result.NonBillableUpstreamError)
	require.Equal(t, ClaudeUsage{InputTokens: 300, OutputTokens: 50, CacheReadInputTokens: 600, CacheCreationInputTokens: 100}, result.Usage)
	logs := &openAIRecordUsageLogRepoStub{inserted: true}
	repo := &openAIRecordUsageBillingRepoStub{}
	billing := NewBillingService(&config.Config{}, &PricingService{pricingData: map[string]*LiteLLMModelPricing{
		"gemini-2.5-flash": {InputCostPerToken: 1e-6, OutputCostPerToken: 2e-6, CacheReadInputTokenCost: 0.1e-6, CacheCreationInputTokenCost: 1.25e-6},
	}})
	gateway := &GatewayService{usageLogRepo: logs, usageBillingRepo: repo, billingService: billing,
		billingCacheService: &BillingCacheService{}, deferredService: &DeferredService{}}
	require.NoError(t, gateway.RecordUsage(context.Background(), &RecordUsageInput{
		Result: result, APIKey: &APIKey{ID: 7}, User: &User{ID: 42}, Account: account,
	}))
	expected, err := billing.CalculateCost("gemini-2.5-flash", UsageTokens{InputTokens: 300, OutputTokens: 50, CacheReadTokens: 600, CacheCreationTokens: 100}, 1)
	require.NoError(t, err)
	require.NotNil(t, repo.lastCmd)
	if result.NonBillableUpstreamError {
		require.Zero(t, repo.lastCmd.BalanceCost, "explicit upstream errors waive the whole request, even after output")
		require.Equal(t, 0, logs.calls, "non-billable upstream errors must not pollute usage_logs")
		require.Nil(t, logs.lastLog)
		require.Equal(t, result.Usage.InputTokens, repo.lastCmd.InputTokens)
		require.Equal(t, result.Usage.OutputTokens, repo.lastCmd.OutputTokens)
		return
	}
	require.Positive(t, repo.lastCmd.BalanceCost)
	require.InDelta(t, expected.ActualCost, repo.lastCmd.BalanceCost, 1e-12)
	require.InDelta(t, expected.ActualCost, logs.lastLog.ActualCost, 1e-12)
}

func TestGeminiBridgeProtocolUsageAndBilling(t *testing.T) {
	for _, protocol := range []string{APIProtocolChatCompletions, APIProtocolResponses} {
		for _, stream := range []bool{false, true} {
			name := protocol + "/buffered"
			if stream {
				name = protocol + "/stream"
			}
			t.Run(name, func(t *testing.T) {
				account := geminiBridgeAccount(protocol)
				calls := 0
				upstream := &geminiBridgeUpstream{do: func(req *http.Request) (*http.Response, error) {
					calls++
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.Equal(t, stream, gjson.GetBytes(body, "stream").Bool())
					if protocol == APIProtocolChatCompletions {
						require.Equal(t, "/v1/chat/completions", req.URL.Path)
						if stream {
							require.True(t, gjson.GetBytes(body, "stream_options.include_usage").Bool())
							return geminiBridgeResponse("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}],\"usage\":null}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\ndata: {\"choices\":[],\"usage\":" + geminiBridgeChatUsage + "}\n\ndata: [DONE]\n\n"), nil
						}
						return geminiBridgeResponse(`{"choices":[{"message":{"content":"hello"},"finish_reason":"length"}],"usage":` + geminiBridgeChatUsage + `}`), nil
					}
					require.Equal(t, "/v1/responses", req.URL.Path)
					require.True(t, gjson.GetBytes(body, "input").IsArray())
					require.Equal(t, int64(64), gjson.GetBytes(body, "max_output_tokens").Int())
					response := `{"id":"resp-local","model":"gemini-2.5-flash","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}],"usage":` + geminiBridgeResponsesUsage + `}`
					if stream {
						return geminiBridgeResponse("event: response.incomplete\ndata: {\"response\":" + response + "}\n\n"), nil
					}
					return geminiBridgeResponse(response), nil
				}}
				svc := &GeminiMessagesCompatService{httpUpstream: upstream}
				c, rec := geminiBridgeContext()
				action := "generateContent"
				if stream {
					action = "streamGenerateContent"
				}
				result, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-flash", action, stream, []byte(geminiBridgeRequest))
				require.NoError(t, err)
				require.Equal(t, 1, calls)
				require.Equal(t, http.StatusOK, rec.Code)
				require.Contains(t, rec.Body.String(), "hello")
				require.Contains(t, rec.Body.String(), `"finishReason":"MAX_TOKENS"`)
				require.Equal(t, stream, result.Stream)
				require.Equal(t, "bridge-upstream-id", result.RequestID)
				var final []byte
				if stream {
					forEachOpenAISSEDataPayload(rec.Body.String(), func(data []byte) { final = data })
				} else {
					final = rec.Body.Bytes()
				}
				require.Equal(t, int64(1000), gjson.GetBytes(final, "usageMetadata.promptTokenCount").Int())
				require.Equal(t, int64(600), gjson.GetBytes(final, "usageMetadata.cachedContentTokenCount").Int())
				require.Equal(t, int64(1050), gjson.GetBytes(final, "usageMetadata.totalTokenCount").Int())
				requireGeminiBridgeBilling(t, result, account, false)
			})
		}
	}
}

func TestGeminiBridgeCacheAliasesAndReasoningUsage(t *testing.T) {
	for _, cache := range []string{
		`"prompt_tokens_details":{"cached_tokens":600,"cache_write_tokens":100}`,
		`"input_tokens_details":{"cached_tokens":600,"cache_creation_tokens":100}`,
		`"cache_read_input_tokens":600,"cache_creation_input_tokens":100`,
	} {
		raw := []byte(`{"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":50,"total_tokens":1050,"completion_tokens_details":{"reasoning_tokens":20,"image_tokens":5},` + cache + `}}`)
		body, usage := chatCompletionsToGeminiNative(raw, "gemini-2.5-flash")
		require.Equal(t, ClaudeUsage{InputTokens: 300, OutputTokens: 50, CacheReadInputTokens: 600, CacheCreationInputTokens: 100, ImageOutputTokens: 5}, usage)
		require.Equal(t, int64(600), gjson.GetBytes(body, "usageMetadata.cachedContentTokenCount").Int())
		require.Equal(t, int64(30), gjson.GetBytes(body, "usageMetadata.candidatesTokenCount").Int())
		require.Equal(t, int64(20), gjson.GetBytes(body, "usageMetadata.thoughtsTokenCount").Int())
		require.Equal(t, int64(1050), gjson.GetBytes(body, "usageMetadata.totalTokenCount").Int())
	}
}

func TestGeminiBridgeResponsesStreamTerminalAliases(t *testing.T) {
	for _, event := range []string{"response.completed", "response.done", "response.incomplete"} {
		for _, nested := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/nested=%v", event, nested), func(t *testing.T) {
				usage := `,"usage":` + geminiBridgeResponsesUsage
				response := `{"status":"completed"`
				if nested {
					response += usage
				}
				response += `}`
				terminal := `{"response":` + response
				if !nested {
					terminal += usage
				}
				terminal += `}`
				body := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\nevent: " + event + "\ndata: " + terminal + "\n\n"
				svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) { return geminiBridgeResponse(body), nil }}}
				c, rec := geminiBridgeContext()
				account := geminiBridgeAccount(APIProtocolResponses)
				result, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
				require.NoError(t, err)
				require.Equal(t, 1, strings.Count(rec.Body.String(), `"text":"hello"`))
				require.Equal(t, 1, strings.Count(rec.Body.String(), `"finishReason":"STOP"`))
				requireGeminiBridgeBilling(t, result, account, false)
			})
		}
	}
}

func TestGeminiBridgeExplicitFailureAndCancellationKeepUsage(t *testing.T) {
	for _, status := range []string{"failed", "cancelled", "canceled"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%v", status, stream), func(t *testing.T) {
				payload := `{"status":"` + status + `","usage":` + geminiBridgeResponsesUsage + `}`
				if stream {
					payload = "event: response." + status + "\ndata: {\"response\":" + payload + "}\n\n"
				}
				response := geminiBridgeResponse(payload)
				svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) { return response, nil }}}
				c, rec := geminiBridgeContext()
				account := geminiBridgeAccount(APIProtocolResponses)
				result, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-flash", "generateContent", stream, []byte(geminiBridgeRequest))
				require.Error(t, err)
				var failover *UpstreamFailoverError
				require.False(t, errors.As(err, &failover))
				require.NotContains(t, rec.Body.String(), `"finishReason"`)
				require.Contains(t, rec.Body.String(), `"error"`)
				require.NotNil(t, result)
				requireGeminiBridgeBilling(t, result, account, status == "failed")
			})
		}
	}
}

func TestGeminiBridgeResponsesErrorPreludeKeepsTerminalUsage(t *testing.T) {
	body := "event: error\ndata: {\"error\":{\"type\":\"server_error\",\"message\":\"generation failed\"}}\n\n" +
		"event: response.failed\ndata: {\"response\":{\"status\":\"failed\",\"usage\":" + geminiBridgeResponsesUsage + "}}\n\n"
	svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) { return geminiBridgeResponse(body), nil }}}
	c, rec := geminiBridgeContext()
	account := geminiBridgeAccount(APIProtocolResponses)
	result, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
	require.Error(t, err)
	require.NotContains(t, rec.Body.String(), `"finishReason"`)
	require.Equal(t, 1, strings.Count(rec.Body.String(), `"error"`))
	requireGeminiBridgeBilling(t, result, account, true)
}

func TestGeminiBridgeHTTPClientErrorsDoNotRetry(t *testing.T) {
	for _, status := range []int{400, 404, 422} {
		for _, protocol := range []string{APIProtocolChatCompletions, APIProtocolResponses} {
			t.Run(fmt.Sprintf("%s/%d", protocol, status), func(t *testing.T) {
				calls := 0
				svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
					calls++
					response := geminiBridgeResponse(`{"error":{"type":"invalid_request_error","message":"unsupported parameter"}}`)
					response.StatusCode = status
					return response, nil
				}}}
				c, rec := geminiBridgeContext()
				result, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(protocol), "gemini-2.5-flash", "generateContent", false, []byte(geminiBridgeRequest))
				require.Error(t, err)
				require.Nil(t, result)
				require.Equal(t, status, rec.Code)
				require.Equal(t, 1, calls)
				var failover *UpstreamFailoverError
				require.False(t, errors.As(err, &failover))
			})
		}
	}
}

func TestGeminiBridgeStreamErrorsNeverSynthesizeStop(t *testing.T) {
	partial := "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}],\"usage\":" + geminiBridgeChatUsage + "}\n\n"
	for _, tc := range []struct {
		name, tail string
		status     int
	}{
		{"truncated", "", 502},
		{"malformed", "data: {broken}\n\n", 502},
		{"bare-error", "data: {\"error\":{\"type\":\"invalid_request_error\",\"message\":\"unsupported parameter\"}}\n\n", 400},
		{"scanner-limit", "data: " + strings.Repeat("x", 1024*1024) + "\n\n", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) { return geminiBridgeResponse(partial + tc.tail), nil }}}
			c, rec := geminiBridgeContext()
			account := geminiBridgeAccount(APIProtocolChatCompletions)
			result, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
			require.Error(t, err)
			require.NotContains(t, rec.Body.String(), `"finishReason"`)
			var final []byte
			forEachOpenAISSEDataPayload(rec.Body.String(), func(data []byte) { final = data })
			require.Equal(t, int64(tc.status), gjson.GetBytes(final, "error.code").Int())
			requireGeminiBridgeBilling(t, result, account, tc.name == "bare-error")
		})
	}
}

type geminiBridgeEndingReader struct {
	io.Reader
	err    error
	onEnd  func()
	closed bool
}

func (r *geminiBridgeEndingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF {
		if r.onEnd != nil {
			r.onEnd()
			r.onEnd = nil
		}
		if r.err != nil {
			return n, r.err
		}
	}
	return n, err
}

func (r *geminiBridgeEndingReader) Close() error { r.closed = true; return nil }

func TestGeminiBridgeCanceledReadKeepsPartialUsage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader := &geminiBridgeEndingReader{Reader: strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}],\"usage\":" + geminiBridgeChatUsage + "}\n\n"), err: context.Canceled, onEnd: cancel}
	svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
		response := geminiBridgeResponse("")
		response.Body = reader
		return response, nil
	}}}
	c, rec := geminiBridgeContext()
	c.Request = c.Request.WithContext(ctx)
	account := geminiBridgeAccount(APIProtocolChatCompletions)
	result, err := svc.ForwardNative(ctx, c, account, "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, reader.closed)
	require.True(t, result.ClientDisconnect)
	require.NotContains(t, rec.Body.String(), `"finishReason"`)
	requireGeminiBridgeBilling(t, result, account, false)
}

func TestGeminiBridgeStreamMissingUsageIsNotSuccessfulFreeResponse(t *testing.T) {
	body := "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}],\"usage\":null}\n\ndata: [DONE]\n\n"
	svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) { return geminiBridgeResponse(body), nil }}}
	c, rec := geminiBridgeContext()
	result, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(APIProtocolChatCompletions), "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
	require.ErrorContains(t, err, "omitted usage")
	require.Zero(t, result.Usage)
	require.NotContains(t, rec.Body.String(), `"finishReason":"STOP"`)
}

func TestGeminiBridgeNonStreamingReadFailureDoesNotReturnEmptySuccess(t *testing.T) {
	reader := &geminiBridgeEndingReader{Reader: strings.NewReader(`{"choices":[{"message":{"content":"hello"}}]}`), err: io.ErrUnexpectedEOF}
	svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
		response := geminiBridgeResponse("")
		response.Body = reader
		return response, nil
	}}}
	c, rec := geminiBridgeContext()
	result, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(APIProtocolChatCompletions), "gemini-2.5-flash", "generateContent", false, []byte(geminiBridgeRequest))
	require.Error(t, err)
	require.Nil(t, result)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.True(t, reader.closed)
}

type geminiBridgeStepBody struct {
	frames []string
	reads  int
	closed int
}

func (b *geminiBridgeStepBody) Read(p []byte) (int, error) {
	b.reads++
	if len(b.frames) == 0 {
		return 0, io.EOF
	}
	n := copy(p, b.frames[0])
	b.frames[0] = b.frames[0][n:]
	if b.frames[0] == "" {
		b.frames = b.frames[1:]
	}
	return n, nil
}

func (b *geminiBridgeStepBody) Close() error { b.closed++; return nil }

type geminiBridgeObservingWriter struct {
	gin.ResponseWriter
	beforeWrite func([]byte) error
}

func (w *geminiBridgeObservingWriter) Write(data []byte) (int, error) {
	if err := w.beforeWrite(data); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(data)
}

func geminiBridgeStreamFrames(protocol, text string) []string {
	if protocol == APIProtocolResponses {
		return []string{
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\",\"usage\":" + geminiBridgeResponsesUsage + "}\n\n",
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + text + "\"}\n\n",
			"event: response.completed\ndata: {\"response\":{\"status\":\"completed\",\"usage\":" + geminiBridgeResponsesUsage + "}}\n\n",
		}
	}
	return []string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}],\"usage\":" + geminiBridgeChatUsage + "}\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"" + text + "\"}}]}\n\n",
		"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":" + geminiBridgeChatUsage + "}\n\ndata: [DONE]\n\n",
	}
}

func TestGeminiBridgeStreamingOutputHoldBeforeEmission(t *testing.T) {
	for _, protocol := range []string{APIProtocolChatCompletions, APIProtocolResponses} {
		for _, insufficient := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/insufficient=%v", protocol, insufficient), func(t *testing.T) {
				fixture := newPreauthorizationFixture()
				guard := streamingPreauthorizationGuard(t, fixture)
				if insufficient {
					fixture.wallet.topUp = []LiveBalanceResult{
						{Outcome: LiveBalanceOutcomeApplied, State: LiveBalanceAttemptAuthorized},
						{Outcome: LiveBalanceOutcomeInsufficient, State: LiveBalanceAttemptAuthorized},
					}
				}
				ctx := ContextWithBalancePreauthorizationGuard(context.Background(), guard)
				text := strings.Repeat("x", 2048)
				body := &geminiBridgeStepBody{frames: geminiBridgeStreamFrames(protocol, text)}
				svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
					response := geminiBridgeResponse("")
					response.Body = body
					return response, nil
				}}}
				c, rec := geminiBridgeContext()
				c.Writer = &geminiBridgeObservingWriter{ResponseWriter: c.Writer, beforeWrite: func(data []byte) error {
					if strings.Contains(string(data), text) {
						require.GreaterOrEqual(t, fixture.wallet.topUpCalls, 2, "reserve the next window before exposing this frame")
					}
					return nil
				}}
				result, err := svc.ForwardNative(ctx, c, geminiBridgeAccount(protocol), "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
				require.Positive(t, fixture.wallet.topUpCalls)
				require.Equal(t, 1, body.closed)
				require.NotNil(t, result)
				requireGeminiBridgeBilling(t, result, geminiBridgeAccount(protocol), false)
				if insufficient {
					require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
					require.ErrorContains(t, err, "stream output hold top-up failed")
					require.Contains(t, rec.Body.String(), "hello")
					require.NotContains(t, rec.Body.String(), text)
					require.NotContains(t, rec.Body.String(), `"finishReason"`)
					require.Contains(t, rec.Body.String(), `"code":429`)
					require.Equal(t, 2, body.reads, "top-up failure must stop reading upstream")
				} else {
					require.NoError(t, err)
					require.Contains(t, rec.Body.String(), text)
					require.Contains(t, rec.Body.String(), `"finishReason":"STOP"`)
				}
			})
		}
	}
}

func TestGeminiBridgeCancellationStopsBeforeAnotherRead(t *testing.T) {
	for _, beforeRead := range []bool{false, true} {
		t.Run(fmt.Sprintf("before_read=%v", beforeRead), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			body := &geminiBridgeStepBody{frames: geminiBridgeStreamFrames(APIProtocolChatCompletions, "must not read")}
			svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
				if beforeRead {
					cancel()
				}
				response := geminiBridgeResponse("")
				response.Body = body
				return response, nil
			}}}
			c, rec := geminiBridgeContext()
			c.Writer = &geminiBridgeObservingWriter{ResponseWriter: c.Writer, beforeWrite: func([]byte) error { cancel(); return nil }}
			result, err := svc.ForwardNative(ctx, c, geminiBridgeAccount(APIProtocolChatCompletions), "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
			require.ErrorIs(t, err, context.Canceled)
			require.True(t, result.ClientDisconnect)
			require.Equal(t, 1, body.closed)
			if beforeRead {
				require.Zero(t, body.reads)
			} else {
				require.Equal(t, 1, body.reads)
				requireGeminiBridgeBilling(t, result, geminiBridgeAccount(APIProtocolChatCompletions), false)
			}
			require.NotContains(t, rec.Body.String(), "must not read")
			require.NotContains(t, rec.Body.String(), `"finishReason"`)
		})
	}
}

func TestGeminiBridgeWriterFailureStopsReading(t *testing.T) {
	body := &geminiBridgeStepBody{frames: geminiBridgeStreamFrames(APIProtocolResponses, "must not read")}
	svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
		response := geminiBridgeResponse("")
		response.Body = body
		return response, nil
	}}}
	c, _ := geminiBridgeContext()
	c.Writer = &geminiBridgeObservingWriter{ResponseWriter: c.Writer, beforeWrite: func([]byte) error { return io.ErrClosedPipe }}
	result, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(APIProtocolResponses), "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
	require.ErrorIs(t, err, io.ErrClosedPipe)
	require.True(t, result.ClientDisconnect)
	require.Equal(t, 1, body.reads)
	require.Equal(t, 1, body.closed)
	requireGeminiBridgeBilling(t, result, geminiBridgeAccount(APIProtocolResponses), false)
}

type geminiBridgeBlockingBody struct {
	started chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func (b *geminiBridgeBlockingBody) Read([]byte) (int, error) {
	close(b.started)
	<-b.closed
	return 0, io.ErrClosedPipe
}

func (b *geminiBridgeBlockingBody) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}

func TestGeminiBridgeCancellationUnblocksRead(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := &geminiBridgeBlockingBody{started: make(chan struct{}), closed: make(chan struct{})}
	defer func() { _ = body.Close() }()
	fallback := time.AfterFunc(time.Second, func() { _ = body.Close() })
	defer fallback.Stop()
	go func() { <-body.started; cancel() }()
	svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
		response := geminiBridgeResponse("")
		response.Body = body
		return response, nil
	}}}
	c, _ := geminiBridgeContext()
	result, err := svc.ForwardNative(ctx, c, geminiBridgeAccount(APIProtocolChatCompletions), "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, result.ClientDisconnect)
	require.True(t, fallback.Stop(), "cancellation must close the reader without the test timeout")
}

func TestGeminiBridgeFirstTokenIncludesHeaderWait(t *testing.T) {
	for _, protocol := range []string{APIProtocolChatCompletions, APIProtocolResponses} {
		t.Run(protocol, func(t *testing.T) {
			var headerWait time.Duration
			svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
				start := time.Now()
				time.Sleep(40 * time.Millisecond)
				headerWait = time.Since(start)
				return geminiBridgeResponse(strings.Join(geminiBridgeStreamFrames(protocol, "world"), "")), nil
			}}}
			c, _ := geminiBridgeContext()
			result, err := svc.ForwardNative(context.Background(), c, geminiBridgeAccount(protocol), "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
			require.NoError(t, err)
			require.NotNil(t, result.FirstTokenMs)
			require.GreaterOrEqual(t, *result.FirstTokenMs, int(headerWait.Milliseconds()))
			require.GreaterOrEqual(t, result.Duration.Milliseconds(), int64(*result.FirstTokenMs))
		})
	}
}

func TestGeminiBridgeErrorPreludeSuccessfulTerminalKeepsBilling(t *testing.T) {
	body := "event: error\ndata: {\"error\":{\"code\":\"invalid_request_error\",\"message\":\"synthetic prelude\"}}\n\n" +
		strings.Join(geminiBridgeStreamFrames(APIProtocolResponses, "completed answer"), "")
	svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
		return geminiBridgeResponse(body), nil
	}}}
	c, recorder := geminiBridgeContext()
	account := geminiBridgeAccount(APIProtocolResponses)
	result, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
	require.NoError(t, err)
	require.False(t, result.NonBillableUpstreamError)
	require.NotContains(t, recorder.Body.String(), `"error"`)
	require.Equal(t, 1, strings.Count(recorder.Body.String(), `"text":"hello"`))
	require.Equal(t, 1, strings.Count(recorder.Body.String(), `"text":"completed answer"`))
	requireGeminiBridgeBilling(t, result, account, false)
}

func TestGeminiBridgeRejectedRequestBilling(t *testing.T) {
	inputUsage := `{"input_tokens":1000,"output_tokens":0}`
	partialUsage := `{"input_tokens":1000,"output_tokens":50}`
	smallInput := `{"code":"input_too_small","message":"The input is too small"}`
	invalidRequest := `{"type":"invalid_request_error","message":"unsupported parameter"}`
	serverError := `{"type":"server_error","message":"upstream unavailable"}`
	failed := func(errBody, usage string) string {
		return `{"status":"failed","error":` + errBody + `,"usage":` + usage + `}`
	}
	sse := func(body string) string { return "event: response.failed\ndata: {\"response\":" + body + "}\n\n" }
	textDelta := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial output\"}\n\n"
	for _, tc := range []struct {
		name, protocol, body string
		stream, free         bool
		output               int
	}{
		{"responses-buffered-input-too-small", APIProtocolResponses, failed(smallInput, inputUsage), false, true, 0},
		{"responses-stream-input-too-small", APIProtocolResponses, sse(failed(smallInput, inputUsage)), true, true, 0},
		{"responses-stream-invalid-request", APIProtocolResponses, sse(failed(invalidRequest, inputUsage)), true, true, 0},
		{"chat-buffered-invalid-request", APIProtocolChatCompletions, failed(invalidRequest, inputUsage), false, true, 0},
		{"chat-stream-invalid-request", APIProtocolChatCompletions, "data: " + failed(invalidRequest, inputUsage) + "\n\n", true, true, 0},
		{"server-error-input-is-free", APIProtocolResponses, sse(failed(serverError, inputUsage)), true, true, 0},
		{"server-error-partial-output-is-free", APIProtocolResponses, textDelta + sse(failed(serverError, partialUsage)), true, true, 50},
		{"client-error-after-output-is-free", APIProtocolResponses, textDelta + sse(failed(invalidRequest, inputUsage)), true, true, 0},
		{"client-error-with-output-usage-is-free", APIProtocolResponses, sse(failed(invalidRequest, partialUsage)), true, true, 50},
		{"buffered-client-error-with-output-is-free", APIProtocolResponses, `{"status":"failed","error":` + invalidRequest + `,"usage":` + inputUsage + `,"output":[{"type":"message","content":[{"type":"output_text","text":"partial output"}]}]}`, false, true, 0},
		{"truncated-stream-stays-billable", APIProtocolResponses, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial output\",\"usage\":" + partialUsage + "}\n\n", true, false, 50},
		{"cancelled-without-error-stays-billable", APIProtocolResponses, "event: response.cancelled\ndata: {\"response\":{\"status\":\"cancelled\",\"usage\":" + inputUsage + "}}\n\n", true, false, 0},
		{"usage-then-explicit-error-is-free", APIProtocolResponses, "event: response.in_progress\ndata: {\"response\":{\"usage\":" + partialUsage + "}}\n\n" + sse(failed(serverError, partialUsage)), true, true, 50},
		{"chat-usage-then-error-is-free", APIProtocolChatCompletions, "data: {\"choices\":[],\"usage\":" + partialUsage + "}\n\ndata: {\"error\":" + serverError + "}\n\n", true, true, 50},
		{"cyber-policy-after-output-stays-billable", APIProtocolResponses, textDelta + sse(failed(`{"code":"cyber_policy","message":"synthetic policy rejection"}`, partialUsage)), true, false, 50},
		{"cyber-prelude-terminal-usage-stays-billable", APIProtocolResponses, "event: error\ndata: {\"error\":{\"code\":\"cyber_policy\",\"message\":\"synthetic policy rejection\"}}\n\nevent: response.failed\ndata: {\"response\":{\"status\":\"failed\",\"usage\":" + partialUsage + "}}\n\n", true, false, 50},
		{"request-error-prelude-with-terminal-usage", APIProtocolResponses, "event: error\ndata: {\"error\":" + smallInput + "}\n\nevent: response.failed\ndata: {\"response\":{\"status\":\"failed\",\"usage\":" + inputUsage + "}}\n\n", true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &GeminiMessagesCompatService{httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
				return geminiBridgeResponse(tc.body), nil
			}}}
			c, _ := geminiBridgeContext()
			account := geminiBridgeAccount(tc.protocol)
			result, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-flash", "generateContent", tc.stream, []byte(geminiBridgeRequest))
			require.Error(t, err)
			require.NotNil(t, result)
			require.Equal(t, ClaudeUsage{InputTokens: 1000, OutputTokens: tc.output}, result.Usage)
			require.Equal(t, tc.free, result.NonBillableUpstreamError)
			logs := &openAIRecordUsageLogRepoStub{inserted: true}
			repo := &openAIRecordUsageBillingRepoStub{}
			billing := NewBillingService(&config.Config{}, &PricingService{pricingData: map[string]*LiteLLMModelPricing{
				"gemini-2.5-flash": {InputCostPerToken: 1e-6, OutputCostPerToken: 2e-6},
			}})
			gateway := &GatewayService{usageLogRepo: logs, usageBillingRepo: repo, billingService: billing,
				billingCacheService: &BillingCacheService{}, deferredService: &DeferredService{}}
			require.NoError(t, gateway.RecordUsage(context.Background(), &RecordUsageInput{
				Result: result, APIKey: &APIKey{ID: 7}, User: &User{ID: 42}, Account: account,
			}))
			require.NotNil(t, repo.lastCmd)
			require.Equal(t, 1000, repo.lastCmd.InputTokens)
			require.Equal(t, tc.output, repo.lastCmd.OutputTokens)
			if tc.free {
				require.Equal(t, 0, logs.calls, "non-billable upstream errors must not pollute usage_logs")
				require.Nil(t, logs.lastLog)
				require.Zero(t, repo.lastCmd.BalanceCost)
			} else {
				require.NotNil(t, logs.lastLog)
				require.Equal(t, 1000, logs.lastLog.InputTokens)
				require.Equal(t, tc.output, logs.lastLog.OutputTokens)
				expected, err := billing.CalculateCost(result.Model, UsageTokens{InputTokens: 1000, OutputTokens: tc.output}, 1)
				require.NoError(t, err)
				require.Positive(t, repo.lastCmd.BalanceCost)
				require.InDelta(t, expected.ActualCost, repo.lastCmd.BalanceCost, 1e-12)
				require.InDelta(t, expected.ActualCost, logs.lastLog.ActualCost, 1e-12)
			}
		})
	}
}
