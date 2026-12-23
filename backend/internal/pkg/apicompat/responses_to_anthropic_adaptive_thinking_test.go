package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponsesAndChatCompletionsToAnthropic_AdaptiveOnlyClaudeThinking(t *testing.T) {
	t.Parallel()

	adaptiveModels := []string{
		"claude-opus-5-6",
		"claude-sonnet-5-6",
		"claude-opus-5-5",
		"claude-sonnet-5-5",
		"claude-opus-5.6",
		"anthropic/claude-sonnet-5.6",
		"claude-fable-5-1",
	}

	for _, model := range adaptiveModels {
		model := model
		t.Run("chat_completions_"+model, func(t *testing.T) {
			t.Parallel()

			for _, tc := range []struct {
				effort     string
				wantEffort string
			}{
				{effort: "medium", wantEffort: "medium"},
				{effort: "high", wantEffort: "high"},
				{effort: "xhigh", wantEffort: "max"},
			} {
				ccReq := &ChatCompletionsRequest{
					Model:           model,
					ReasoningEffort: tc.effort,
					Messages: []ChatMessage{
						{Role: "user", Content: json.RawMessage(`"hello"`)},
					},
				}
				out, err := ChatCompletionsToAnthropicRequestWithOptions(ccReq, &ChatCompletionsToResponsesOptions{
					TargetModel: model,
				})
				require.NoError(t, err)
				require.NotNil(t, out.OutputConfig)
				require.Equal(t, tc.wantEffort, out.OutputConfig.Effort)
				require.NotNil(t, out.Thinking)
				require.Equal(t, "adaptive", out.Thinking.Type)
				require.Zero(t, out.Thinking.BudgetTokens)
			}

			// low effort keeps output_config.effort without synthesizing thinking.type="enabled".
			lowOut, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
				Model:           model,
				ReasoningEffort: "low",
				Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hello"`)}},
			}, &ChatCompletionsToResponsesOptions{TargetModel: model})
			require.NoError(t, err)
			require.NotNil(t, lowOut.OutputConfig)
			require.Equal(t, "low", lowOut.OutputConfig.Effort)
			require.Nil(t, lowOut.Thinking)

			// none/off/disabled omits thinking rather than emitting thinking.type="disabled".
			for _, off := range []string{"none", "off", "disabled"} {
				offOut, err := ResponsesToAnthropicRequestWithOptions(&ResponsesRequest{
					Model:     model,
					Input:     json.RawMessage(`"hello"`),
					Reasoning: &ResponsesReasoning{Effort: off},
				}, &ResponsesToAnthropicOptions{TargetModel: model})
				require.NoError(t, err)
				require.Nil(t, offOut.OutputConfig)
				require.Nil(t, offOut.Thinking, "effort=%s must omit thinking on adaptive-only model", off)
			}

			// Explicit small max_output_tokens (<= 1024) still uses adaptive (no budget_tokens constraint).
			smallMax := 512
			smallOut, err := ResponsesToAnthropicRequestWithOptions(&ResponsesRequest{
				Model:           model,
				Input:           json.RawMessage(`"hello"`),
				MaxOutputTokens: &smallMax,
				Reasoning:       &ResponsesReasoning{Effort: "high"},
			}, &ResponsesToAnthropicOptions{TargetModel: model})
			require.NoError(t, err)
			require.Equal(t, 512, smallOut.MaxTokens)
			require.NotNil(t, smallOut.Thinking)
			require.Equal(t, "adaptive", smallOut.Thinking.Type)
			require.Zero(t, smallOut.Thinking.BudgetTokens)
		})
	}

	t.Run("mapped target model governs adaptive synthesis over client alias", func(t *testing.T) {
		t.Parallel()

		// Alias mapped to adaptive-only claude-opus-5-6 uses adaptive.
		outAdaptive, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:           "my-custom-alias",
			ReasoningEffort: "high",
			Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-opus-5-6"})
		require.NoError(t, err)
		require.NotNil(t, outAdaptive.Thinking)
		require.Equal(t, "adaptive", outAdaptive.Thinking.Type)
		require.Zero(t, outAdaptive.Thinking.BudgetTokens)

		// Alias mapped down to claude-opus-5 keeps legacy enabled+budget_tokens.
		outLegacy, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:           "claude-opus-5-6",
			ReasoningEffort: "high",
			Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-opus-5"})
		require.NoError(t, err)
		require.NotNil(t, outLegacy.Thinking)
		require.Equal(t, "enabled", outLegacy.Thinking.Type)
		require.Greater(t, outLegacy.Thinking.BudgetTokens, 0)
	})

	t.Run("legacy Claude 5.0 and 4.x models keep enabled thinking and disabled toggle", func(t *testing.T) {
		t.Parallel()

		for _, model := range []string{"claude-opus-5", "claude-sonnet-5", "claude-opus-4-7", "claude-sonnet-4-6"} {
			out, err := ResponsesToAnthropicRequest(&ResponsesRequest{
				Model:     model,
				Input:     json.RawMessage(`"hi"`),
				Reasoning: &ResponsesReasoning{Effort: "high"},
			})
			require.NoError(t, err)
			require.NotNil(t, out.Thinking)
			require.Equal(t, "enabled", out.Thinking.Type, "model=%s", model)
			require.Greater(t, out.Thinking.BudgetTokens, 0, "model=%s", model)

			offOut, err := ResponsesToAnthropicRequest(&ResponsesRequest{
				Model:     model,
				Input:     json.RawMessage(`"hi"`),
				Reasoning: &ResponsesReasoning{Effort: "none"},
			})
			require.NoError(t, err)
			require.NotNil(t, offOut.Thinking)
			require.Equal(t, "disabled", offOut.Thinking.Type, "model=%s", model)
		}
	})

	t.Run("passthrough reasoning still skips synthesis on adaptive-only models", func(t *testing.T) {
		t.Parallel()

		out, err := ResponsesToAnthropicRequestWithOptions(&ResponsesRequest{
			Model:     "claude-opus-5-6",
			Input:     json.RawMessage(`"hi"`),
			Reasoning: &ResponsesReasoning{Effort: "high"},
		}, &ResponsesToAnthropicOptions{
			PassthroughReasoning: true,
			TargetModel:          "claude-opus-5-6",
		})
		require.NoError(t, err)
		require.Nil(t, out.OutputConfig)
		require.Nil(t, out.Thinking)
	})
}
