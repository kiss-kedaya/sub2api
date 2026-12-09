//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestEnsureDeepSeekChatReasoningPlaceholders(t *testing.T) {
	deepseek := &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey}
	other := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "http://upstream.example"}}

	body := []byte(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`)
	out := ensureDeepSeekChatReasoningPlaceholders(deepseek, body)
	require.Equal(t, deepSeekReasoningPlaceholderText, gjson.GetBytes(out, "messages.1.reasoning_content").String())
	require.False(t, gjson.GetBytes(out, "messages.0.reasoning_content").Exists())
	require.False(t, gjson.GetBytes(out, "messages.2.reasoning_content").Exists())

	plain := []byte(`{"messages":[{"role":"assistant","reasoning_content":"real","content":"ok"}]}`)
	require.Equal(t, string(plain), string(ensureDeepSeekChatReasoningPlaceholders(deepseek, plain)),
		"real plaintext must win over the placeholder")

	require.Equal(t, string(body), string(ensureDeepSeekChatReasoningPlaceholders(other, body)),
		"a non-DeepSeek upstream must stay byte-for-byte unchanged")
}

func TestEnsureDeepSeekNativeReasoningPlaceholders(t *testing.T) {
	deepseek := &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_protocol": APIProtocolAdaptive}}
	body := []byte(`{"model":"deepseek-v4.1-flash","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"q"}]},{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"opaque","content":[]}]}`)
	out := ensureDeepSeekNativeReasoningPlaceholders(deepseek, body)
	reasoning := gjson.GetBytes(out, `input.#(type=="reasoning")`)
	require.Equal(t, "reasoning_text", reasoning.Get("content.0.type").String())
	require.Equal(t, deepSeekReasoningPlaceholderText, reasoning.Get("content.0.text").String())
	require.Equal(t, "opaque", reasoning.Get("encrypted_content").String())

	explicit := []byte(`{"input":[{"type":"reasoning","id":"rs_1","content":[{"type":"reasoning_text","text":"real"}]}]}`)
	require.Equal(t, string(explicit), string(ensureDeepSeekNativeReasoningPlaceholders(deepseek, explicit)))

	other := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	require.Equal(t, string(body), string(ensureDeepSeekNativeReasoningPlaceholders(other, body)))
}

func TestEnsureDeepSeekNativeReasoningPlaceholdersFixesSummaryTextAndOmittedReasoning(t *testing.T) {
	deepseek := &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_protocol": APIProtocolAdaptive}}

	t.Run("replaces non-reasoning_text content such as summary_text", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1017","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"q"}]},{"type":"reasoning","id":"rs_1","content":[{"type":"summary_text","text":"brief summary"}]},{"type":"function_call","call_id":"c1","name":"tool","arguments":"{}"}]}`)
		out := ensureDeepSeekNativeReasoningPlaceholders(deepseek, body)
		require.Len(t, gjson.GetBytes(out, "input").Array(), 3)
		require.Equal(t, "reasoning_text", gjson.GetBytes(out, "input.1.content.0.type").String())
		require.Equal(t, deepSeekReasoningPlaceholderText, gjson.GetBytes(out, "input.1.content.0.text").String())
	})

	t.Run("injects neutral reasoning before unreasoned function_call and once per parallel turn", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1017","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"q"}]},{"type":"function_call","call_id":"c1","name":"t1","arguments":"{}"},{"type":"function_call","call_id":"c2","name":"t2","arguments":"{}"},{"type":"function_call_output","call_id":"c1","output":"ok1"},{"type":"function_call_output","call_id":"c2","output":"ok2"},{"type":"function_call","call_id":"c3","name":"t3","arguments":"{}"}]}`)
		out := ensureDeepSeekNativeReasoningPlaceholders(deepseek, body)
		items := gjson.GetBytes(out, "input").Array()
		require.Len(t, items, 8, "should inject one reasoning item per unreasoned tool-call turn")
		require.Equal(t, "message", items[0].Get("type").String())
		require.Equal(t, "reasoning", items[1].Get("type").String())
		require.Equal(t, "reasoning_text", items[1].Get("content.0.type").String())
		require.Equal(t, deepSeekReasoningPlaceholderText, items[1].Get("content.0.text").String())
		require.Equal(t, "function_call", items[2].Get("type").String())
		require.Equal(t, "function_call", items[3].Get("type").String())
		require.Equal(t, "function_call_output", items[4].Get("type").String())
		require.Equal(t, "function_call_output", items[5].Get("type").String())
		require.Equal(t, "reasoning", items[6].Get("type").String())
		require.Equal(t, "function_call", items[7].Get("type").String())
	})

	t.Run("does not duplicate reasoning when turn already has reasoning before function_call", func(t *testing.T) {
		body := []byte(`{"model":"deepseek-v4.1-flash-1017","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"q"}]},{"type":"reasoning","content":[{"type":"reasoning_text","text":"thought"}]},{"type":"function_call","call_id":"c1","name":"t1","arguments":"{}"}]}`)
		out := ensureDeepSeekNativeReasoningPlaceholders(deepseek, body)
		require.Equal(t, string(body), string(out))
	})

	t.Run("non-native DeepSeek chat protocol is untouched", func(t *testing.T) {
		chatAccount := &Account{Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_protocol": APIProtocolChatCompletions}}
		body := []byte(`{"model":"deepseek-v4.1-flash-1017","input":[{"type":"function_call","call_id":"c1","name":"t1","arguments":"{}"}]}`)
		require.Equal(t, string(body), string(ensureDeepSeekNativeReasoningPlaceholders(chatAccount, body)))
	})
}
