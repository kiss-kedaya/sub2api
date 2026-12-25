package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStripDeepSeekUnsupportedImageInputsChatPreservesTextAndUnknownFields(t *testing.T) {
	body := []byte(`{"model":"deepseek-chat","messages":[{"role":"user","content":[{"type":"text","text":"keep"},{"type":"image_url","image_url":{"url":"data:image/png;base64,hidden"}}],"metadata":{"image":"business-value"}}],"seed":9007199254740993}`)

	filtered, removed, changed, err := StripDeepSeekUnsupportedImageInputs(body, "chat_completions")
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, 1, removed)
	require.NotContains(t, string(filtered), "data:image/png")
	require.Contains(t, string(filtered), "business-value")
	require.Contains(t, string(filtered), "9007199254740993")

	var decoded struct {
		Messages []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(filtered, &decoded))
	require.Len(t, decoded.Messages, 1)
	content := decoded.Messages[0].Content
	require.Len(t, content, 1)
	require.Equal(t, "keep", content[0].Text)
}

func TestStripDeepSeekUnsupportedImageInputsResponsesRemovesTopLevelAndContentImages(t *testing.T) {
	body := []byte(`{"model":"deepseek-v4","input":[{"type":"input_text","text":"keep"},{"type":"input_image","image_url":"https://example.invalid/a.png"},{"type":"message","role":"user","content":[{"type":"input_text","text":"also keep"},{"type":"input_image","image_url":"https://example.invalid/b.png"}]},{"type":"function_call_output","output":[{"type":"input_text","text":"tool text"},{"type":"input_image","image_url":"https://example.invalid/c.png"}]}]}`)

	filtered, removed, changed, err := StripDeepSeekUnsupportedImageInputs(body, "responses")
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, 3, removed)
	require.NotContains(t, string(filtered), "example.invalid")
	require.Contains(t, string(filtered), "also keep")

	var decoded struct {
		Input []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			Output []struct {
				Text string `json:"text"`
			} `json:"output"`
		} `json:"input"`
	}
	require.NoError(t, json.Unmarshal(filtered, &decoded))
	input := decoded.Input
	require.Len(t, input, 3)
	content := input[1].Content
	require.Len(t, content, 1)
	require.Equal(t, "also keep", content[0].Text)
	output := input[2].Output
	require.Len(t, output, 1)
	require.Equal(t, "tool text", output[0].Text)
}

func TestStripDeepSeekUnsupportedImageInputsDoesNotTouchToolArgumentsOrOtherEndpoints(t *testing.T) {
	body := []byte(`{"model":"deepseek-chat","messages":[{"role":"tool","content":"{\"image\":\"keep\"}","tool_calls":[{"function":{"arguments":"{\"image\":\"keep\"}"}}]}]}`)

	filtered, removed, changed, err := StripDeepSeekUnsupportedImageInputs(body, "chat_completions")
	require.NoError(t, err)
	require.False(t, changed)
	require.Zero(t, removed)
	require.Equal(t, string(body), string(filtered))

	filtered, removed, changed, err = StripDeepSeekUnsupportedImageInputs([]byte(`{"input":"plain text"}`), "responses")
	require.NoError(t, err)
	require.False(t, changed)
	require.Zero(t, removed)
	require.JSONEq(t, `{"input":"plain text"}`, string(filtered))
}

func TestStripDeepSeekUnsupportedImageInputsPreservesUnknownResponsesItems(t *testing.T) {
	body := []byte(`{"model":"deepseek-v4","input":[{"type":"custom_item","content":[{"type":"input_image","image_url":"keep-content-image"}],"output":[{"type":"input_image","image_url":"keep-output-image"}],"extra":{"keep":true}}]}`)

	filtered, removed, changed, err := StripDeepSeekUnsupportedImageInputs(body, "responses")
	require.NoError(t, err)
	require.False(t, changed)
	require.Zero(t, removed)
	require.Equal(t, string(body), string(filtered))
}

