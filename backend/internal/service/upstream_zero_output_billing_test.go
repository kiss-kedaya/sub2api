//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const testUpstreamReqIDHeader = "X-Oneapi-Request-Id"

func withTestUpstreamReqIDHeader(account *Account, header string) *Account {
	if account.Extra == nil {
		account.Extra = map[string]any{}
	}
	account.Extra[AccountExtraUpstreamRequestIDHeader] = header
	return account
}

func TestGatewayServiceRecordUsage_UpstreamZeroOutputClassificationAndBilling(t *testing.T) {
	zeroOutput := ClaudeUsage{InputTokens: 14503, OutputTokens: 0}
	refusalZeroOutput := ClaudeUsage{InputTokens: 14503, OutputTokens: 0, Refusal: true}
	withOutput := ClaudeUsage{InputTokens: 14503, OutputTokens: 12}

	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("accepted_zero_output_is_waived_with_stats_and_tagged/stream=%t", stream), func(t *testing.T) {
			f := newClaudeRefusalBillingFixture(t, zeroOutput, stream, false, true)
			withTestUpstreamReqIDHeader(f.input.Account, testUpstreamReqIDHeader)
			f.input.Result.UpstreamHeaders = http.Header{testUpstreamReqIDHeader: {"oneapi-20261123-001"}}
			log := f.record(t)

			// 对照组：没有上游 request-id 的同 token 零输出完成请求同样免扣用户费，但不打 type=7，且保留上游统计成本
			ctl := newClaudeRefusalBillingFixture(t, zeroOutput, stream, false, true)
			ctlLog := ctl.record(t)

			require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
			require.Equal(t, stream, log.Stream)
			require.NotNil(t, log.UpstreamRequestID)
			require.Equal(t, "oneapi-20261123-001", *log.UpstreamRequestID)
			require.Zero(t, log.TotalCost, "零输出完成响应免扣用户费")
			require.Zero(t, log.ActualCost, "零输出完成响应免扣用户费")
			require.Zero(t, ctlLog.TotalCost)
			require.Zero(t, ctlLog.ActualCost)
			require.NotNil(t, log.AccountStatsCost, "必须保留上游成本基数供对账")
			require.Positive(t, *log.AccountStatsCost)
			require.NotNil(t, ctlLog.AccountStatsCost)
			require.InDelta(t, *ctlLog.AccountStatsCost, *log.AccountStatsCost, 1e-12)
			require.NotNil(t, f.billingRepo.lastCmd)
			require.Zero(t, f.billingRepo.lastCmd.BalanceCost)
			require.Zero(t, ctl.billingRepo.lastCmd.BalanceCost)
			require.NotEqual(t, RequestTypeUpstreamZeroOutput, ctlLog.RequestType, "无 upstream_request_id 不得标为 7")

			log.SyncRequestTypeAndLegacyFields()
			require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
			require.Equal(t, stream, log.Stream)
			require.False(t, log.OpenAIWSMode)
		})

		t.Run(fmt.Sprintf("refusal_beats_upstream_zero_output/stream=%t", stream), func(t *testing.T) {
			f := newClaudeRefusalBillingFixture(t, refusalZeroOutput, stream, false, true)
			withTestUpstreamReqIDHeader(f.input.Account, testUpstreamReqIDHeader)
			f.input.Result.UpstreamHeaders = http.Header{testUpstreamReqIDHeader: {"oneapi-refusal-001"}}
			log := f.record(t)

			require.Equal(t, RequestTypeClaudeRefusal, log.RequestType, "type=6 必须优先于 type=7")
			require.Equal(t, stream, log.Stream)
			require.NotNil(t, log.UpstreamRequestID)
		})

		t.Run(fmt.Sprintf("client_disconnect_not_tagged_as_7/stream=%t", stream), func(t *testing.T) {
			for _, withUpstreamID := range []bool{false, true} {
				f := newClaudeRefusalBillingFixture(t, zeroOutput, stream, false, true)
				f.input.Result.ClientDisconnect = true
				if withUpstreamID {
					withTestUpstreamReqIDHeader(f.input.Account, testUpstreamReqIDHeader)
					f.input.Result.UpstreamHeaders = http.Header{testUpstreamReqIDHeader: {"oneapi-disc-001"}}
				}
				log := f.record(t)
				require.NotEqual(t, RequestTypeUpstreamZeroOutput, log.RequestType)
				log.SyncRequestTypeAndLegacyFields()
				if stream {
					require.Equal(t, RequestTypeStream, log.RequestType)
				} else {
					require.Equal(t, RequestTypeSync, log.RequestType)
				}
			}
		})

		t.Run(fmt.Sprintf("positive_output_stays_sync_or_stream/stream=%t", stream), func(t *testing.T) {
			f := newClaudeRefusalBillingFixture(t, withOutput, stream, false, true)
			withTestUpstreamReqIDHeader(f.input.Account, testUpstreamReqIDHeader)
			f.input.Result.UpstreamHeaders = http.Header{testUpstreamReqIDHeader: {"oneapi-ok-001"}}
			log := f.record(t)

			require.Equal(t, RequestTypeUnknown, log.RequestType)
			log.SyncRequestTypeAndLegacyFields()
			if stream {
				require.Equal(t, RequestTypeStream, log.RequestType)
			} else {
				require.Equal(t, RequestTypeSync, log.RequestType)
			}
		})
	}

	t.Run("non_billable_upstream_error_not_tagged_and_skipped", func(t *testing.T) {
		f := newClaudeRefusalBillingFixture(t, zeroOutput, false, false, true)
		withTestUpstreamReqIDHeader(f.input.Account, testUpstreamReqIDHeader)
		f.input.Result.UpstreamHeaders = http.Header{testUpstreamReqIDHeader: {"oneapi-err-001"}}
		f.input.Result.NonBillableUpstreamError = true
		require.NoError(t, f.svc.RecordUsage(context.Background(), f.input))
		require.Equal(t, 0, f.usageRepo.calls)
		require.Nil(t, f.usageRepo.lastLog)
	})

	t.Run("non_token_outputs_not_misclassified_as_7", func(t *testing.T) {
		mutateCases := []struct {
			name   string
			mutate func(*RecordUsageInput)
		}{
			{"image_count", func(in *RecordUsageInput) { in.Result.ImageCount = 1 }},
			{"image_output_tokens", func(in *RecordUsageInput) { in.Result.Usage.ImageOutputTokens = 256 }},
			{"audio_usage", func(in *RecordUsageInput) { in.Result.AudioUsage = &AudioUsage{Mode: "tts", DurationOrUnits: 1} }},
			{"ocr_pages", func(in *RecordUsageInput) { in.Result.OCRPages = 2 }},
			{"cache_storage", func(in *RecordUsageInput) { in.Result.CacheStorageTokenHours = 100 }},
			{"no_output_expected_flag", func(in *RecordUsageInput) { in.Result.noOutputExpected = true }},
		}
		for _, tc := range mutateCases {
			t.Run(tc.name, func(t *testing.T) {
				f := newClaudeRefusalBillingFixture(t, zeroOutput, false, false, true)
				withTestUpstreamReqIDHeader(f.input.Account, testUpstreamReqIDHeader)
				f.input.Result.UpstreamHeaders = http.Header{testUpstreamReqIDHeader: {"oneapi-nontoken-001"}}
				tc.mutate(f.input)
				log := f.record(t)
				require.NotEqual(t, RequestTypeUpstreamZeroOutput, log.RequestType)
			})
		}
	})
}

