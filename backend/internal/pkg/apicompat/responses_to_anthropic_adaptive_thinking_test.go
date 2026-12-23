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
		"claude-haiku-5-6",
		"claude-opus-5-5",
		"claude-sonnet-5-5",
		"claude-opus-5.6",
		"anthropic/claude-sonnet-5.6",
		"claude-fable-5",
		"claude-fable-5-1",
		"claude-fable-5-2",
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
				{effort: " HIGH ", wantEffort: "high"},
				{effort: "xhigh", wantEffort: "max"},
				{effort: "x-high", wantEffort: "max"},
				{effort: "max", wantEffort: "max"},
				{effort: "ultra", wantEffort: "max"},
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

			// minimal and low effort normalize to output_config.effort="low" without synthesizing thinking.type="enabled".
			for _, lowEffort := range []string{"minimal", "MINIMAL", "low", "LOW"} {
				lowOut, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
					Model:           model,
					ReasoningEffort: lowEffort,
					Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hello"`)}},
				}, &ChatCompletionsToResponsesOptions{TargetModel: model})
				require.NoError(t, err)
				require.NotNil(t, lowOut.OutputConfig)
				require.Equal(t, "low", lowOut.OutputConfig.Effort)
				require.Nil(t, lowOut.Thinking)
			}

			// none/off/disabled (case-insensitive) omits thinking rather than emitting thinking.type="disabled".
			for _, off := range []string{"none", "NONE", "off", "disabled", " Disabled "} {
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

	t.Run("chat_completions nested reasoning.effort and explicit thinking field", func(t *testing.T) {
		t.Parallel()

		// Nested {"reasoning":{"effort":"high"}} JSON on /v1/chat/completions
		var nestedReq ChatCompletionsRequest
		require.NoError(t, json.Unmarshal([]byte(`{
			"model":"claude-opus-5-6",
			"reasoning":{"effort":"high"},
			"temperature":0.7,
			"top_p":0.9,
			"messages":[{"role":"user","content":"hi"}]
		}`), &nestedReq))
		nestedOut, err := ChatCompletionsToAnthropicRequestWithOptions(&nestedReq, &ChatCompletionsToResponsesOptions{
			TargetModel: "claude-opus-5-6",
		})
		require.NoError(t, err)
		require.NotNil(t, nestedOut.OutputConfig)
		require.Equal(t, "high", nestedOut.OutputConfig.Effort)
		require.NotNil(t, nestedOut.Thinking)
		require.Equal(t, "adaptive", nestedOut.Thinking.Type)
		require.Zero(t, nestedOut.Thinking.BudgetTokens)
		require.Nil(t, nestedOut.Temperature, "non-1 temperature must be cleared when thinking is active")
		require.Nil(t, nestedOut.TopP, "non-1 top_p must be cleared when thinking is active")

		// Explicit {"thinking":{"type":"enabled","budget_tokens":8000}} on adaptive-only model → adaptive without budget_tokens.
		temp05 := 0.5
		explicitOut, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:       "claude-sonnet-5-6",
			Temperature: &temp05,
			Thinking:    &AnthropicThinking{Type: "enabled", BudgetTokens: 8000},
			Messages:    []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-sonnet-5-6"})
		require.NoError(t, err)
		require.NotNil(t, explicitOut.Thinking)
		require.Equal(t, "adaptive", explicitOut.Thinking.Type)
		require.Zero(t, explicitOut.Thinking.BudgetTokens)
		require.Nil(t, explicitOut.Temperature)

		// Explicit {"thinking":{"type":"disabled"}} on adaptive-only model omits thinking and preserves temperature.
		disabledOut, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:       "claude-opus-5-6",
			Temperature: &temp05,
			Thinking:    &AnthropicThinking{Type: "disabled"},
			Messages:    []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-opus-5-6"})
		require.NoError(t, err)
		require.Nil(t, disabledOut.Thinking)
		require.NotNil(t, disabledOut.Temperature)
		require.Equal(t, 0.5, *disabledOut.Temperature)

		// Explicit {"thinking":{"type":"enabled","budget_tokens":8000}} on legacy Claude 4.5 preserves enabled with budget clamping.
		max2048 := 2048
		legacyExplicit, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:       "claude-sonnet-4-5",
			MaxTokens:   &max2048,
			Temperature: &temp05,
			Thinking:    &AnthropicThinking{Type: "enabled", BudgetTokens: 8000},
			Messages:    []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-sonnet-4-5"})
		require.NoError(t, err)
		require.NotNil(t, legacyExplicit.Thinking)
		require.Equal(t, "enabled", legacyExplicit.Thinking.Type)
		require.Equal(t, minAnthropicThinkingBudget, legacyExplicit.Thinking.BudgetTokens)
		require.Less(t, legacyExplicit.Thinking.BudgetTokens, legacyExplicit.MaxTokens)
		require.Nil(t, legacyExplicit.Temperature)
	})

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

		// Opaque target deployment ID falls back to request model so claude-opus-5-6 still uses adaptive.
		outOpaque, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:           "claude-opus-5-6",
			ReasoningEffort: "high",
			Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "ep-20261223-abc123"})
		require.NoError(t, err)
		require.NotNil(t, outOpaque.Thinking)
		require.Equal(t, "adaptive", outOpaque.Thinking.Type)
		require.Zero(t, outOpaque.Thinking.BudgetTokens)
	})

	t.Run("legacy Claude 5.0 and 4.x models keep enabled thinking and disabled toggle", func(t *testing.T) {
		t.Parallel()

		for _, model := range []string{"claude-opus-5", "claude-sonnet-5", "claude-opus-4-7", "claude-sonnet-4-6", "claude-opus-4-5", "claude-sonnet-4-5"} {
			out, err := ResponsesToAnthropicRequest(&ResponsesRequest{
				Model:     model,
				Input:     json.RawMessage(`"hi"`),
				Reasoning: &ResponsesReasoning{Effort: "high"},
			})
			require.NoError(t, err)
			require.NotNil(t, out.Thinking)
			require.Equal(t, "enabled", out.Thinking.Type, "model=%s", model)
			require.Greater(t, out.Thinking.BudgetTokens, 0, "model=%s", model)
			require.Less(t, out.Thinking.BudgetTokens, out.MaxTokens, "model=%s", model)

			offOut, err := ResponsesToAnthropicRequest(&ResponsesRequest{
				Model:     model,
				Input:     json.RawMessage(`"hi"`),
				Reasoning: &ResponsesReasoning{Effort: "none"},
			})
			require.NoError(t, err)
			require.NotNil(t, offOut.Thinking)
			require.Equal(t, "disabled", offOut.Thinking.Type, "model=%s", model)
		}

		// claude-opus-4-5 only supports low/medium/high effort; xhigh/max clamps to high.
		opus45Out, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:           "claude-opus-4-5",
			ReasoningEffort: "xhigh",
			Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-opus-4-5"})
		require.NoError(t, err)
		require.NotNil(t, opus45Out.OutputConfig)
		require.Equal(t, "high", opus45Out.OutputConfig.Effort)
		require.NotNil(t, opus45Out.Thinking)
		require.Equal(t, "enabled", opus45Out.Thinking.Type)
	})

	t.Run("temperature, top_p, and top_k compatibility with Claude thinking", func(t *testing.T) {
		t.Parallel()

		temp07 := 0.7
		temp10 := 1.0
		topP09 := 0.9
		topP10 := 1.0

		// Active adaptive thinking clears non-1 temperature and top_p.
		clearedOut, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:           "claude-opus-5-6",
			ReasoningEffort: "high",
			Temperature:     &temp07,
			TopP:            &topP09,
			Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-opus-5-6"})
		require.NoError(t, err)
		require.NotNil(t, clearedOut.Thinking)
		require.Equal(t, "adaptive", clearedOut.Thinking.Type)
		require.Nil(t, clearedOut.Temperature)
		require.Nil(t, clearedOut.TopP)

		// temperature=1 and top_p=1 are valid with thinking enabled and preserved.
		keptOneOut, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:           "claude-opus-5-6",
			ReasoningEffort: "high",
			Temperature:     &temp10,
			TopP:            &topP10,
			Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-opus-5-6"})
		require.NoError(t, err)
		require.NotNil(t, keptOneOut.Temperature)
		require.Equal(t, 1.0, *keptOneOut.Temperature)
		require.NotNil(t, keptOneOut.TopP)
		require.Equal(t, 1.0, *keptOneOut.TopP)

		// effort=none omits thinking and preserves client sampling parameters.
		noneOut, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:           "claude-opus-5-6",
			ReasoningEffort: "none",
			Temperature:     &temp07,
			TopP:            &topP09,
			Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-opus-5-6"})
		require.NoError(t, err)
		require.Nil(t, noneOut.Thinking)
		require.NotNil(t, noneOut.Temperature)
		require.Equal(t, 0.7, *noneOut.Temperature)
		require.NotNil(t, noneOut.TopP)
		require.Equal(t, 0.9, *noneOut.TopP)

		// Responses passthrough strips non-zero top_k when active thinking is synthesized on Claude.
		rawRespBody := []byte(`{"model":"claude-opus-5-6","input":"hi","reasoning":{"effort":"high"},"temperature":0.7,"top_k":40}`)
		var respReq ResponsesRequest
		require.NoError(t, json.Unmarshal(rawRespBody, &respReq))
		conv, fields, err := ResponsesToAnthropicRequestWithPassthrough(&respReq, rawRespBody, &ResponsesToAnthropicOptions{
			TargetModel: "claude-opus-5-6",
		})
		require.NoError(t, err)
		require.NotNil(t, conv.Thinking)
		require.Equal(t, "adaptive", conv.Thinking.Type)
		require.Nil(t, conv.Temperature)
		_, hasTopK := fields["top_k"]
		require.False(t, hasTopK, "non-zero top_k must be dropped when Claude thinking is synthesized")

		// Legacy Claude 4.5 with small max_tokens disables thinking and preserves temperature.
		smallMax := 512
		legacySmall, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:           "claude-sonnet-4-5",
			MaxTokens:       &smallMax,
			ReasoningEffort: "high",
			Temperature:     &temp07,
			Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "claude-sonnet-4-5"})
		require.NoError(t, err)
		require.NotNil(t, legacySmall.Thinking)
		require.Equal(t, "disabled", legacySmall.Thinking.Type)
		require.NotNil(t, legacySmall.Temperature)
		require.Equal(t, 0.7, *legacySmall.Temperature)

		// Non-Claude models (e.g. DeepSeek) keep their client temperature when thinking is enabled.
		dsOut, err := ChatCompletionsToAnthropicRequestWithOptions(&ChatCompletionsRequest{
			Model:           "deepseek-v4-pro",
			ReasoningEffort: "high",
			Temperature:     &temp07,
			Messages:        []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}, &ChatCompletionsToResponsesOptions{TargetModel: "deepseek-v4-pro"})
		require.NoError(t, err)
		require.NotNil(t, dsOut.Thinking)
		require.Equal(t, "enabled", dsOut.Thinking.Type)
		require.NotNil(t, dsOut.Temperature)
		require.Equal(t, 0.7, *dsOut.Temperature)
	})

	t.Run("passthrough reasoning still skips synthesis on adaptive-only models", func(t *testing.T) {
		t.Parallel()

		temp07 := 0.7
		out, err := ResponsesToAnthropicRequestWithOptions(&ResponsesRequest{
			Model:       "claude-opus-5-6",
			Input:       json.RawMessage(`"hi"`),
			Temperature: &temp07,
			Reasoning:   &ResponsesReasoning{Effort: "high"},
		}, &ResponsesToAnthropicOptions{
			PassthroughReasoning: true,
			TargetModel:          "claude-opus-5-6",
		})
		require.NoError(t, err)
		require.Nil(t, out.OutputConfig)
		require.Nil(t, out.Thinking)
		require.NotNil(t, out.Temperature)
		require.Equal(t, 0.7, *out.Temperature)
	})
}
