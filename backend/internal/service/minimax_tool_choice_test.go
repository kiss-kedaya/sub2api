package service

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestEnforceMiniMaxToolChoice(t *testing.T) {
	minimaxAcct := &Account{ID: 1001, Platform: PlatformMiniMax, Type: AccountTypeAPIKey}
	openaiAcct := &Account{ID: 1002, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	t.Run("non-minimax account is untouched", func(t *testing.T) {
		in := []byte(`{"model":"gpt-5.4","tool_choice":"none","tools":[{"type":"function","function":{"name":"a"}}],"messages":[]}`)
		out, changed := enforceMiniMaxToolChoice(openaiAcct, in, minimaxToolChoiceProtocolChatCompletions)
		require.False(t, changed)
		require.Equal(t, string(in), string(out))
	})

	t.Run("chat completions tool_choice=none strips tools functions and tool_choice", func(t *testing.T) {
		in := []byte(`{"model":"MiniMax-M4","tool_choice":"none","tools":[{"type":"function","function":{"name":"a"}}],"functions":[{"name":"legacy"}],"messages":[{"role":"user","content":"hi"}]}`)
		out, changed := enforceMiniMaxToolChoice(minimaxAcct, in, minimaxToolChoiceProtocolChatCompletions)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(out, "tools").Exists())
		require.False(t, gjson.GetBytes(out, "functions").Exists())
		require.False(t, gjson.GetBytes(out, "tool_choice").Exists())
		require.Equal(t, "MiniMax-M4", gjson.GetBytes(out, "model").String())
	})

	t.Run("chat completions named function narrows tools to target only", func(t *testing.T) {
		in := []byte(`{"model":"MiniMax-M4","tool_choice":{"type":"function","function":{"name":"get_weather"}},"tools":[{"type":"function","function":{"name":"search_web"}},{"type":"function","function":{"name":"get_weather"}},{"type":"function","function":{"name":"calc"}}],"messages":[]}`)
		out, changed := enforceMiniMaxToolChoice(minimaxAcct, in, minimaxToolChoiceProtocolChatCompletions)
		require.True(t, changed)
		tools := gjson.GetBytes(out, "tools").Array()
		require.Len(t, tools, 1)
		require.Equal(t, "get_weather", tools[0].Get("function.name").String())
		require.Equal(t, "get_weather", gjson.GetBytes(out, "tool_choice.function.name").String())
	})

	t.Run("chat completions missing named target leaves tools untouched for upstream 400", func(t *testing.T) {
		in := []byte(`{"model":"MiniMax-M4","tool_choice":{"type":"function","function":{"name":"nonexistent"}},"tools":[{"type":"function","function":{"name":"a"}},{"type":"function","function":{"name":"b"}}],"messages":[]}`)
		out, changed := enforceMiniMaxToolChoice(minimaxAcct, in, minimaxToolChoiceProtocolChatCompletions)
		require.False(t, changed)
		require.Len(t, gjson.GetBytes(out, "tools").Array(), 2)
	})

	t.Run("responses tool_choice=none strips tools and tool_choice", func(t *testing.T) {
		in := []byte(`{"model":"MiniMax-M4","tool_choice":"none","tools":[{"type":"function","name":"a"}],"input":"hi"}`)
		out, changed := enforceMiniMaxToolChoice(minimaxAcct, in, minimaxToolChoiceProtocolResponses)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(out, "tools").Exists())
		require.False(t, gjson.GetBytes(out, "tool_choice").Exists())
	})

	t.Run("responses named function narrows tools to target only", func(t *testing.T) {
		in := []byte(`{"model":"MiniMax-M4","tool_choice":{"type":"function","name":"fetch_doc"},"tools":[{"type":"function","name":"other"},{"type":"function","name":"fetch_doc"}],"input":"hi"}`)
		out, changed := enforceMiniMaxToolChoice(minimaxAcct, in, minimaxToolChoiceProtocolResponses)
		require.True(t, changed)
		tools := gjson.GetBytes(out, "tools").Array()
		require.Len(t, tools, 1)
		require.Equal(t, "fetch_doc", tools[0].Get("name").String())
	})

	t.Run("messages tool_choice type=none strips tools and tool_choice", func(t *testing.T) {
		in := []byte(`{"model":"MiniMax-M4","max_tokens":64,"tool_choice":{"type":"none"},"tools":[{"name":"a","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hi"}]}`)
		out, changed := enforceMiniMaxToolChoice(minimaxAcct, in, minimaxToolChoiceProtocolMessages)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(out, "tools").Exists())
		require.False(t, gjson.GetBytes(out, "tool_choice").Exists())
	})

	t.Run("messages named tool narrows tools to target only", func(t *testing.T) {
		in := []byte(`{"model":"MiniMax-M4","max_tokens":64,"tool_choice":{"type":"tool","name":"lookup"},"tools":[{"name":"alpha","input_schema":{"type":"object"}},{"name":"lookup","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hi"}]}`)
		out, changed := enforceMiniMaxToolChoice(minimaxAcct, in, minimaxToolChoiceProtocolMessages)
		require.True(t, changed)
		tools := gjson.GetBytes(out, "tools").Array()
		require.Len(t, tools, 1)
		require.Equal(t, "lookup", tools[0].Get("name").String())
		require.Equal(t, "lookup", gjson.GetBytes(out, "tool_choice.name").String())
	})

	t.Run("tool_choice=auto is no-op", func(t *testing.T) {
		in := []byte(`{"model":"MiniMax-M4","tool_choice":"auto","tools":[{"type":"function","function":{"name":"a"}},{"type":"function","function":{"name":"b"}}],"messages":[]}`)
		out, changed := enforceMiniMaxToolChoice(minimaxAcct, in, minimaxToolChoiceProtocolChatCompletions)
		require.False(t, changed)
		require.Equal(t, string(in), string(out))
	})
}

