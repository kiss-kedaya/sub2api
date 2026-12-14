package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeepSeekResponsesToChatExplicitNoneUsesThinkingToggle(t *testing.T) {
	req := &ResponsesRequest{Model: "deepseek-flash", Input: json.RawMessage(`"hi"`), Reasoning: &ResponsesReasoning{Effort: "none"}}
	out, err := ResponsesToChatCompletionsRequestWithOptions(req, &ResponsesToChatOptions{PreserveThinkingSwitch: true})
	require.NoError(t, err)
	require.NotNil(t, out.Thinking)
	require.Equal(t, "disabled", out.Thinking.Type)
	require.Empty(t, out.ReasoningEffort, "none is not a DeepSeek Chat effort level")
	legacy, err := ResponsesToChatCompletionsRequest(req)
	require.NoError(t, err)
	require.Nil(t, legacy.Thinking)
	require.Equal(t, "none", legacy.ReasoningEffort)
}

func TestDeepSeekChatToResponsesThinkingTogglePrecedesEffort(t *testing.T) {
	req := &ChatCompletionsRequest{Model: "deepseek-flash", Messages: []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}}, Thinking: &AnthropicThinking{Type: "disabled"}, ReasoningEffort: "max"}
	out, err := ChatCompletionsToResponsesWithOptions(req, &ChatCompletionsToResponsesOptions{PreserveReasoningContent: true})
	require.NoError(t, err)
	require.Equal(t, "none", out.Reasoning.Effort)
	legacy, err := ChatCompletionsToResponses(req)
	require.NoError(t, err)
	require.Equal(t, "max", legacy.Reasoning.Effort)
}

func TestDeepSeekAnthropicToResponsesKeepsMaximumEffort(t *testing.T) {
	for _, effort := range []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra", "custom_future"} {
		req := &AnthropicRequest{Model: "deepseek-flash", MaxTokens: 4096, OutputConfig: &AnthropicOutputConfig{Effort: effort}, Messages: []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}}}
		out, err := AnthropicToResponsesWithOptions(req, &AnthropicToResponsesOptions{PreserveThinkingContent: true})
		require.NoError(t, err)
		require.Equal(t, effort, out.Reasoning.Effort, "DeepSeek Responses bridge must pass effort %q verbatim", effort)
	}
	maxReq := &AnthropicRequest{Model: "deepseek-flash", MaxTokens: 4096, OutputConfig: &AnthropicOutputConfig{Effort: "max"}, Messages: []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}}}
	legacy, err := AnthropicToResponses(maxReq)
	require.NoError(t, err)
	require.Equal(t, "xhigh", legacy.Reasoning.Effort)
}

func TestDeepSeekAnthropicToChatCompletionsPreservesEffortAndDisabledToggle(t *testing.T) {
	for _, effort := range []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra", "custom_future"} {
		req := &AnthropicRequest{Model: "deepseek-v4.1-flash-1214", MaxTokens: 4096, OutputConfig: &AnthropicOutputConfig{Effort: effort}, Messages: []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}}}
		out, err := AnthropicToChatCompletionsRequestWithOptions(req, &AnthropicToChatCompletionsOptions{PreserveThinking: true})
		require.NoError(t, err)
		require.Equal(t, effort, out.ReasoningEffort, "DeepSeek Chat Completions bridge must pass effort %q verbatim", effort)
		require.Nil(t, out.Thinking)
	}
	disabledReq := &AnthropicRequest{
		Model:        "deepseek-v4.1-flash-1214",
		MaxTokens:    4096,
		Thinking:     &AnthropicThinking{Type: "disabled"},
		OutputConfig: &AnthropicOutputConfig{Effort: "max"},
		Messages:     []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
	}
	disabledOut, err := AnthropicToChatCompletionsRequestWithOptions(disabledReq, &AnthropicToChatCompletionsOptions{PreserveThinking: true})
	require.NoError(t, err)
	require.NotNil(t, disabledOut.Thinking)
	require.Equal(t, "disabled", disabledOut.Thinking.Type)
	require.Empty(t, disabledOut.ReasoningEffort)
}
