package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	passthroughTermReasoningItem = `{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"opaque"}`
	passthroughTermMessageItem   = `{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"hello","annotations":[]}],"vendor":{"kept":true}}`
)

func passthroughTermItemDone(index, item string) string {
	return `{"type":"response.output_item.done","output_index":` + index + `,"item":` + item + `}`
}

func passthroughTermEvent(eventType, output string) string {
	return `{"type":"` + eventType + `","response":{"id":"resp_1","status":"completed",` + output + `"usage":{"input_tokens":10,"output_tokens":1}}}`
}

func passthroughTermStream(events ...string) string {
	return "data: " + strings.Join(events, "\n\ndata: ") + "\n\n"
}

func runPassthroughTerminalOutputTestWithService(
	t *testing.T,
	svc *OpenAIGatewayService,
	upstream string,
	account *Account,
	headers http.Header,
	originalModel, mappedModel string,
	setup func(*gin.Context),
) (string, *openaiStreamingResultPassthrough, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	if setup != nil {
		setup(c)
	}
	if headers == nil {
		headers = http.Header{"Content-Type": []string{"text/event-stream"}}
	} else if headers.Get("Content-Type") == "" {
		headers = headers.Clone()
		headers.Set("Content-Type", "text/event-stream")
	}
	if account == nil {
		account = &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	}
	if svc == nil {
		svc = &OpenAIGatewayService{}
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     headers,
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}
	result, err := svc.handleStreamingResponsePassthrough(
		context.Background(), resp, c, account, time.Now(), originalModel, mappedModel,
	)
	return recorder.Body.String(), result, err
}

func runPassthroughTerminalOutputTest(
	t *testing.T,
	upstream string,
	account *Account,
	headers http.Header,
	originalModel, mappedModel string,
	setup func(*gin.Context),
) (string, *openaiStreamingResultPassthrough, error) {
	t.Helper()
	return runPassthroughTerminalOutputTestWithService(t, nil, upstream, account, headers, originalModel, mappedModel, setup)
}

func collectPassthroughSSEDataPayloads(t *testing.T, body string) []string {
	t.Helper()
	var payloads []string
	for _, rawLine := range strings.Split(body, "\n") {
		if strings.HasPrefix(rawLine, "data: ") {
			payloads = append(payloads, strings.TrimPrefix(rawLine, "data: "))
		}
	}
	return payloads
}

func TestOpenAIStreamingPassthroughFillsTerminalOutput(t *testing.T) {
	reasoning := passthroughTermItemDone("0", passthroughTermReasoningItem)
	message := passthroughTermItemDone("1", passthroughTermMessageItem)
	both := `"output":[` + passthroughTermReasoningItem + "," + passthroughTermMessageItem + `],`
	empty := passthroughTermEvent("response.completed", `"output":[],`)
	filled := passthroughTermEvent("response.completed", both)

	for _, tt := range []struct {
		name     string
		upstream string
		want     string
	}{
		{"response.completed", passthroughTermStream(reasoning, message, empty), passthroughTermStream(reasoning, message, filled)},
		{
			"response.done",
			passthroughTermStream(reasoning, message, passthroughTermEvent("response.done", `"output":[],`)),
			passthroughTermStream(reasoning, message, passthroughTermEvent("response.done", both)),
		},
		{
			"response.incomplete",
			passthroughTermStream(message, `{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}}`),
			passthroughTermStream(message, `{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[`+passthroughTermMessageItem+`]}}`),
		},
		{
			"items_out_of_order_with_gap",
			passthroughTermStream(passthroughTermItemDone("4", passthroughTermMessageItem), reasoning, empty),
			passthroughTermStream(passthroughTermItemDone("4", passthroughTermMessageItem), reasoning, filled),
		},
		{
			"item_reported_twice",
			passthroughTermStream(reasoning, message, message, empty),
			passthroughTermStream(reasoning, message, message, filled),
		},
		{
			"two_events_on_one_line",
			passthroughTermStream(reasoning, message+empty),
			passthroughTermStream(reasoning, message) + "event: response.completed\n" + passthroughTermStream(filled) + "\n",
		},
		{
			"response.cancelled",
			passthroughTermStream(reasoning, message, passthroughTermEvent("response.cancelled", `"output":[],`)),
			passthroughTermStream(reasoning, message, passthroughTermEvent("response.cancelled", both)),
		},
		{
			"escaped_output_key",
			passthroughTermStream(message, `{"type":"response.completed","response":{"id":"resp_1","status":"completed","\u006futput":[],"usage":{"input_tokens":10,"output_tokens":1}}}`),
			passthroughTermStream(message, `{"type":"response.completed","response":{"id":"resp_1","status":"completed","\u006futput":[`+passthroughTermMessageItem+`],"usage":{"input_tokens":10,"output_tokens":1}}}`),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body, result, err := runPassthroughTerminalOutputTest(t, tt.upstream, nil, nil, "gpt-5.4", "gpt-5.4", nil)
			require.NoError(t, err)
			require.Equal(t, tt.want, body)
			require.Equal(t, "resp_1", result.responseID)
		})
	}
}