func TestParseSSEUsagePassthrough_PlaceholderZeroDeltaPreservesStartCache(t *testing.T) {
	usage := &ClaudeUsage{}
	startLine := `{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":12,"output_tokens":0,"cache_creation_input_tokens":3000,"cache_read_input_tokens":12000,"cache_creation":{"ephemeral_5m_input_tokens":1000,"ephemeral_1h_input_tokens":2000}}}}`
	parseSSEUsagePassthrough(startLine, usage)
	require.Equal(t, 12, usage.InputTokens)
	require.Equal(t, 3000, usage.CacheCreationInputTokens)
	require.Equal(t, 12000, usage.CacheReadInputTokens)
	require.Equal(t, 1000, usage.CacheCreation5mTokens)
	require.Equal(t, 2000, usage.CacheCreation1hTokens)

	// Bare Go zero-value relay delta (only output_tokens is positive) must NOT wipe cache counters.
	zeroDelta := `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":0,"output_tokens":45,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}}}`
	parseSSEUsagePassthrough(zeroDelta, usage)
	require.Equal(t, 12, usage.InputTokens)
	require.Equal(t, 45, usage.OutputTokens)
	require.Equal(t, 3000, usage.CacheCreationInputTokens)
	require.Equal(t, 12000, usage.CacheReadInputTokens)
	require.Equal(t, 1000, usage.CacheCreation5mTokens)
	require.Equal(t, 2000, usage.CacheCreation1hTokens)

	// Authoritative final split (positive input/cache bucket) MUST still update all buckets.
	authDelta := `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":20,"output_tokens":50,"cache_creation_input_tokens":0,"cache_read_input_tokens":15000}}`
	parseSSEUsagePassthrough(authDelta, usage)
	require.Equal(t, 20, usage.InputTokens)
	require.Equal(t, 50, usage.OutputTokens)
	require.Equal(t, 0, usage.CacheCreationInputTokens)
	require.Equal(t, 0, usage.CacheCreation5mTokens)
	require.Equal(t, 0, usage.CacheCreation1hTokens)
	require.Equal(t, 15000, usage.CacheReadInputTokens)
}

func TestMergeAnthropicUsage_PlaceholderZeroDeltaPreservesStartCache(t *testing.T) {
	var start apicompat.AnthropicUsage
	require.NoError(t, start.UnmarshalJSON([]byte(`{"input_tokens":15,"output_tokens":0,"cache_creation_input_tokens":4000,"cache_read_input_tokens":9000,"cache_creation":{"ephemeral_5m_input_tokens":4000,"ephemeral_1h_input_tokens":0}}`)))
	dst := &ClaudeUsage{}
	mergeAnthropicUsage(dst, start)
	require.Equal(t, 15, dst.InputTokens)
	require.Equal(t, 4000, dst.CacheCreationInputTokens)
	require.Equal(t, 9000, dst.CacheReadInputTokens)
	require.Equal(t, 4000, dst.CacheCreation5mTokens)

	var zeroDelta apicompat.AnthropicUsage
	require.NoError(t, zeroDelta.UnmarshalJSON([]byte(`{"input_tokens":0,"output_tokens":33,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}}`)))
	mergeAnthropicUsage(dst, zeroDelta)
	require.Equal(t, 15, dst.InputTokens)
	require.Equal(t, 33, dst.OutputTokens)
	require.Equal(t, 4000, dst.CacheCreationInputTokens)
	require.Equal(t, 9000, dst.CacheReadInputTokens)
	require.Equal(t, 4000, dst.CacheCreation5mTokens)

	var authDelta apicompat.AnthropicUsage
	require.NoError(t, authDelta.UnmarshalJSON([]byte(`{"input_tokens":0,"output_tokens":40,"cache_creation_input_tokens":0,"cache_read_input_tokens":13000}`)))
	mergeAnthropicUsage(dst, authDelta)
	require.Equal(t, 0, dst.InputTokens)
	require.Equal(t, 40, dst.OutputTokens)
	require.Equal(t, 0, dst.CacheCreationInputTokens)
	require.Equal(t, 13000, dst.CacheReadInputTokens)
}
