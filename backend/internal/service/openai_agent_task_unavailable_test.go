package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestIsResponsesAgentTaskUnavailableIncompleteJSON(t *testing.T) {
	t.Parallel()

	trueCases := []string{
		`{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"agent_task_unavailable"},"usage":null}`,
		`{"id":"resp_2","status":"incomplete","incomplete_details":{"reason":"AGENT_TASK_UNAVAILABLE"}}`,
		`{"id":"resp_3","status":"incomplete","incomplete_details":{"reason":"agent_task_unavailable"},"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}`,
	}
	for _, raw := range trueCases {
		require.True(t, isResponsesAgentTaskUnavailableIncompleteJSON(gjson.Parse(raw)), raw)
	}

	falseCases := []string{
		`{"id":"resp_4","status":"incomplete","incomplete_details":{"reason":"agent_task_unavailable"},"usage":{"input_tokens":100,"output_tokens":0}}`,
		`{"id":"resp_5","status":"incomplete","incomplete_details":{"reason":"agent_task_unavailable"},"usage":{"input_tokens":0,"output_tokens":38}}`,
		`{"id":"resp_6","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":null}`,
		`{"id":"resp_7","status":"incomplete","incomplete_details":{"reason":"content_filter"},"usage":null}`,
		`{"id":"resp_8","status":"completed","incomplete_details":{"reason":"agent_task_unavailable"},"usage":null}`,
	}
	for _, raw := range falseCases {
		require.False(t, isResponsesAgentTaskUnavailableIncompleteJSON(gjson.Parse(raw)), raw)
	}
}

func newAgentTaskUnavailableTestSSE(reason string) string {
	return strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_siwc_1","status":"in_progress"}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"input[324]: 智能体任务正文缺失，本轮未执行。请提供原始任务文本。"}`,
		``,
		`event: response.incomplete`,
		`data: {"type":"response.incomplete","response":{"id":"resp_siwc_1","status":"incomplete","incomplete_details":{"reason":"` + reason + `"},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"input[324]: 智能体任务正文缺失，本轮未执行。请提供原始任务文本。"}]}],"usage":null}}`,
		``,
	}, "\n")
}

func newAgentTaskUnavailableTestService() (*OpenAIGatewayService, *stubSIWCRedisGatewayCache, *Account) {
	redisCache := newStubSIWCRedisGatewayCache(nil)
	settingRepo := &openAIAdvancedSchedulerSettingRepoStub{
		values: map[string]string{
			SettingKeyOpenAICapabilityAutoDetectEnabled: "true",
		},
	}
	svc := &OpenAIGatewayService{
		cache:          redisCache,
		settingService: &SettingService{settingRepo: settingRepo},
	}
	acc := &Account{
		ID:       34966,
		Name:     "siwc-relay",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
	}
	return svc, redisCache, acc
}

