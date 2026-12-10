//go:build unit

package service

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAnthropicUsageIterations_NonStreamAndStream(t *testing.T) {
	t.Run("non-stream Compaction API sums iterations and takes max over top-level", func(t *testing.T) {
		body := []byte(`{
			"id":"msg_compact_1",
			"type":"message",
			"stop_reason":"end_turn",
			"content":[{"type":"compaction","content":"Compacted summary text for next turn."}],
			"usage":{
				"input_tokens":100,
				"output_tokens":0,
				"cache_read_input_tokens":50,
				"iterations":[
					{"type":"compaction","input_tokens":1200,"output_tokens":450,"cache_creation_input_tokens":300,"cache_read_input_tokens":800,"cache_creation":{"ephemeral_5m_input_tokens":200,"ephemeral_1h_input_tokens":100}},
					{"type":"message","input_tokens":500,"output_tokens":250,"cache_creation_input_tokens":100,"cache_read_input_tokens":400,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":0}}
				]
			}
		}`)
		usage := parseClaudeUsageFromResponseBody(body)
		require.NotNil(t, usage)
		require.Equal(t, 1700, usage.InputTokens)
		require.Equal(t, 700, usage.OutputTokens)
		require.Equal(t, 400, usage.CacheCreationInputTokens)
		require.Equal(t, 1200, usage.CacheReadInputTokens)
		require.Equal(t, 300, usage.CacheCreation5mTokens)
		require.Equal(t, 100, usage.CacheCreation1hTokens)
	})

	t.Run("passthrough SSE message_delta sums iterations when top-level output_tokens is 0", func(t *testing.T) {
		usage := &ClaudeUsage{}
		parseSSEUsagePassthrough(`{"type":"message_start","message":{"usage":{"input_tokens":80,"output_tokens":0,"iterations":[{"type":"compaction","input_tokens":900,"output_tokens":310,"cache_read_input_tokens":600}]}}}`, usage)
		parseSSEUsagePassthrough(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":0,"iterations":[{"type":"compaction","input_tokens":900,"output_tokens":310,"cache_read_input_tokens":600},{"type":"message","input_tokens":200,"output_tokens":190,"cache_read_input_tokens":100}]}}`, usage)
		require.Equal(t, 1100, usage.InputTokens)
		require.Equal(t, 500, usage.OutputTokens)
		require.Equal(t, 700, usage.CacheReadInputTokens)
	})

	t.Run("native SSE extractSSEUsagePatch sums iterations", func(t *testing.T) {
		var event map[string]any
		err := json.Unmarshal([]byte(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":0,"iterations":[{"type":"compaction","input_tokens":600,"output_tokens":220},{"type":"message","input_tokens":150,"output_tokens":80}]}}`), &event)
		require.NoError(t, err)
		svc := &GatewayService{}
		patch := svc.extractSSEUsagePatch(event)
		require.NotNil(t, patch)
		require.True(t, patch.hasInputTokens)
		require.Equal(t, 750, patch.inputTokens)
		require.True(t, patch.hasOutputTokens)
		require.Equal(t, 300, patch.outputTokens)
	})
}

func TestAnthropicDeliveredZeroOutputAndZeroInputFallback(t *testing.T) {
	reqBody := []byte(`{"model":"claude-sonnet-4-5","max_tokens":4096,"messages":[{"role":"user","content":"Explain how blue-green deployments prevent dropped connections during rolling restarts in production."}]}`)

	t.Run("delivered non-stream content with output_tokens=0 estimates output and input", func(t *testing.T) {
		respBody := []byte(`{"id":"msg_1","type":"message","stop_reason":"pause_turn","content":[{"type":"thinking","thinking":"Analyzing the user question carefully."},{"type":"text","text":"Blue-green deployments keep old instances draining while new instances warm up."}],"usage":{"input_tokens":0,"output_tokens":0}}`)
		estOut := estimateAnthropicNonStreamOutputTokens(respBody)
		require.Greater(t, estOut, 0)

		usage := &ClaudeUsage{InputTokens: 0, OutputTokens: 0}
		filledOut, filledIn := fillDeliveredAnthropicOutputAndZeroInputUsage(usage, estOut, reqBody, 0, false, 0, "claude-sonnet-4-5")
		require.Greater(t, filledOut, 0)
		require.Equal(t, filledOut, usage.OutputTokens)
		require.Greater(t, filledIn, 0)
		require.Greater(t, usage.InputTokens+usage.CacheReadInputTokens, 0)
	})

	t.Run("stop_reason refusal with input=0 and cache=0 estimates local input", func(t *testing.T) {
		usage := &ClaudeUsage{InputTokens: 0, OutputTokens: 0, Refusal: true}
		filledOut, filledIn := fillDeliveredAnthropicOutputAndZeroInputUsage(usage, 0, reqBody, 0, false, 0, "claude-sonnet-4-5")
		require.Equal(t, 0, filledOut)
		require.Greater(t, filledIn, 0)
		require.Greater(t, usage.InputTokens+usage.CacheReadInputTokens, 0)
	})
}

func TestOpenAIDeliveredZeroOutputAndPolicyRefusalSemantics(t *testing.T) {
	t.Run("response.incomplete with delivered content and output_tokens=0 estimates output", func(t *testing.T) {
		reqBody := []byte(`{"model":"gpt-5.2","input":"Write a long technical report about distributed consensus protocols."}`)
		respBody := []byte(`{"id":"resp_inc_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"Raft decomposes consensus into leader election, log replication, and safety guarantees."}]}],"usage":{"input_tokens":0,"output_tokens":0}}`)
		estOut := estimateOpenAIResponsesNonStreamOutputTokens(respBody)
		require.Greater(t, estOut, 0)

		usage := &OpenAIUsage{InputTokens: 0, OutputTokens: 0}
		filledOut, filledIn := fillDeliveredOpenAIOutputAndZeroInputUsage(usage, estOut, reqBody, 0, false, 0, incompleteProtocolOpenAIResponses, "gpt-5.2")
		require.Greater(t, filledOut, 0)
		require.Greater(t, usage.OutputTokens, 0)
		require.Greater(t, filledIn, 0)
		require.Greater(t, usage.InputTokens, 0)
	})

	t.Run("Zhipu sensitive and MiniMax content_filter mark policy refusal", func(t *testing.T) {
		require.True(t, isOpenAIPolicyRefusalFinishReason("sensitive"))
		require.True(t, isOpenAIPolicyRefusalFinishReason("content_filter"))
		require.False(t, isOpenAIPolicyRefusalFinishReason("stop"))
		require.True(t, openAIChatBodyHasPolicyRefusal([]byte(`{"choices":[{"finish_reason":"sensitive","message":{"content":""}}]}`)))
		require.True(t, openAIChatBodyHasPolicyRefusal([]byte(`{"choices":[{"finish_reason":"content_filter","message":{"reasoning_content":"checking policy"}}]}`)))
	})

	t.Run("raw Chat Completions stream stamps TTFT on thinking/reasoning_details, recovers 0-output, and marks refusal", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		sse := strings.Join([]string{
			`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"glm-4.7","choices":[{"index":0,"delta":{"role":"assistant","thinking":"Step one: evaluate request carefully."},"finish_reason":null}]}`,
			``,
			`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"glm-4.7","choices":[{"index":0,"delta":{"content":"Blocked by safety policy."},"finish_reason":"sensitive"}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`,
			``,
			`data: [DONE]`,
			``,
		}, "\n")

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		reqBody := []byte(`{"model":"glm-4.7","stream":true,"messages":[{"role":"user","content":"Hello world test prompt for raw chat completions."}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		account := &Account{ID: 77, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		stashCompatUpstreamRequestBodyForProtocol(c, account, reqBody, incompleteProtocolOpenAIChat, "glm-4.7")

		res, err := svc.streamRawChatCompletions(c, resp, account, "glm-4.7", "glm-4.7", "glm-4.7", nil, nil, time.Now().Add(-25*time.Millisecond), len(reqBody))
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.FirstTokenMs, "thinking delta must stamp FirstTokenMs")
		require.True(t, res.Usage.Refusal, "finish_reason=sensitive must mark Refusal")
		require.True(t, res.PolicyRefusalBilled, "finish_reason=sensitive must set PolicyRefusalBilled")
		require.Greater(t, res.Usage.OutputTokens, 0, "delivered thinking+content must recover output_tokens>0")
		require.Greater(t, res.Usage.InputTokens, 0, "zero-input with delivered output must estimate input tokens")
	})
}

func TestTTFTAccuracyFilters(t *testing.T) {
	t.Run("Anthropic TTFT ignores ping, message_start, content_block_start, message_stop, and empty deltas", func(t *testing.T) {
		require.False(t, anthropicFastDeltaStartsTTFT("text_delta", ""))
		require.False(t, anthropicFastDeltaStartsTTFT("text_delta", `""`))
		require.False(t, anthropicFastDeltaStartsTTFT("signature_delta", `"sig"`))
		require.True(t, anthropicFastDeltaStartsTTFT("text_delta", `"Hi"`))
		require.True(t, anthropicFastDeltaStartsTTFT("thinking_delta", `"plan"`))
		require.True(t, anthropicFastDeltaStartsTTFT("input_json_delta", `"{\"a\":1}"`))

		require.False(t, anthropicSlowFrameStartsTTFT(`{"type":"ping"}`))
		require.False(t, anthropicSlowFrameStartsTTFT(`{"type":"message_start","message":{"id":"msg_1"}}`))
		require.False(t, anthropicSlowFrameStartsTTFT(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`))
		require.False(t, anthropicSlowFrameStartsTTFT(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":""}}`))
		require.False(t, anthropicSlowFrameStartsTTFT(`{"type":"message_stop"}`))
		require.True(t, anthropicSlowFrameStartsTTFT(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`))
		require.True(t, anthropicSlowFrameStartsTTFT(`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"step"}}`))
		require.True(t, anthropicSlowFrameStartsTTFT(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`))
	})

	t.Run("OpenAI Responses SSE and WS ignore relay_ready, keepalive, and whitespace-only reasoning_summary_text.delta", func(t *testing.T) {
		require.True(t, openAIStreamEventIsPreamble("response.relay_ready"))
		require.True(t, openAIStreamEventIsPreamble("keepalive"))
		require.True(t, openAIStreamEventIsPreamble("codex.client.keepalive"))

		require.False(t, openAIStreamFrameStartsVisibleOutput(parseOpenAISSEDataFrame([]byte(`{"type":"response.reasoning_summary_text.delta","delta":" "}`), "")))
		require.False(t, openAIStreamFrameStartsVisibleOutput(parseOpenAISSEDataFrame([]byte(`{"type":"response.reasoning_summary_text.delta","delta":"\n\t "}`), "")))
		require.True(t, openAIStreamFrameStartsVisibleOutput(parseOpenAISSEDataFrame([]byte(`{"type":"response.reasoning_summary_text.delta","delta":"Thinking"}`), "")))
		require.False(t, openAIStreamFrameStartsVisibleOutput(parseOpenAISSEDataFrame([]byte(`{"type":"response.relay_ready"}`), "")))

		require.False(t, isOpenAIWSTokenEventWithPayload("response.relay_ready", []byte(`{"type":"response.relay_ready"}`)))
		require.False(t, isOpenAIWSTokenEventWithPayload("keepalive", []byte(`{"type":"keepalive"}`)))
		require.False(t, isOpenAIWSTokenEventWithPayload("codex.client.keepalive", []byte(`{"type":"codex.client.keepalive"}`)))
		require.False(t, isOpenAIWSTokenEventWithPayload("response.reasoning_summary_text.delta", []byte(`{"type":"response.reasoning_summary_text.delta","delta":" "}`)))
		require.True(t, isOpenAIWSTokenEventWithPayload("response.reasoning_summary_text.delta", []byte(`{"type":"response.reasoning_summary_text.delta","delta":"Step 1"}`)))
	})
}

func TestChannelMonitorV2AndSmartRoutingP95Degradation(t *testing.T) {
	thresholds := DefaultChannelMonitorV2HealthThresholds()
	p50 := int64(1800)

	t.Run("P95 > 30s degrades healthy route to warning and caps TTFT and overall scores", func(t *testing.T) {
		p95 := int64(35000)
		res := ChannelMonitorV2HealthForWithThresholds(ChannelMonitorV2Metric{
			RequestCount:         100,
			SuccessRate:          1.0,
			ErrorRate:            0,
			CacheRate:            0.9,
			CacheRateDenominator: 100,
			TTFT: ChannelMonitorV2Latency{
				SampleCount: 100,
				P50Ms:       &p50,
				P95Ms:       &p95,
			},
		}, thresholds)
		require.NotNil(t, res.TTFTScore)
		require.LessOrEqual(t, *res.TTFTScore, 50.0)
		require.Equal(t, "warning", res.TTFT)
		require.Equal(t, "warning", res.Overall)
		require.NotNil(t, res.Score)
		require.LessOrEqual(t, *res.Score, 75.0)
	})

	t.Run("P95 > 60s forces critical status and severe score cap", func(t *testing.T) {
		p95 := int64(65000)
		res := ChannelMonitorV2HealthForWithThresholds(ChannelMonitorV2Metric{
			RequestCount:         100,
			SuccessRate:          1.0,
			ErrorRate:            0,
			CacheRate:            0.9,
			CacheRateDenominator: 100,
			TTFT: ChannelMonitorV2Latency{
				SampleCount: 100,
				P50Ms:       &p50,
				P95Ms:       &p95,
			},
		}, thresholds)
		require.NotNil(t, res.TTFTScore)
		require.LessOrEqual(t, *res.TTFTScore, 15.0)
		require.Equal(t, "critical", res.TTFT)
		require.Equal(t, "critical", res.Overall)
		require.NotNil(t, res.Score)
		require.LessOrEqual(t, *res.Score, 45.0)
	})

	t.Run("smart routing effective TTFT preserves P50 when P95 is absent and penalizes P95 > 30s / > 60s", func(t *testing.T) {
		require.InDelta(t, 1800.0, effectiveRouteQualityTTFTMs(&p50, nil), 0.01)

		p95Warn := int64(35000)
		effWarn := effectiveRouteQualityTTFTMs(&p50, &p95Warn)
		require.GreaterOrEqual(t, effWarn, 0.75*groupRouteQualityTTFTTargetMs)

		p95Crit := int64(65000)
		effCrit := effectiveRouteQualityTTFTMs(&p50, &p95Crit)
		require.GreaterOrEqual(t, effCrit, groupRouteQualityTTFTTargetMs)
	})
}

func TestPopulateConnectionTraceFromDetail(t *testing.T) {
	rec := ConnectionTrace{
		Detail: requesttiming.Snapshot{
			Attempts: []requesttiming.Attempt{
				{Kind: "egress", Status: 502, Error: "timeout", TLSVersion: "TLS 1.3"},
				{Kind: "egress", Status: 200, TLSVersion: "TLS 1.3"},
			},
		},
	}
	PopulateConnectionTraceFromDetail(&rec)
	require.Equal(t, "502,200", rec.UpstreamStatus)
	require.Equal(t, "timeout", rec.NetworkError)
	require.Equal(t, "TLS 1.3", rec.TLSVersion)
}

func TestCodeRabbitFixes_IterationsTTL_ReasoningDedup_RefusalPreservation(t *testing.T) {
	t.Run("iterations cache_creation defers unattributed remainder to final billing without polluting reported 5m/1h", func(t *testing.T) {
		usage := &ClaudeUsage{
			InputTokens:              10,
			CacheCreationInputTokens: 100,
			CacheCreation1hTokens:    100,
		}
		// Intermediate update: total=400, 1h still 100, no 5m reported -> 5m must stay 0!
		rawMid := gjson.Parse(`{
			"cache_creation_input_tokens": 100,
			"cache_creation": {"ephemeral_1h_input_tokens": 100},
			"iterations": [
				{"input_tokens": 50, "output_tokens": 20, "cache_creation_input_tokens": 300},
				{"input_tokens": 40, "output_tokens": 15, "cache_creation_input_tokens": 100}
			]
		}`)
		mergeAnthropicUsageIterations(rawMid, usage)
		require.Equal(t, 400, usage.CacheCreationInputTokens)
		require.Equal(t, 0, usage.CacheCreation5mTokens)
		require.Equal(t, 100, usage.CacheCreation1hTokens)
		require.True(t, usage.CacheCreationRecoveredFromIterations)

		// Final billing of partial split (400 total, 100 reported 1h, 0 reported 5m) bills 100@1h + 300@5m.
		bs := &BillingService{}
		pricing := &ModelPricing{
			SupportsCacheBreakdown: true,
			CacheCreation5mPrice:   1.0,
			CacheCreation1hPrice:   2.0,
		}
		costPartial := bs.computeCacheCreationCostWithCacheTTL(pricing, resolveClaudeUsageBillingTokens(*usage, ""), 1.0, 1.0, "")
		require.InDelta(t, 500.0, costPartial, 1e-9)

		// Later frame supplies full 1h=400: 5m remains 0 so final billing charges 400@1h = 800.0 (not diluted!).
		rawFinal := gjson.Parse(`{
			"cache_creation_input_tokens": 400,
			"iterations": [
				{"cache_creation_input_tokens": 400, "cache_creation": {"ephemeral_1h_input_tokens": 400}}
			]
		}`)
		mergeAnthropicUsageIterations(rawFinal, usage)
		require.Equal(t, 400, usage.CacheCreationInputTokens)
		require.Equal(t, 0, usage.CacheCreation5mTokens)
		require.Equal(t, 400, usage.CacheCreation1hTokens)
		costFull1h := bs.computeCacheCreationCostWithCacheTTL(pricing, resolveClaudeUsageBillingTokens(*usage, ""), 1.0, 1.0, "")
		require.InDelta(t, 800.0, costFull1h, 1e-9)

		// Equal aggregate (top=400, 1h=100, iterations total=400 without TTL details) still marks recovered and honors 1h override.
		eqUsage := &ClaudeUsage{
			CacheCreationInputTokens: 400,
			CacheCreation1hTokens:    100,
		}
		mergeAnthropicUsageIterations(gjson.Parse(`{"cache_creation_input_tokens":400,"iterations":[{"cache_creation_input_tokens":400}]}`), eqUsage)
		require.True(t, eqUsage.CacheCreationRecoveredFromIterations)
		tok1h := resolveClaudeUsageBillingTokens(*eqUsage, cacheTTLTarget1h)
		require.Equal(t, 400, tok1h.CacheCreation1hTokens)
		require.Equal(t, 0, tok1h.CacheCreation5mTokens)
	})

	t.Run("chat non-stream output estimator counts equivalent reasoning aliases only once", func(t *testing.T) {
		both := []byte(`{"choices":[{"message":{"content":"ok","reasoning":"plan carefully","reasoning_content":"plan carefully"}}]}`)
		single := []byte(`{"choices":[{"message":{"content":"ok","reasoning_content":"plan carefully"}}]}`)
		require.Equal(t, estimateOpenAIChatNonStreamOutputTokens(single), estimateOpenAIChatNonStreamOutputTokens(both))
	})

	t.Run("parseSSEUsageBytesWithType preserves Refusal set on response.incomplete", func(t *testing.T) {
		svc := &OpenAIGatewayService{}
		usage := &OpenAIUsage{Refusal: true}
		payload := []byte(`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"usage":{"input_tokens":100,"output_tokens":0}}}`)
		svc.parseSSEUsageBytesWithType(payload, "response.incomplete", usage)
		require.Equal(t, 100, usage.InputTokens)
		require.True(t, usage.Refusal)
	})

	t.Run("chat stream output meter handles thinking and reasoning_details without double counting", func(t *testing.T) {
		var mThinking apicompat.ChatCompletionsOutputMeter
		mThinking.ObservePayloadBytes([]byte(`{"choices":[{"delta":{"thinking":"step by step plan"}}]}`))
		require.Greater(t, mThinking.Tokens(), 0)

		var mDetails apicompat.ChatCompletionsOutputMeter
		mDetails.ObservePayloadBytes([]byte(`{"choices":[{"delta":{"reasoning_details":[{"text":"detail one"}]}}]}`))
		require.Greater(t, mDetails.Tokens(), 0)

		var mBoth, mSingle apicompat.ChatCompletionsOutputMeter
		mBoth.ObservePayloadBytes([]byte(`{"choices":[{"delta":{"reasoning_content":"same thought","thinking":"same thought"}}]}`))
		mSingle.ObservePayloadBytes([]byte(`{"choices":[{"delta":{"reasoning_content":"same thought"}}]}`))
		require.Equal(t, mSingle.Tokens(), mBoth.Tokens())
	})
}