func TestOpenAIGatewayServiceRecordUsage_UpstreamZeroOutputPaths(t *testing.T) {
	newFixture := func(t *testing.T, result *OpenAIForwardResult, inbound, upstream string, cyberBlocked bool, withHeader bool) (*UsageLog, *openAIRecordUsageBillingRepoStub) {
		t.Helper()
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		svc.usageBillingRepo = billingRepo
		account := &Account{ID: 801, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		if withHeader {
			withTestUpstreamReqIDHeader(account, testUpstreamReqIDHeader)
		}
		require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result:           result,
			APIKey:           &APIKey{ID: 802, User: &User{ID: 803}, Group: &Group{ID: 804, Platform: PlatformOpenAI, RateMultiplier: 1}},
			User:             &User{ID: 803},
			Account:          account,
			InboundEndpoint:  inbound,
			UpstreamEndpoint: upstream,
			CyberBlocked:     cyberBlocked,
		}))
		require.Equal(t, 1, usageRepo.calls)
		require.NotNil(t, usageRepo.lastLog)
		return usageRepo.lastLog, billingRepo
	}

	headers := http.Header{testUpstreamReqIDHeader: {"oneapi-openai-001"}}

	t.Run("chat_completions_and_responses_zero_output_promotes_to_7", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			endpoint string
			stream   bool
		}{
			{"chat_completions_sync", "/v1/chat/completions", false},
			{"chat_completions_stream", "/v1/chat/completions", true},
			{"responses_sync", "/v1/responses", false},
			{"responses_stream", "/v1/responses", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				log, billingRepo := newFixture(t, &OpenAIForwardResult{
					RequestID:       "req-oa-zero",
					UpstreamHeaders: headers,
					Usage:           OpenAIUsage{InputTokens: 2000, OutputTokens: 0},
					Model:           "gpt-5.1",
					Stream:          tc.stream,
					Duration:        2 * time.Second,
				}, tc.endpoint, tc.endpoint, false, true)
				require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
				require.Equal(t, tc.stream, log.Stream)
				require.Zero(t, log.TotalCost)
				require.Zero(t, log.ActualCost)
				require.Zero(t, billingRepo.lastCmd.BalanceCost)
				require.NotNil(t, log.AccountStatsCost)
				require.Positive(t, *log.AccountStatsCost)
			})
		}
	})

	t.Run("cyber_blocked_and_ws_v2_and_refusal_never_overwritten_by_7", func(t *testing.T) {
		cyberLog, _ := newFixture(t, &OpenAIForwardResult{
			RequestID:       "req-oa-cyber",
			UpstreamHeaders: headers,
			Usage:           OpenAIUsage{InputTokens: 500, OutputTokens: 0},
			Model:           "gpt-5.1",
		}, "/v1/responses", "/v1/responses", true, true)
		require.Equal(t, RequestTypeCyberBlocked, cyberLog.RequestType)

		wsLog, _ := newFixture(t, &OpenAIForwardResult{
			RequestID:       "req-oa-ws",
			UpstreamHeaders: headers,
			Usage:           OpenAIUsage{InputTokens: 500, OutputTokens: 0},
			Model:           "gpt-5.1",
			Stream:          true,
			OpenAIWSMode:    true,
		}, "/v1/responses", "/v1/responses", false, true)
		wsLog.SyncRequestTypeAndLegacyFields()
		require.Equal(t, RequestTypeWSV2, wsLog.RequestType)

		refusalLog, _ := newFixture(t, &OpenAIForwardResult{
			RequestID:       "req-oa-refusal",
			UpstreamHeaders: headers,
			Usage:           OpenAIUsage{InputTokens: 500, OutputTokens: 0, Refusal: true},
			Model:           "claude-sonnet-4",
		}, "/v1/messages", "/v1/messages", false, true)
		require.Equal(t, RequestTypeClaudeRefusal, refusalLog.RequestType)
	})

	t.Run("embeddings_and_media_and_disconnect_and_missing_id_not_7", func(t *testing.T) {
		embLog, _ := newFixture(t, &OpenAIForwardResult{
			RequestID:       "req-oa-emb",
			UpstreamHeaders: headers,
			Usage:           OpenAIUsage{InputTokens: 120, OutputTokens: 0},
			Model:           "text-embedding-3-small",
		}, "/v1/embeddings", "/v1/embeddings", false, true)
		require.NotEqual(t, RequestTypeUpstreamZeroOutput, embLog.RequestType)

		videoLog, _ := newFixture(t, &OpenAIForwardResult{
			RequestID:            "req-oa-vid",
			UpstreamHeaders:      headers,
			Usage:                OpenAIUsage{InputTokens: 0, OutputTokens: 0},
			Model:                "grok-imagine-video",
			VideoCount:           1,
			VideoDurationSeconds: 5,
		}, "/v1/videos", "/v1/videos", false, true)
		require.NotEqual(t, RequestTypeUpstreamZeroOutput, videoLog.RequestType)

		discLog, _ := newFixture(t, &OpenAIForwardResult{
			RequestID:        "req-oa-disc",
			UpstreamHeaders:  headers,
			Usage:            OpenAIUsage{InputTokens: 500, OutputTokens: 0},
			Model:            "gpt-5.1",
			ClientDisconnect: true,
		}, "/v1/chat/completions", "/v1/chat/completions", false, true)
		require.NotEqual(t, RequestTypeUpstreamZeroOutput, discLog.RequestType)

		noIDLog, _ := newFixture(t, &OpenAIForwardResult{
			RequestID: "req-oa-noid",
			Usage:     OpenAIUsage{InputTokens: 500, OutputTokens: 0},
			Model:     "gpt-5.1",
		}, "/v1/chat/completions", "/v1/chat/completions", false, true)
		require.NotEqual(t, RequestTypeUpstreamZeroOutput, noIDLog.RequestType)
	})
}