func TestShouldStripDeepSeekImagesRespectsModelVision(t *testing.T) {
	cases := []struct {
		platform string
		model    string
		want     bool
	}{
		{PlatformDeepseek, "deepseek-flash", false},
		{PlatformDeepseek, "deepseek-flash[1m]", false},
		{PlatformDeepseek, "deepseek-flash[1M]", false},
		{PlatformDeepseek, "deepseek/deepseek-flash[1m]", false},
		{PlatformDeepseek, "deepseek-v4.1-flash", false},
		{PlatformDeepseek, "deepseek-v4.1-flash-1214", false},
		{PlatformDeepseek, "deepseek-v4-flash", false},
		{PlatformDeepseek, "deepseek-v4-flash-vision-exp", false},
		{PlatformDeepseek, "deepseek-ocr", false},
		{PlatformDeepseek, "deepseek/deepseek-ocr", false},
		{PlatformDeepseek, "deepseek-v4-pro", true},
		{PlatformDeepseek, "deepseek-v4-pro[1m]", true},
		{PlatformDeepseek, "deepseek-v4-pro-0813", true},
		{PlatformDeepseek, "deepseek-r1-distill-qwen-32b", true},
		{PlatformDeepseek, "", true},
		{PlatformDeepseek, "unknown-model", true},
		{PlatformDeepseek, "minimax-m4", false},
		{PlatformDeepseek, "MiniMax-M4", false},
		{PlatformDeepseek, "kimi-k3.1-pro", false},
		{PlatformDeepseek, "glm-5.3", false},
		{PlatformDeepseek, "qwen4-max", false},
		{PlatformDeepseek, "qwen3.8-omni-flash", false},
		{PlatformDeepseek, "doubao-seedream-5.5", false},
		{PlatformDeepseek, "claude-opus-5-5", false},
		{PlatformDeepseek, "gpt-5.4", false},
		{PlatformDeepseek, "gemini-3.8-flash", false},
		{PlatformDeepseek, "grok-4.7", false},
		{PlatformDeepseek, "[量]minimax-m4", false},
		{PlatformOpenAI, "deepseek-flash", false},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, ShouldStripDeepSeekImages(tc.platform, tc.model), "%s/%s", tc.platform, tc.model)
	}
	meta, ok := builtinDeepSeekModelMetadata("deepseek-flash[1m]")
	require.True(t, ok, "builtinDeepSeekModelMetadata must normalize trailing [1m]")
	require.Contains(t, meta.InputModalities, "image")
	metaUpper, okUpper := builtinDeepSeekModelMetadata("deepseek/deepseek-flash[1M]")
	require.True(t, okUpper, "builtinDeepSeekModelMetadata must normalize trailing [1M]")
	require.Contains(t, metaUpper.InputModalities, "image")
}

