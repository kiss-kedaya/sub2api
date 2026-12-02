package service

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// 当数组末尾不是用户消息时（典型场景：Agent 工具循环结束于 tool/assistant），
// 应直接跳过审计——不再回溯查找历史中的某条用户消息。

func TestExtractContentModerationInput_AnthropicAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"调用一下天气工具"},
			{"role":"assistant","content":[{"type":"tool_use","id":"tool_1","name":"weather","input":{}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool_1","content":"晴 25 度"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_AnthropicFirstTurnExtractsUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "Q1", input.Text)
}

func TestExtractContentModerationInput_AnthropicMultiTurnExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"},
			{"role":"assistant","content":"A1"},
			{"role":"user","content":"Q2"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_AnthropicStreamResendExtractsResend(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"原问题"},
			{"role":"assistant","content":"部分回答……"},
			{"role":"user","content":"重发"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)

	require.Equal(t, "重发", input.Text)
}

func TestExtractContentModerationInput_OpenAIChatAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"system","content":"sys"},
			{"role":"user","content":"列出我的订单"},
			{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"orders","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"call_1","content":"[]"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIChat, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_OpenAIChatMultiTurnExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1"},
			{"role":"assistant","content":"A1"},
			{"role":"user","content":"Q2"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIChat, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_GeminiAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"contents": [
			{"role":"user","parts":[{"text":"查询天气"}]},
			{"role":"model","parts":[{"functionCall":{"name":"weather","args":{}}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"weather","response":{"temp":25}}}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolGemini, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_GeminiFirstTurnExtractsUser(t *testing.T) {
	body := []byte(`{
		"contents": [
			{"role":"user","parts":[{"text":"你好"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolGemini, body)

	require.Equal(t, "你好", input.Text)
}

func TestExtractContentModerationInput_GeminiMultiTurnExtractsLatestUser(t *testing.T) {
	body := []byte(`{
		"contents": [
			{"role":"user","parts":[{"text":"Q1"}]},
			{"role":"model","parts":[{"text":"A1"}]},
			{"role":"user","parts":[{"text":"Q2"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolGemini, body)

	require.Equal(t, "Q2", input.Text)
}

func TestExtractContentModerationInput_ResponsesAgentToolLoopSkipsAudit(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"运行测试"}]},
			{"type":"function_call","call_id":"call_1","name":"run_tests","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":"all passed"}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

func TestExtractContentModerationInput_ResponsesLastUserMessageExtracted(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"first"}]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"latest"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)

	require.Equal(t, "latest", input.Text)
}

func TestExtractContentModerationInput_ResponsesLastIsAssistantSkipped(t *testing.T) {
	body := []byte(`{
		"input":[
			{"type":"message","role":"user","content":[{"type":"input_text","text":"q1"}]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"a1"}]}
		]
	}`)

	input := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)

	require.Empty(t, input.Text)
	require.Empty(t, input.Images)
}

// Anthropic URL image sources are forwarded upstream unchanged (including to the
// OpenAI Responses bridge), so moderation must collect them like base64 images.
func TestExtractContentModerationInput_AnthropicURLImageSources(t *testing.T) {
	for _, tc := range []struct {
		name  string
		url   string
		image string
	}{
		{name: "https", url: "https://example.com/a.png", image: "https://example.com/a.png"},
		{name: "http", url: "http://example.com/b.png", image: "http://example.com/b.png"},
		{name: "data_uri", url: "data:image/png;base64,QUJDRA==", image: "data:image/png;base64,QUJDRA=="},
		{name: "unsupported_scheme", url: "file:///etc/passwd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image","source":{"type":"url","url":"` + tc.url + `"}}]}]}`)
			input := ExtractContentModerationInput(ContentModerationProtocolAnthropicMessages, body)
			require.Equal(t, "describe", input.Text)
			if tc.image == "" {
				require.Empty(t, input.Images)
				return
			}
			require.Equal(t, []string{tc.image}, input.Images)
		})
	}
}

func TestExtractContentModerationLastUserTurn_OpenAIChatKeepsOnlyLatest(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role":"user","content":"Q1 完整第一轮"},
			{"role":"assistant","content":"A1"},
			{"role":"user","content":"Q2 完整第二轮"}
		]
	}`)
	require.Equal(t, "Q2 完整第二轮", ExtractContentModerationInput(ContentModerationProtocolOpenAIChat, body).Text)
	// The log shows the turn that triggered the block, not every earlier turn.
	require.Equal(t, "Q2 完整第二轮", ExtractContentModerationLastUserTurn(ContentModerationProtocolOpenAIChat, body))
}