func TestOpenAIStreamingPassthroughLeavesTerminalAlone(t *testing.T) {
	reasoning := passthroughTermItemDone("0", passthroughTermReasoningItem)
	message := passthroughTermItemDone("1", passthroughTermMessageItem)
	secondReasoning := passthroughTermItemDone("1", `{"id":"rs_2","type":"reasoning","summary":[]}`)
	unfinished := `{"type":"response.output_item.added","output_index":2,"item":{"id":"msg_1","type":"message","status":"in_progress","role":"assistant","content":[]}}`
	delta := `{"type":"response.output_text.delta","output_index":2,"content_index":0,"item_id":"msg_1","delta":"hel"}`
	onlyMessage := `"output":[` + passthroughTermMessageItem + `],`

	for _, tt := range []struct {
		name     string
		upstream string
	}{
		{"already_complete", passthroughTermStream(message, passthroughTermEvent("response.completed", `"output": [ {"type":"message", "id":"msg_upstream", "vendor":"<kept>"} ],`))},
		{"fewer_items_than_completed", passthroughTermStream(reasoning, secondReasoning, unfinished, passthroughTermEvent("response.completed", onlyMessage))},
		{"null_output", passthroughTermStream(message, passthroughTermEvent("response.completed", `"output":null,"output_text":"",`))},
		{"missing_output", passthroughTermStream(message, passthroughTermEvent("response.completed", ""))},
		{"content_filter_incomplete_never_reinjected", passthroughTermStream(message, `{"type":"response.incomplete","response":{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}}`)},
		{"top_level_output", passthroughTermStream(reasoning, `{"type":"response.completed","response":{"id":"resp_1","status":"completed"},"output":[`+passthroughTermReasoningItem+","+passthroughTermMessageItem+`]}`)},
		{"type_only_on_event_line", "event: response.output_item.done\n" + passthroughTermStream(`{"output_index":0,"item":`+passthroughTermMessageItem+`}`) + "event: response.completed\n" + passthroughTermStream(`{"response":{"id":"resp_1","output":[]}}`)},
		{"no_completed_item", passthroughTermStream(delta, passthroughTermEvent("response.completed", `"output":[],`))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body, _, err := runPassthroughTerminalOutputTest(t, tt.upstream, nil, nil, "gpt-5.4", "gpt-5.4", nil)
			require.NoError(t, err)
			require.Equal(t, tt.upstream, body)
		})
	}

	t.Run("response.failed_not_filled", func(t *testing.T) {
		upstream := passthroughTermStream(message, `{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_error","message":"boom"},"output":[]}}`)
		body, _, err := runPassthroughTerminalOutputTest(t, upstream, nil, nil, "gpt-5.4", "gpt-5.4", nil)
		require.Error(t, err)
		require.Equal(t, passthroughTermStream(message, `{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_error","message":"boom"}}}`), body)
	})

	t.Run("silent_empty_completed_without_items_still_triggers_failover", func(t *testing.T) {
		upstream := passthroughTermStream(`{"type":"response.completed","response":{"id":"resp_empty","status":"completed","output":[]}}`)
		_, _, err := runPassthroughTerminalOutputTest(t, upstream, nil, nil, "gpt-5.4", "gpt-5.4", nil)
		require.Error(t, err)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
	})

	t.Run("empty_output_text_item_before_empty_completed_still_triggers_failover", func(t *testing.T) {
		emptyTextMsg := `{"id":"msg_empty","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":""}]}`
		whitespaceMsg := `{"id":"msg_ws","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"   \n"}]}`
		emptyReasoning := `{"id":"rs_empty","type":"reasoning","summary":[]}`
		for _, tc := range []struct {
			name string
			item string
		}{
			{"empty_text", emptyTextMsg},
			{"whitespace_text", whitespaceMsg},
			{"empty_reasoning", emptyReasoning},
		} {
			t.Run(tc.name, func(t *testing.T) {
				upstream := passthroughTermStream(
					passthroughTermItemDone("0", tc.item),
					`{"type":"response.completed","response":{"id":"resp_empty","status":"completed","output":[]}}`,
				)
				_, _, err := runPassthroughTerminalOutputTest(t, upstream, nil, nil, "gpt-5.4", "gpt-5.4", nil)
				require.Error(t, err)
				var failoverErr *UpstreamFailoverError
				require.ErrorAs(t, err, &failoverErr)
			})
		}
	})

	t.Run("non_empty_item_before_no_usage_completed_still_fills_without_failover", func(t *testing.T) {
		upstream := passthroughTermStream(
			passthroughTermItemDone("0", passthroughTermMessageItem),
			`{"type":"response.completed","response":{"id":"resp_no_usage","status":"completed","output":[]}}`,
		)
		body, _, err := runPassthroughTerminalOutputTest(t, upstream, nil, nil, "gpt-5.4", "gpt-5.4", nil)
		require.NoError(t, err)
		events := collectPassthroughSSEDataPayloads(t, body)
		require.Len(t, events, 2)
		require.JSONEq(t, `[`+passthroughTermMessageItem+`]`, gjson.Get(events[1], "response.output").Raw)
	})
}