func TestUpstreamZeroOutput_AnthropicForwardEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = claudeRefusalBillingModel

	zeroOutputNonStreamBody := `{"id":"msg_zero_ns","type":"message","role":"assistant","content":[],"model":"` + model + `","stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":1500,"output_tokens":0}}`
	zeroOutputStreamSSE := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_zero_s","type":"message","role":"assistant","content":[],"model":"` + model + `","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1200,"output_tokens":0}}}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":0}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
		``,
	}, "\n")

	run := func(t *testing.T, account *Account, stream bool, upstreamBody string, wantType RequestType) {
		t.Helper()
		contentType := "application/json"
		if stream {
			contentType = "text/event-stream"
		}
		upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":          {contentType},
				testUpstreamReqIDHeader: {"oneapi-anth-zero-1"},
			},
			Body: io.NopCloser(strings.NewReader(upstreamBody)),
		}}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		reqBody := `{"model":"` + model + `","messages":[{"role":"user","content":"hello"}]}`
		if stream {
			reqBody = `{"model":"` + model + `","stream":true,"messages":[{"role":"user","content":"hello"}]}`
		}
		result, err := newForwardPartialUsageServiceForTest(upstream).Forward(context.Background(), c, account, &ParsedRequest{
			Body: NewRequestBodyRef([]byte(reqBody)), Model: model, Stream: stream,
		})
		require.NoError(t, err)
		require.NotNil(t, result)

		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newGatewayRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
		require.NoError(t, svc.RecordUsage(context.Background(), &RecordUsageInput{
			Result:  result,
			APIKey:  &APIKey{ID: 1001, Group: &Group{RateMultiplier: 1}},
			User:    &User{ID: 2001},
			Account: account,
		}))
		require.Equal(t, 1, usageRepo.calls)
		require.Equal(t, wantType, usageRepo.lastLog.RequestType)
		require.Equal(t, stream, usageRepo.lastLog.Stream)
		require.NotNil(t, usageRepo.lastLog.UpstreamRequestID)
		require.Equal(t, "oneapi-anth-zero-1", *usageRepo.lastLog.UpstreamRequestID)
		if wantType == RequestTypeClaudeRefusal {
			require.Positive(t, usageRepo.lastLog.ActualCost)
		} else {
			require.Zero(t, usageRepo.lastLog.ActualCost)
			require.Zero(t, usageRepo.lastLog.TotalCost)
			require.Zero(t, billingRepo.lastCmd.BalanceCost)
			require.NotNil(t, usageRepo.lastLog.AccountStatsCost)
			require.Positive(t, *usageRepo.lastLog.AccountStatsCost)
		}
	}

	t.Run("anthropic_passthrough_non_stream_zero_output", func(t *testing.T) {
		acc := withTestUpstreamReqIDHeader(newAnthropicAPIKeyAccountForTest(), testUpstreamReqIDHeader)
		run(t, acc, false, zeroOutputNonStreamBody, RequestTypeUpstreamZeroOutput)
	})

	t.Run("anthropic_passthrough_non_stream_refusal_stays_6", func(t *testing.T) {
		acc := withTestUpstreamReqIDHeader(newAnthropicAPIKeyAccountForTest(), testUpstreamReqIDHeader)
		run(t, acc, false, claudeRefusalJSONBody, RequestTypeClaudeRefusal)
	})

	t.Run("anthropic_passthrough_stream_zero_output", func(t *testing.T) {
		acc := withTestUpstreamReqIDHeader(newAnthropicAPIKeyAccountForTest(), testUpstreamReqIDHeader)
		run(t, acc, true, zeroOutputStreamSSE, RequestTypeUpstreamZeroOutput)
	})

	t.Run("anthropic_generic_stream_zero_output", func(t *testing.T) {
		acc := withTestUpstreamReqIDHeader(newAnthropicAPIKeyAccountForTest(), testUpstreamReqIDHeader)
		acc.Extra["anthropic_passthrough"] = false
		run(t, acc, true, zeroOutputStreamSSE, RequestTypeUpstreamZeroOutput)
	})
}