// referenceExtractContentModerationInput mirrors the legacy gjson.ValidBytes +
// gjson.GetBytes implementation to prove 100% parity across all protocols.
func referenceExtractContentModerationInput(protocol string, body []byte, filterReminders bool) ContentModerationInput {
	collector := moderationTextCollector{filterReminders: filterReminders}
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return ContentModerationInput{}
	}
	var parts []string
	var images []string
	switch protocol {
	case ContentModerationProtocolAnthropicMessages:
		collector.collectLastAnthropicUserMessage(gjson.GetBytes(body, "messages"), &parts, &images)
	case ContentModerationProtocolOpenAIChat:
		collector.collectLastRoleMessage(gjson.GetBytes(body, "messages"), "user", &parts, &images)
	case ContentModerationProtocolOpenAIResponses:
		collector.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
	case ContentModerationProtocolGemini:
		collector.collectLastGeminiContent(gjson.GetBytes(body, "contents"), &parts, &images)
	case ContentModerationProtocolOpenAIImages:
		collector.addModerationText(&parts, gjson.GetBytes(body, "prompt").String())
		collector.collectContentValue(gjson.GetBytes(body, "images"), &parts, &images)
	case ContentModerationProtocolTypeSafeSystemOne:
		moderationTextCollector{}.collectSystemOneInput(body, &parts)
	default:
		collector.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
		collector.collectLastRoleMessage(gjson.GetBytes(body, "messages"), "user", &parts, &images)
		collector.collectLastGeminiContent(gjson.GetBytes(body, "contents"), &parts, &images)
	}
	out := ContentModerationInput{
		Text:   normalizeContentModerationText(strings.Join(parts, "\n")),
		Images: normalizeModerationImages(images),
	}
	if filterReminders {
		out.Normalize()
	}
	return out
}

func referenceExtractContentModerationLastUserTurn(protocol string, body []byte) string {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return ""
	}
	collector := moderationTextCollector{filterReminders: true}
	var parts []string
	var images []string
	if protocol == ContentModerationProtocolOpenAIResponses {
		collector.collectLastResponsesUserTurnForDisplay(gjson.GetBytes(body, "input"), &parts, &images)
		if text := strings.TrimSpace(strings.Join(parts, "\n\n")); text != "" {
			return text
		}
		if len(images) > 0 {
			return "[" + strings.Join(images, ", ") + "]"
		}
		collector.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
		if text := strings.TrimSpace(strings.Join(parts, "\n\n")); text != "" {
			return text
		}
		if len(images) > 0 {
			return "[" + strings.Join(images, ", ") + "]"
		}
	}
	switch protocol {
	case ContentModerationProtocolAnthropicMessages:
		collector.collectLastAnthropicUserMessage(gjson.GetBytes(body, "messages"), &parts, &images)
	case ContentModerationProtocolOpenAIChat:
		collector.collectLastRoleMessage(gjson.GetBytes(body, "messages"), "user", &parts, &images)
	case ContentModerationProtocolOpenAIResponses:
		collector.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
	case ContentModerationProtocolGemini:
		collector.collectLastGeminiContent(gjson.GetBytes(body, "contents"), &parts, &images)
	case ContentModerationProtocolOpenAIImages:
		collector.addModerationText(&parts, gjson.GetBytes(body, "prompt").String())
	default:
		collector.collectLastResponsesInput(gjson.GetBytes(body, "input"), &parts, &images)
		collector.collectLastRoleMessage(gjson.GetBytes(body, "messages"), "user", &parts, &images)
		collector.collectLastGeminiContent(gjson.GetBytes(body, "contents"), &parts, &images)
	}
	text := strings.TrimSpace(strings.Join(parts, "\n\n"))
	if text == "" && len(images) > 0 {
		return "[" + strings.Join(images, ", ") + "]"
	}
	return text
}