func TestOpenAIStreamingPassthroughFillsTerminalOutputAfterRestoringAndCacheHeaders(t *testing.T) {
	empty := passthroughTermEvent("response.completed", `"model":"upstream-model","output":[],`)

	for _, tt := range []struct {
		name string
		item string
		want string
		in   func(*gin.Context)
	}{
		{
			"tool_name",
			`{"id":"fc_1","type":"function_call","call_id":"call_1","name":"python__sub2api","arguments":"{}"}`,
			`{"id":"fc_1","type":"function_call","call_id":"call_1","name":"python","arguments":"{}"}`,
			func(c *gin.Context) {
				mergeCodexToolNameReverse(c, map[string]string{"python__sub2api": "python"})
			},
		},
		{
			"namespace",
			`{"id":"fc_1","type":"function_call","call_id":"call_1","name":"collaboration__spawn_agent","arguments":"{}"}`,
			`{"id":"fc_1","type":"function_call","call_id":"call_1","name":"spawn_agent","namespace":"collaboration","arguments":"{}"}`,
			func(c *gin.Context) {
				setOpenAIResponsesNamespaceNames(c, map[string]apicompat.ResponsesNamespaceName{
					"collaboration__spawn_agent": {Namespace: "collaboration", Name: "spawn_agent"},
				})
			},
		},
		{
			"repeated_arguments",
			`{"id":"fc_1","type":"function_call","call_id":"call_1","name":"run","arguments":"{\"a\":1}{\"a\":1}"}`,
			`{"id":"fc_1","type":"function_call","call_id":"call_1","name":"run","arguments":"{\"a\":1}"}`,
			nil,
		},
		{
			"image_status",
			`{"id":"ig_1","type":"image_generation_call","status":"generating","result":"aGVsbG8="}`,
			`{"id":"ig_1","type":"image_generation_call","status":"completed","result":"aGVsbG8="}`,
			nil,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			headers := http.Header{
				"Content-Type":                    []string{"text/event-stream"},
				"Msh-Usage-Cache-Write-Tokens-5m": []string{"120"},
			}
			body, result, err := runPassthroughTerminalOutputTest(
				t,
				passthroughTermStream(passthroughTermItemDone("0", tt.item), empty),
				nil,
				headers,
				"client-model",
				"upstream-model",
				tt.in,
			)
			require.NoError(t, err)
			events := collectPassthroughSSEDataPayloads(t, body)
			require.Len(t, events, 2)
			require.JSONEq(t, passthroughTermItemDone("0", tt.want), events[0])
			require.Equal(t, "client-model", gjson.Get(events[1], "response.model").String())
			require.JSONEq(t, `[`+tt.want+`]`, gjson.Get(events[1], "response.output").Raw)
			require.Equal(t, int64(120), gjson.Get(events[1], "response.usage.cache_creation.ephemeral_5m_input_tokens").Int())
			require.Equal(t, 10, result.usage.InputTokens)
			require.Equal(t, strings.Count(tt.want, "image_generation_call"), result.imageCount)
		})
	}
}

func TestOpenAIStreamingPassthroughFillsTerminalOutputWithDeepSeekRewrite(t *testing.T) {
	dsAccount := &Account{
		ID:       9,
		Platform: PlatformDeepseek,
		Type:     AccountTypeAPIKey,
	}
	itemWithThink := `{"id":"msg_ds_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"<think>plan</think>final answer","annotations":[]}]}`
	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				DeepSeekResponseCompatEnabled: true,
			},
		},
	}

	for _, terminalType := range []string{"response.completed", "response.cancelled", "response.canceled"} {
		t.Run(terminalType, func(t *testing.T) {
			upstream := passthroughTermStream(
				passthroughTermItemDone("0", itemWithThink),
				passthroughTermEvent(terminalType, `"output":[],`),
			)
			body, result, err := runPassthroughTerminalOutputTestWithService(t, svc, upstream, dsAccount, nil, "deepseek-chat", "deepseek-chat", nil)
			require.NoError(t, err)
			require.Equal(t, 10, result.usage.InputTokens)

			events := collectPassthroughSSEDataPayloads(t, body)
			require.NotEmpty(t, events)
			last := events[len(events)-1]
			require.Equal(t, terminalType, gjson.Get(last, "type").String())
			require.NotContains(t, last, "<think>")
			output := gjson.Get(last, "response.output")
			require.True(t, output.IsArray())
			require.GreaterOrEqual(t, len(output.Array()), 2, "expected prepended reasoning + rewritten message: %s", output.Raw)
			require.Equal(t, "reasoning", gjson.Get(last, "response.output.0.type").String())
			require.Equal(t, "plan", gjson.Get(last, "response.output.0.summary.0.text").String())
			require.Equal(t, "message", gjson.Get(last, "response.output.1.type").String())
			require.Equal(t, "final answer", gjson.Get(last, "response.output.1.content.0.text").String())
		})
	}
}