func TestUpstreamZeroOutput_OpenAIChatAndResponsesCarryUpstreamHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	zeroOutputResponsesSSE := strings.Join([]string{
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_zero_1","object":"response","status":"completed","model":"gpt-5.1","output":[],"usage":{"input_tokens":900,"output_tokens":0,"total_tokens":900}}}`,
		``,
		``,
	}, "\n")

	settle := func(t *testing.T, account *Account, result *OpenAIForwardResult, endpoint string) *UsageLog {
		t.Helper()
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newOpenAIRecordUsageServiceForTest(usageRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		svc.usageBillingRepo = billingRepo
		require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result:           result,
			APIKey:           &APIKey{ID: 901, User: &User{ID: 902}, Group: &Group{ID: 903, Platform: PlatformOpenAI, RateMultiplier: 1}},
			User:             &User{ID: 902},
			Account:          account,
			InboundEndpoint:  endpoint,
			UpstreamEndpoint: endpoint,
		}))
		require.Equal(t, 1, usageRepo.calls)
		return usageRepo.lastLog
	}

	t.Run("chat_completions_buffered_preserves_upstream_headers_and_tags_7", func(t *testing.T) {
		account := withTestUpstreamReqIDHeader(&Account{ID: 910, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, testUpstreamReqIDHeader)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":          {"text/event-stream"},
				"X-Request-Id":          {"req-chat-buf-1"},
				testUpstreamReqIDHeader: {"oneapi-chat-buf-1"},
			},
			Body: io.NopCloser(strings.NewReader(zeroOutputResponsesSSE)),
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		res, err := svc.handleChatBufferedStreamingResponse(resp, c, account, "gpt-5.1", "gpt-5.1", "gpt-5.1", time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.UpstreamHeaders)

		log := settle(t, account, res, "/v1/chat/completions")
		require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
		require.False(t, log.Stream)
		require.NotNil(t, log.UpstreamRequestID)
		require.Equal(t, "oneapi-chat-buf-1", *log.UpstreamRequestID)
	})

	t.Run("chat_completions_stream_preserves_upstream_headers_and_tags_7", func(t *testing.T) {
		account := withTestUpstreamReqIDHeader(&Account{ID: 911, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, testUpstreamReqIDHeader)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":          {"text/event-stream"},
				"X-Request-Id":          {"req-chat-str-1"},
				testUpstreamReqIDHeader: {"oneapi-chat-str-1"},
			},
			Body: io.NopCloser(strings.NewReader(zeroOutputResponsesSSE)),
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		res, err := svc.handleChatStreamingResponse(resp, c, account, "gpt-5.1", "gpt-5.1", "gpt-5.1", time.Now(), 100)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.UpstreamHeaders)

		log := settle(t, account, res, "/v1/chat/completions")
		require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
		require.True(t, log.Stream)
		require.NotNil(t, log.UpstreamRequestID)
		require.Equal(t, "oneapi-chat-str-1", *log.UpstreamRequestID)
	})
	t.Run("responses_passthrough_preserves_upstream_headers_and_tags_7", func(t *testing.T) {
		account := withTestUpstreamReqIDHeader(&Account{
			ID:          912,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key"},
		}, testUpstreamReqIDHeader)
		reqBody := []byte(`{"model":"gpt-5.1","stream":false,"input":"hello"}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(reqBody)))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type":          {"application/json"},
				"X-Request-Id":          {"req-resp-pt-1"},
				testUpstreamReqIDHeader: {"oneapi-resp-pt-1"},
			},
			Body: io.NopCloser(strings.NewReader(`{"id":"resp_pt_zero","object":"response","status":"completed","model":"gpt-5.1","output":[],"usage":{"input_tokens":700,"output_tokens":0,"total_tokens":700}}`)),
		}}
		svc := openAIClientToolsTestService(upstream)
		res, err := svc.forwardOpenAIPassthrough(context.Background(), c, account, reqBody, reqBody, "gpt-5.1", false, nil, false, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.UpstreamHeaders)

		log := settle(t, account, res, "/v1/responses")
		require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
		require.False(t, log.Stream)
		require.NotNil(t, log.UpstreamRequestID)
		require.Equal(t, "oneapi-resp-pt-1", *log.UpstreamRequestID)
		require.Zero(t, log.ActualCost)
		require.Zero(t, log.TotalCost)
		require.NotNil(t, log.AccountStatsCost)
		require.Positive(t, *log.AccountStatsCost)
	})
}

func TestUpstreamZeroOutput_GeminiSafetyAndCountTokensEndToEnd(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const geminiSafetyJSON = `{"candidates":[{"content":{},"finishReason":"SAFETY","index":0}],"usageMetadata":{"promptTokenCount":800,"totalTokenCount":800}}`
	const geminiSafetySSE = "data: " + geminiSafetyJSON + "\n\n"
	const geminiCountTokensJSON = `{"totalTokens":42}`

	runGemini := func(t *testing.T, action string, stream bool, contentType, respBody string) *UsageLog {
		t.Helper()
		account := withTestUpstreamReqIDHeader(geminiSignalTestAccount(), "x-goog-request-id")
		httpStub := &geminiCompatHTTPUpstreamStub{
			response: &http.Response{
				StatusCode: http.StatusOK,
				Header: http.Header{
					"Content-Type":      {contentType},
					"X-Goog-Request-Id": {"goog-req-safety-1"},
				},
				Body: io.NopCloser(strings.NewReader(respBody)),
			},
		}
		geminiSvc := &GeminiMessagesCompatService{
			httpUpstream:     httpStub,
			cfg:              &config.Config{},
			rateLimitService: NewRateLimitService(&errorPolicyRepoStub{}, nil, &config.Config{}, nil, nil),
		}
		c, _ := newGeminiNativeTestContext(t)
		result, err := geminiSvc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", action, stream, geminiSignalTestRequest())
		require.NoError(t, err)
		require.NotNil(t, result)
		require.False(t, result.NonBillableUpstreamError)

		groupID := int64(711)
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		gwSvc := newGatewayRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
		gwSvc.billingService = NewBillingService(&config.Config{}, &PricingService{pricingData: map[string]*LiteLLMModelPricing{
			"gemini-2.5-pro": {InputCostPerToken: 1.25e-6, OutputCostPerToken: 10e-6},
		}})
		require.NoError(t, gwSvc.RecordUsage(context.Background(), &RecordUsageInput{
			Result:          result,
			APIKey:          &APIKey{ID: 710, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformGemini, RateMultiplier: 1}},
			User:            &User{ID: 712},
			Account:         account,
			InboundEndpoint: "/v1beta/models",
		}))
		require.Equal(t, 1, usageRepo.calls)
		return usageRepo.lastLog
	}

	t.Run("gemini_non_stream_safety_zero_output_tags_7_and_waives", func(t *testing.T) {
		log := runGemini(t, "generateContent", false, "application/json", geminiSafetyJSON)
		require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
		require.False(t, log.Stream)
		require.Equal(t, 800, log.InputTokens)
		require.Zero(t, log.OutputTokens)
		require.NotNil(t, log.UpstreamRequestID)
		require.Equal(t, "goog-req-safety-1", *log.UpstreamRequestID)
		require.Zero(t, log.ActualCost)
		require.Zero(t, log.TotalCost)
		require.NotNil(t, log.AccountStatsCost)
		require.Positive(t, *log.AccountStatsCost)
	})

	t.Run("gemini_stream_safety_zero_output_tags_7_and_waives", func(t *testing.T) {
		log := runGemini(t, "streamGenerateContent", true, "text/event-stream; charset=utf-8", geminiSafetySSE)
		require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
		require.True(t, log.Stream)
		require.Equal(t, 800, log.InputTokens)
		require.Zero(t, log.OutputTokens)
		require.NotNil(t, log.UpstreamRequestID)
		require.Equal(t, "goog-req-safety-1", *log.UpstreamRequestID)
		require.Zero(t, log.ActualCost)
		require.Zero(t, log.TotalCost)
		require.NotNil(t, log.AccountStatsCost)
		require.Positive(t, *log.AccountStatsCost)
	})

	t.Run("gemini_count_tokens_not_misclassified_as_7", func(t *testing.T) {
		log := runGemini(t, "countTokens", false, "application/json", geminiCountTokensJSON)
		require.NotEqual(t, RequestTypeUpstreamZeroOutput, log.RequestType)
		log.SyncRequestTypeAndLegacyFields()
		require.Equal(t, RequestTypeSync, log.RequestType)
	})
}