func TestExtractContentModeration_ParityWithReferenceGJSON(t *testing.T) {
	// Build >128-element arrays to test stack-span overflow handling too.
	manyTrailingSys := make([]map[string]any, 0, 145)
	manyTrailingSys = append(manyTrailingSys, map[string]any{"role": "user", "content": "deep anthropic user"})
	for i := 0; i < 140; i++ {
		manyTrailingSys = append(manyTrailingSys, map[string]any{"role": "system", "content": "sys-" + strconv.Itoa(i)})
	}
	manyTrailingSysJSON, err := json.Marshal(map[string]any{"messages": manyTrailingSys})
	require.NoError(t, err)

	manyTrailingTools := make([]map[string]any, 0, 145)
	manyTrailingTools = append(manyTrailingTools, map[string]any{
		"type":    "message",
		"role":    "user",
		"content": []any{map[string]any{"type": "input_text", "text": "deep responses user"}},
	})
	for i := 0; i < 140; i++ {
		manyTrailingTools = append(manyTrailingTools, map[string]any{
			"type":    "function_call_output",
			"call_id": "call_" + strconv.Itoa(i),
			"output":  "ok",
		})
	}
	manyTrailingToolsJSON, err := json.Marshal(map[string]any{"input": manyTrailingTools})
	require.NoError(t, err)

	corpus := []struct {
		name string
		body []byte
	}{
		{"empty", nil},
		{"malformed", []byte(`{"messages":[{"role":"user","content":"cut`)},
		{"non_object_array", []byte(`[1,2,3]`)},
		{"non_object_string", []byte(`"hello"`)},
		{"bom_valid", append(append([]byte(nil), utf8BOM...), []byte(`{"messages":[{"role":"user","content":"bom"}]}`)...)},
		{"escaped_top_key_messages", []byte(`{"\u006dessages":[{"role":"user","content":"escaped top"}]}`)},
		{"escaped_top_key_input", []byte(`{"\u0069nput":[{"type":"message","role":"user","content":[{"type":"input_text","text":"escaped input"}]}]}`)},
		{"escaped_nested_role", []byte(`{"input":[{"\u0072ole":"user","type":"message","content":[{"type":"input_text","text":"escaped nested role"}]}]}`)},
		{"duplicate_top_keys_first_wins", []byte(`{"messages":[{"role":"user","content":"first"}],"messages":[{"role":"user","content":"second"}]}`)},
		{"anthropic_trailing_system_and_reminder", []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>skip me</system-reminder>"},{"type":"text","text":"real user text"}]},{"role":"system","content":"trailing sys"}]}`)},
		{"anthropic_140_trailing_system", manyTrailingSysJSON},
		{"responses_string_input", []byte(`{"input":"plain responses string"}`)},
		{"responses_object_input", []byte(`{"input":{"role":"user","content":"single object input"}}`)},
		{"responses_dual_content_and_text", []byte(`{"input":[{"role":"user","content":"c1","text":"t1"}]}`)},
		{"responses_only_tool_and_reminder_fallback", []byte(`{"input":[{"role":"user","content":"<system-reminder>rem</system-reminder>"},{"type":"function_call_output","output":"out","text":"strict last text"}]}`)},
		{"responses_140_trailing_tools", manyTrailingToolsJSON},
		{"responses_image_only_user", []byte(`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/a.png"}]},{"type":"reasoning","summary":[{"type":"summary_text","text":"sum"}]}]}`)},
		{"chat_image_only_user", []byte(`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/b.png"}}]}]}`)},
		{"gemini_inline_and_file_data", []byte(`{"contents":[{"role":"user","parts":[{"text":"describe"},{"inline_data":{"mime_type":"image/png","data":"QUJD"}},{"fileData":{"fileUri":"https://example.com/c.png"}}]}]}`)},
		{"openai_images_prompt_and_images", []byte(`{"prompt":"draw a duck","images":["https://example.com/d.png"]}`)},
		{"typesafe_system_one", []byte(`{"model":"sys1","questions":{"q1":{"type":"boolean","instructions":"check","extra":"val"}},"state":{"k":"v"},"ext":"hello"}`)},
		{"default_multi_fields", []byte(`{"input":"in text","messages":[{"role":"user","content":"msg text"}],"contents":[{"role":"user","parts":[{"text":"gem text"}]}]}`)},
		{"null_and_empty_arrays", []byte(`{"messages":null,"input":[],"contents":{}}`)},
	}

	protocols := []string{
		ContentModerationProtocolAnthropicMessages,
		ContentModerationProtocolOpenAIChat,
		ContentModerationProtocolOpenAIResponses,
		ContentModerationProtocolGemini,
		ContentModerationProtocolOpenAIImages,
		ContentModerationProtocolTypeSafeSystemOne,
		"",
	}

	for _, tc := range corpus {
		for _, proto := range protocols {
			t.Run(tc.name+"/"+proto, func(t *testing.T) {
				require.Equal(t,
					referenceExtractContentModerationInput(proto, tc.body, true),
					ExtractContentModerationInput(proto, tc.body),
					"ExtractContentModerationInput mismatch",
				)
				require.Equal(t,
					referenceExtractContentModerationInput(proto, tc.body, false).Text,
					extractContentModerationKeywordText(proto, tc.body),
					"extractContentModerationKeywordText mismatch",
				)
				require.Equal(t,
					referenceExtractContentModerationLastUserTurn(proto, tc.body),
					ExtractContentModerationLastUserTurn(proto, tc.body),
					"ExtractContentModerationLastUserTurn mismatch",
				)
			})
		}
	}
}

func TestExtractContentModeration_DetachesStringsFromRequestBody(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","input":[{"role":"user","content":[{"type":"input_text","text":"` + strings.Repeat("A", 32<<10) + `"}]},{"role":"user","content":[{"type":"input_text","text":"unique_latest_turn_text"},{"type":"input_image","image_url":"https://example.com/img.png"}]}]}`)
	bodyStart := uintptr(unsafe.Pointer(unsafe.SliceData(body)))
	bodyEnd := bodyStart + uintptr(len(body))
	assertDetached := func(s string) {
		if s == "" {
			return
		}
		ptr := uintptr(unsafe.Pointer(unsafe.StringData(s)))
		require.False(t, ptr >= bodyStart && ptr < bodyEnd, "returned string must not pin request body backing array")
	}

	in := ExtractContentModerationInput(ContentModerationProtocolOpenAIResponses, body)
	assertDetached(in.Text)
	for _, img := range in.Images {
		assertDetached(img)
	}
	assertDetached(ExtractContentModerationLastUserTurn(ContentModerationProtocolOpenAIResponses, body))
}

func BenchmarkExtractContentModerationLastUserTurn_300KB(b *testing.B) {
	items := make([]map[string]any, 0, 120)
	for i := 0; i < 115; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		items = append(items, map[string]any{
			"type":    "message",
			"role":    role,
			"content": []any{map[string]any{"type": "input_text", "text": strings.Repeat("historical turn content "+strconv.Itoa(i)+" ", 85)}},
		})
	}
	items = append(items,
		map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "Latest user question to audit."}}},
		map[string]any{"type": "function_call", "call_id": "call_1", "name": "shell", "arguments": "{}"},
		map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "ok"},
		map[string]any{"type": "reasoning", "summary": []any{map[string]any{"type": "summary_text", "text": "summary"}}},
	)
	body, err := json.Marshal(map[string]any{
		"model": "gpt-5.4",
		"tools": []any{map[string]any{"type": "function", "name": "shell", "description": strings.Repeat("schema ", 2000)}},
		"input": items,
	})
	require.NoError(b, err)

	b.Run("reference_gjson", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if got := referenceExtractContentModerationLastUserTurn(ContentModerationProtocolOpenAIResponses, body); got == "" {
				b.Fatal("empty")
			}
		}
	})
	b.Run("optimized_zero_copy", func(b *testing.B) {
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if got := ExtractContentModerationLastUserTurn(ContentModerationProtocolOpenAIResponses, body); got == "" {
				b.Fatal("empty")
			}
		}
	})
}
