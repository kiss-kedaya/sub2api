//go:build unit

package service

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
)

func TestV0233WaveB2_AnthropicStreamDataIsPing(t *testing.T) {
	require.True(t, anthropicStreamDataIsPing(`{"type":"ping"}`))
	require.False(t, anthropicStreamDataIsPing(`{"type":"message_start","message":{"id":"msg_1"}}`))
	require.False(t, anthropicStreamDataIsPing(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`))
	require.False(t, anthropicStreamDataIsPing(`[DONE]`))
}

func TestV0233WaveB2_DropChatHistoryReasoningForClaude(t *testing.T) {
	require.True(t, rejectsVisibleHistoryReasoning("claude-sonnet-4-6"))
	require.True(t, rejectsVisibleHistoryReasoning("claude-opus-5"))
	require.False(t, rejectsVisibleHistoryReasoning("deepseek-v4-pro"))
	require.False(t, rejectsVisibleHistoryReasoning("kimi-k2.5"))
	require.False(t, rejectsVisibleHistoryReasoning("gpt-5.4"))

	msgs := []apicompat.ChatMessage{
		{
			Role:             "assistant",
			ReasoningContent: "secret chain of thought",
			Reasoning:        "alt reasoning",
			Content: json.RawMessage(`[
				{"type":"thinking","thinking":"step 1"},
				{"type":"reasoning","text":"step 2"},
				{"type":"redacted_thinking","data":"enc"},
				{"type":"text","text":"final answer"}
			]`),
		},
		{
			Role:    "user",
			Content: json.RawMessage(`"next question"`),
		},
	}
	dropChatHistoryReasoning(msgs)
	require.Empty(t, msgs[0].ReasoningContent)
	require.Empty(t, msgs[0].Reasoning)
	var remaining []map[string]any
	require.NoError(t, json.Unmarshal(msgs[0].Content, &remaining))
	require.Len(t, remaining, 1)
	require.Equal(t, "text", remaining[0]["type"])
	require.Equal(t, "final answer", remaining[0]["text"])
	require.Equal(t, `"next question"`, string(msgs[1].Content))
}

func TestV0233WaveB2_LegacyResponsesMessagesStripsHistoryReasoningOnlyForClaude(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-6",
		"messages": [
			{"role": "user", "content": "hi"},
			{"role": "assistant", "reasoning_content": "hidden cot", "content": "hello"},
			{"role": "user", "content": "continue"}
		]
	}`)

	claudeOut, changed, err := normalizeOpenAIResponsesLegacyIngressForUpstream(nil, body, "claude-sonnet-4-6")
	require.NoError(t, err)
	require.True(t, changed)
	require.NotContains(t, string(claudeOut), "hidden cot")
	require.Contains(t, string(claudeOut), "hello")

	otherOut, changed2, err := normalizeOpenAIResponsesLegacyIngressForUpstream(nil, body, "deepseek-v4-pro")
	require.NoError(t, err)
	require.True(t, changed2)
	require.Contains(t, string(otherOut), "hello")
}

func TestV0233WaveB2_CleanToolSchemaBackfillsMissingArrayItems(t *testing.T) {
	// Tuple prefixItems removed -> must backfill items: {type: STRING}
	schema1 := map[string]any{
		"type": "array",
		"prefixItems": []any{
			map[string]any{"type": "string"},
			map[string]any{"type": "integer"},
		},
	}
	cleaned1, ok := cleanToolSchema(schema1).(map[string]any)
	require.True(t, ok)
	require.Equal(t, "ARRAY", cleaned1["type"])
	require.NotContains(t, cleaned1, "prefixItems")
	items1, ok := cleaned1["items"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "STRING", items1["type"])

	// Tuple array-form items -> replaced with object items: {type: STRING}
	schema2 := map[string]any{
		"type":  "array",
		"items": []any{map[string]any{"type": "number"}},
	}
	cleaned2, ok := cleanToolSchema(schema2).(map[string]any)
	require.True(t, ok)
	items2, ok := cleaned2["items"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "STRING", items2["type"])

	// Empty object items -> backfilled to {type: STRING}
	schema3 := map[string]any{
		"type":  "array",
		"items": map[string]any{},
	}
	cleaned3, ok := cleanToolSchema(schema3).(map[string]any)
	require.True(t, ok)
	items3, ok := cleaned3["items"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "STRING", items3["type"])

	// Valid object items -> preserved untouched
	schema4 := map[string]any{
		"type":  "array",
		"items": map[string]any{"type": "integer"},
	}
	cleaned4, ok := cleanToolSchema(schema4).(map[string]any)
	require.True(t, ok)
	items4, ok := cleaned4["items"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "INTEGER", items4["type"])

	// Tool argument literally named "prefixItems" inside properties map must be preserved
	schema5 := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"prefixItems": map[string]any{"type": "string", "minLength": 1},
		},
		"required": []any{"prefixItems"},
	}
	cleaned5, ok := cleanToolSchema(schema5).(map[string]any)
	require.True(t, ok)
	props5, ok := cleaned5["properties"].(map[string]any)
	require.True(t, ok)
	propPI, ok := props5["prefixItems"].(map[string]any)
	require.True(t, ok, "property named prefixItems must be preserved")
	require.Equal(t, "STRING", propPI["type"])
	require.NotContains(t, propPI, "minLength")
}

func TestV0233WaveB2_GeminiNativeAllowsDummyThoughtSignatureSkipsClaude(t *testing.T) {
	geminiAcc := &Account{Platform: PlatformGemini, Type: AccountTypeAPIKey}
	require.True(t, GeminiNativeAllowsDummyThoughtSignature(geminiAcc, "gemini-2.5-pro"))
	require.False(t, GeminiNativeAllowsDummyThoughtSignature(geminiAcc, "claude-sonnet-4-6"))

	mappedToClaude := &Account{
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"my-alias": "claude-opus-5",
			},
		},
	}
	require.False(t, GeminiNativeAllowsDummyThoughtSignature(mappedToClaude, "my-alias"))

	antigravityAcc := &Account{Platform: PlatformAntigravity, Type: AccountTypeOAuth}
	require.True(t, GeminiNativeAllowsDummyThoughtSignature(antigravityAcc, "gemini-2.5-flash"))
	require.False(t, GeminiNativeAllowsDummyThoughtSignature(antigravityAcc, "claude-sonnet-4-6"))
}