func TestStripDeepSeekUnsupportedImageInputsPreservesPromptCachePrefixBytes(t *testing.T) {
	t.Parallel()

	t.Run("chat_completions_preserves_unsorted_tools_and_earlier_messages", func(t *testing.T) {
		toolsRaw := `[{"type":"function","function":{"name":"read_file","description":"Read a workspace file","parameters":{"type":"object","properties":{"z_path":{"type":"string"},"a_mode":{"type":"string"}},"required":["z_path","a_mode"]}}}]`
		sysMsg := `{"role":"system","content":"Deterministic system prefix"}`
		priorUser := `{"role":"user","content":"Turn 1 text"}`
		priorAssistant := `{"role":"assistant","content":"OK T1."}`
		survivingTextPart := `{"type":"text","text":"Look at this screenshot"}`
		body := []byte(`{"model":"deepseek-v4-pro","tools":` + toolsRaw + `,"messages":[` +
			sysMsg + `,` + priorUser + `,` + priorAssistant + `,` +
			`{"role":"user","content":[` + survivingTextPart + `,{"type":"image_url","image_url":{"url":"data:image/png;base64,AQID"}}]}]}`)

		filtered, removed, changed, err := StripDeepSeekUnsupportedImageInputs(body, "chat_completions")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, 1, removed)

		got := string(filtered)
		require.NotContains(t, got, "data:image/png")
		// Top-level key order, unsorted tools schema, earlier messages, and the
		// surviving text part must all remain byte-for-byte identical so
		// DeepSeek's prefix KV cache is not invalidated on the first image turn.
		expected := `{"model":"deepseek-v4-pro","tools":` + toolsRaw + `,"messages":[` +
			sysMsg + `,` + priorUser + `,` + priorAssistant + `,` +
			`{"role":"user","content":[` + survivingTextPart + `]}]}`
		require.Equal(t, expected, got)
	})

	t.Run("chat_completions_image_only_message_becomes_empty_string_preserving_prefix", func(t *testing.T) {
		toolsRaw := `[{"type":"function","function":{"name":"t1","parameters":{"type":"object","properties":{"z_key":{"type":"string"},"a_key":{"type":"string"}}}}}]`
		body := []byte(`{"model":"deepseek-v4-pro","tools":` + toolsRaw + `,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,AQID"}}]}]}`)

		filtered, removed, changed, err := StripDeepSeekUnsupportedImageInputs(body, "chat_completions")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, 1, removed)
		require.Equal(t, `{"model":"deepseek-v4-pro","tools":`+toolsRaw+`,"messages":[{"role":"user","content":""}]}`, string(filtered))
	})

	t.Run("messages_endpoint_preserves_unsorted_system_and_tools", func(t *testing.T) {
		sysRaw := `[{"type":"text","text":"Static prefix","cache_control":{"type":"ephemeral"}}]`
		toolsRaw := `[{"name":"read_file","description":"Read file","input_schema":{"type":"object","properties":{"z_path":{"type":"string"},"a_mode":{"type":"string"}}}}]`
		body := []byte(`{"model":"deepseek-v4-pro","system":` + sysRaw + `,"tools":` + toolsRaw + `,"messages":[{"role":"user","content":[{"type":"text","text":"hello"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AQID"}}]}]}`)

		filtered, removed, changed, err := StripDeepSeekUnsupportedImageInputs(body, "messages")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, 1, removed)
		require.Equal(t, `{"model":"deepseek-v4-pro","system":`+sysRaw+`,"tools":`+toolsRaw+`,"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`, string(filtered))
	})

	t.Run("responses_preserves_unsorted_tools_instructions_and_untouched_items", func(t *testing.T) {
		toolsRaw := `[{"type":"function","name":"view_image","description":"View","parameters":{"type":"object","properties":{"z_path":{"type":"string"},"a_mode":{"type":"string"}}}}]`
		priorItem := `{"type":"message","role":"user","content":[{"type":"input_text","text":"Turn 1"}]}`
		body := []byte(`{"model":"deepseek-v4-pro","instructions":"Static instructions","tools":` + toolsRaw + `,"input":[` +
			priorItem + `,` +
			`{"type":"input_image","image_url":"data:image/png;base64,TOP"},` +
			`{"type":"message","role":"user","content":[{"type":"input_text","text":"keep"},{"type":"input_image","image_url":"data:image/png;base64,MSG"}]},` +
			`{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_text","text":"tool"},{"type":"input_image","image_url":"data:image/png;base64,TOOL"}]}]}`)

		filtered, removed, changed, err := StripDeepSeekUnsupportedImageInputs(body, "responses")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, 3, removed)
		expected := `{"model":"deepseek-v4-pro","instructions":"Static instructions","tools":` + toolsRaw + `,"input":[` +
			priorItem + `,` +
			`{"type":"message","role":"user","content":[{"type":"input_text","text":"keep"}]},` +
			`{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_text","text":"tool"}]}]}`
		require.Equal(t, expected, string(filtered))
	})

	t.Run("escaped_and_invalid_json_contracts_preserved", func(t *testing.T) {
		escaped := []byte(`{"model":"deepseek-v4-pro","tools":[{"type":"function","name":"t"}],"messages":[{"role":"user","content":[{"type":"text","text":"ok"},{"type":"image_\u0075rl","image_url":{"url":"data:image/png;base64,AQID"}}]}]}`)
		filtered, removed, changed, err := StripDeepSeekUnsupportedImageInputs(escaped, "chat_completions")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, 1, removed)
		require.Contains(t, string(filtered), `"tools":[{"type":"function","name":"t"}]`)
		require.NotContains(t, string(filtered), "AQID")

		_, _, _, err = StripDeepSeekUnsupportedImageInputs([]byte(`{"messages":[`), "chat_completions")
		require.Error(t, err)

		// Invalid raw UTF-8 falls back cleanly without breaking valid JSON output.
		invalidUTF8 := []byte("{\"model\":\"deepseek-v4-pro\",\"messages\":[{\"role\":\"user\",\"content\":[{\"type\":\"text\",\"text\":\"hi\xff\"},{\"type\":\"image_url\",\"image_url\":{\"url\":\"data:image/png;base64,AQID\"}}]}]}")
		filtered, removed, changed, err = StripDeepSeekUnsupportedImageInputs(invalidUTF8, "chat_completions")
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, 1, removed)
		require.NotContains(t, string(filtered), "AQID")
	})
}