func TestOpenAIStreaming_AgentTaskUnavailableWaivesBillingAndRecordsSIWC(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("normal_stream_agent_task_unavailable_is_non_billable_and_evicts_sticky", func(t *testing.T) {
		svc, redisCache, acc := newAgentTaskUnavailableTestService()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(newAgentTaskUnavailableTestSSE("agent_task_unavailable"))),
		}
		res, err := svc.handleStreamingResponseWithReasoning(context.Background(), resp, c, acc, time.Now(), "gpt-6.3-astra", "gpt-6.3-astra", "")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.True(t, res.evictStickySession)
		require.Equal(t, 0, res.usage.InputTokens)
		require.Equal(t, 0, res.usage.OutputTokens)

		mask, ok := svc.getOpenAISIWCCapabilityCache().get(acc.ID, time.Now())
		require.True(t, ok)
		require.NotZero(t, mask&OpenAISIWCCapabilityUnsupportedInput)

		redisMask, redisOK, _ := redisCache.GetOpenAISIWCUnsupportedCapabilities(context.Background(), acc.ID)
		require.True(t, redisOK)
		require.NotZero(t, OpenAISIWCCapabilityMask(redisMask)&OpenAISIWCCapabilityUnsupportedInput)
	})

	t.Run("passthrough_stream_agent_task_unavailable_is_non_billable_and_evicts_sticky", func(t *testing.T) {
		svc, _, acc := newAgentTaskUnavailableTestService()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(newAgentTaskUnavailableTestSSE("agent_task_unavailable"))),
		}
		res, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, acc, time.Now(), "gpt-6.3-astra", "gpt-6.3-astra")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.True(t, res.evictStickySession)
		require.Equal(t, 0, res.usage.InputTokens)
		require.Equal(t, 0, res.usage.OutputTokens)

		mask, ok := svc.getOpenAISIWCCapabilityCache().get(acc.ID, time.Now())
		require.True(t, ok)
		require.NotZero(t, mask&OpenAISIWCCapabilityUnsupportedInput)
	})

	t.Run("normal_stream_max_output_tokens_still_recovers_delivered_output", func(t *testing.T) {
		svc, _, acc := newAgentTaskUnavailableTestService()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(newAgentTaskUnavailableTestSSE("max_output_tokens"))),
		}
		res, err := svc.handleStreamingResponseWithReasoning(context.Background(), resp, c, acc, time.Now(), "gpt-6.3-astra", "gpt-6.3-astra", "")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.nonBillableUpstreamError)
		require.False(t, res.evictStickySession)
		require.Greater(t, res.usage.OutputTokens, 0)
	})
}

func TestOpenAINonStreaming_AgentTaskUnavailableWaivesBillingAndRecordsSIWC(t *testing.T) {
	gin.SetMode(gin.TestMode)
	payload := `{"id":"resp_siwc_ns","status":"incomplete","incomplete_details":{"reason":"agent_task_unavailable"},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"input[324]: 智能体任务正文缺失，本轮未执行。请提供原始任务文本。"}]}],"usage":null}`

	t.Run("normal_json_null_usage_fails_over_and_records_siwc", func(t *testing.T) {
		svc, _, acc := newAgentTaskUnavailableTestService()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(payload)),
		}
		res, err := svc.handleNonStreamingResponse(context.Background(), resp, c, acc, "gpt-6.3-astra", "gpt-6.3-astra")
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.False(t, failoverErr.RetryableOnSameAccount)
		mask, ok := svc.getOpenAISIWCCapabilityCache().get(acc.ID, time.Now())
		require.True(t, ok)
		require.NotZero(t, mask&OpenAISIWCCapabilityUnsupportedInput)
	})

	t.Run("normal_json_zero_usage_waives_billing_and_evicts_sticky", func(t *testing.T) {
		svc, _, acc := newAgentTaskUnavailableTestService()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		zeroUsagePayload := strings.Replace(payload, `"usage":null`, `"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}`, 1)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(zeroUsagePayload)),
		}
		res, err := svc.handleNonStreamingResponse(context.Background(), resp, c, acc, "gpt-6.3-astra", "gpt-6.3-astra")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.True(t, res.evictStickySession)
		require.Equal(t, 0, res.usage.OutputTokens)
	})

	t.Run("passthrough_json", func(t *testing.T) {
		svc, _, acc := newAgentTaskUnavailableTestService()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(payload)),
		}
		res, err := svc.handleNonStreamingResponsePassthrough(context.Background(), resp, c, acc, "gpt-6.3-astra", "gpt-6.3-astra")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.True(t, res.evictStickySession)
		require.Equal(t, 0, res.usage.OutputTokens)
	})

	t.Run("sse_to_json", func(t *testing.T) {
		svc, _, acc := newAgentTaskUnavailableTestService()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		}
		res, err := svc.handleOpenAISSEToJSONCommon(resp, c, acc, []byte(newAgentTaskUnavailableTestSSE("agent_task_unavailable")), "gpt-6.3-astra", "gpt-6.3-astra", false)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.True(t, res.evictStickySession)
		require.Equal(t, 0, res.usage.OutputTokens)
	})
}
