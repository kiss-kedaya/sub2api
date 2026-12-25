package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDefaultAnthropicMaxTokens_MiniMaxAndKimi(t *testing.T) {
	t.Parallel()

	cases := []struct {
		model string
		want  int
	}{
		// MiniMax 1M-context flagship text models → 131072
		{model: "MiniMax-M4", want: 131072},
		{model: "minimax-m4", want: 131072},
		{model: "MiniMax-M4-highspeed", want: 131072},
		{model: "MiniMaxAI/MiniMax-M4", want: 131072},
		{model: "MiniMax-M3", want: 131072},
		{model: "MiniMax-M3.1-Flash", want: 131072},
		{model: "MiniMaxAI/MiniMax-M3", want: 131072},
		{model: "MiniMax-M5", want: 131072},

		// MiniMax M2 series (200K context, M2.5 cap 131000) → 65536
		{model: "MiniMax-M2.7", want: 65536},
		{model: "MiniMax-M2.7-highspeed", want: 65536},
		{model: "MiniMaxAI/MiniMax-M2.5", want: 65536},

		// MiniMax legacy M1, audio, and video models stay on fallback
		{model: "MiniMax-M1", want: 8192},
		{model: "MiniMax-M1-40k", want: 8192},
		{model: "minimax-music-01", want: 8192},
		{model: "MiniMax-H3", want: 8192},
		{model: "minimax-hailuo-02", want: 8192},

		// Kimi 1M-context flagships → 131072
		{model: "k3", want: 131072},
		{model: "kimi-k3", want: 131072},
		{model: "Kimi-K3", want: 131072},
		{model: "kimi-k3-1", want: 131072},
		{model: "kimi-k3.1-pro", want: 131072},
		{model: "kimi-k3.1-pro-highspeed", want: 131072},
		{model: "k3.1-pro-highspeed", want: 131072},
		{model: "[量]kimi-k3.1-pro", want: 131072},
		{model: "moonshotai/Kimi-K3", want: 131072},
		{model: "kimi-k2.8", want: 131072},
		{model: "kimi-k2.8-preview", want: 131072},
		{model: "kimi-k2.9", want: 131072},
		{model: "kimi-k2.9-turbo", want: 131072},
		{model: "kimi-k4", want: 131072},
		{model: "kimi-k5-pro", want: 131072},

		// Kimi K2 / 256K-context coding series → 32768
		{model: "k3-256k", want: 32768},
		{model: "kimi-k3-256k", want: 32768},
		{model: "kimi-k2", want: 32768},
		{model: "kimi-k2.5", want: 32768},
		{model: "moonshotai/Kimi-K2.5", want: 32768},
		{model: "kimi-k2.6", want: 32768},
		{model: "kimi-k2.7-code", want: 32768},
		{model: "kimi-k2.7-code-highspeed", want: 32768},
		{model: "kimi-for-coding", want: 32768},
		{model: "kimi-thinking-preview", want: 32768},
		{model: "kimi-latest", want: 32768},

		// DeepSeek V4 / Flash series → 65536; legacy V3 / R1 / chat / reasoner remain on 8192
		{model: "deepseek-v4", want: 65536},
		{model: "deepseek-v4-pro", want: 65536},
		{model: "deepseek-v4.1-flash", want: 65536},
		{model: "deepseek-v4.1-flash-1214", want: 65536},
		{model: "deepseek-flash", want: 65536},
		{model: "deepseek-flash[1m]", want: 65536},
		{model: "deepseek-ai/DeepSeek-V4.1-Flash", want: 65536},
		{model: "deepseek-v3", want: 8192},
		{model: "deepseek-v3.2", want: 8192},
		{model: "deepseek-r1", want: 8192},
		{model: "deepseek-chat", want: 8192},
		{model: "deepseek-reasoner", want: 8192},

		// Legacy/unknown kimi-* (non-flagship), moonshot-v1-*, and non-Kimi/MiniMax models remain on 8192
		{model: "kimi-k1", want: 8192},
		{model: "kimi-k1.5", want: 8192},
		{model: "kimi-vl-a3b-thinking", want: 8192},
		{model: "kimi-audio-7b", want: 8192},
		{model: "kimi-unknown", want: 8192},
		{model: "moonshot-v1-8k", want: 8192},
		{model: "moonshot-v1-128k", want: 8192},
		{model: "claude-sonnet-4-5", want: 8192},
		{model: "gpt-5.4", want: 8192},
		{model: "", want: 8192},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.model, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, DefaultAnthropicMaxTokens(tc.model))
		})
	}
}

func TestResponsesToAnthropicRequest_ModelDefaultMaxTokens(t *testing.T) {
	t.Parallel()

	t.Run("omitted max_output_tokens uses model default for MiniMax-M4 and Kimi", func(t *testing.T) {
		t.Parallel()
		for model, want := range map[string]int{
			"MiniMax-M4":     131072,
			"kimi-k3.1-pro":  131072,
			"kimi-k2.7-code": 32768,
			"MiniMax-M2.7":   65536,
			"claude-opus-4":  8192,
		} {
			req := &ResponsesRequest{
				Model: model,
				Input: json.RawMessage(`"hello"`),
			}
			out, err := ResponsesToAnthropicRequest(req)
			require.NoError(t, err)
			require.Equal(t, want, out.MaxTokens, "model=%s", model)
		}
	})

	t.Run("explicit max_output_tokens is never overridden", func(t *testing.T) {
		t.Parallel()
		explicit := 4096
		req := &ResponsesRequest{
			Model:           "MiniMax-M4",
			Input:           json.RawMessage(`"hello"`),
			MaxOutputTokens: &explicit,
		}
		out, err := ResponsesToAnthropicRequest(req)
		require.NoError(t, err)
		require.Equal(t, 4096, out.MaxTokens)
	})

	t.Run("TargetModel unlocks aliased models and falls back to req.Model for opaque endpoint IDs", func(t *testing.T) {
		t.Parallel()
		// Alias mapped to MiniMax-M4
		aliasReq := &ResponsesRequest{Model: "my-fast-alias", Input: json.RawMessage(`"hello"`)}
		out, err := ResponsesToAnthropicRequestWithOptions(aliasReq, &ResponsesToAnthropicOptions{TargetModel: "MiniMax-M4"})
		require.NoError(t, err)
		require.Equal(t, 131072, out.MaxTokens)

		// MiniMax-M4 mapped to opaque upstream endpoint ID
		opaqueReq := &ResponsesRequest{Model: "MiniMax-M4", Input: json.RawMessage(`"hello"`)}
		out2, err := ResponsesToAnthropicRequestWithOptions(opaqueReq, &ResponsesToAnthropicOptions{TargetModel: "ep-20261205-abc"})
		require.NoError(t, err)
		require.Equal(t, 131072, out2.MaxTokens)

		// MiniMax-M4 mapped to a recognized non-matching upstream model must NOT inherit 131072
		for _, target := range []string{"claude-sonnet-4-5", "moonshot-v1-8k", "MiniMax-M1"} {
			mappedReq := &ResponsesRequest{Model: "MiniMax-M4", Input: json.RawMessage(`"hello"`)}
			outMapped, err := ResponsesToAnthropicRequestWithOptions(mappedReq, &ResponsesToAnthropicOptions{TargetModel: target})
			require.NoError(t, err)
			require.Equal(t, 8192, outMapped.MaxTokens, "target=%s", target)
		}
	})

	t.Run("ChatCompletionsToAnthropicRequest inherits model-aware defaults and TargetModel", func(t *testing.T) {
		t.Parallel()
		ccReq := &ChatCompletionsRequest{
			Model:    "my-kimi-alias",
			Messages: []ChatMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}
		out, err := ChatCompletionsToAnthropicRequestWithOptions(ccReq, &ChatCompletionsToResponsesOptions{
			TargetModel: "kimi-k3.1-pro-highspeed",
		})
		require.NoError(t, err)
		require.Equal(t, 131072, out.MaxTokens)

		explicit := 2048
		ccReq.MaxTokens = &explicit
		outExplicit, err := ChatCompletionsToAnthropicRequestWithOptions(ccReq, &ChatCompletionsToResponsesOptions{
			TargetModel: "kimi-k3.1-pro-highspeed",
		})
		require.NoError(t, err)
		require.Equal(t, 2048, outExplicit.MaxTokens)
	})

	t.Run("Kimi K2 with xhigh effort reserves output headroom below default 32768 max_tokens", func(t *testing.T) {
		t.Parallel()
		req := &ResponsesRequest{
			Model:     "kimi-k2.7-code",
			Input:     json.RawMessage(`"solve"`),
			Reasoning: &ResponsesReasoning{Effort: "xhigh"},
		}
		out, err := ResponsesToAnthropicRequest(req)
		require.NoError(t, err)
		require.Equal(t, 32768, out.MaxTokens)
		require.NotNil(t, out.Thinking)
		require.Equal(t, "enabled", out.Thinking.Type)
		require.Less(t, out.Thinking.BudgetTokens, out.MaxTokens)
		require.Equal(t, 32768-defaultThinkingOutputHeadroom, out.Thinking.BudgetTokens)
	})

	t.Run("MiniMax-M4 with xhigh effort keeps full 32768 thinking budget under 131072 max_tokens", func(t *testing.T) {
		t.Parallel()
		req := &ResponsesRequest{
			Model:     "MiniMax-M4",
			Input:     json.RawMessage(`"solve"`),
			Reasoning: &ResponsesReasoning{Effort: "xhigh"},
		}
		out, err := ResponsesToAnthropicRequest(req)
		require.NoError(t, err)
		require.Equal(t, 131072, out.MaxTokens)
		require.NotNil(t, out.Thinking)
		require.Equal(t, 32768, out.Thinking.BudgetTokens)
	})

	t.Run("DeepSeek V4/Flash with xhigh effort unlocks 65536 max_tokens and full 32768 thinking budget while legacy V3 stays 8192", func(t *testing.T) {
		t.Parallel()
		req := &ResponsesRequest{
			Model:     "deepseek-v4.1-flash-1214",
			Input:     json.RawMessage(`"solve"`),
			Reasoning: &ResponsesReasoning{Effort: "xhigh"},
		}
		out, err := ResponsesToAnthropicRequest(req)
		require.NoError(t, err)
		require.Equal(t, 65536, out.MaxTokens)
		require.NotNil(t, out.Thinking)
		require.Equal(t, "enabled", out.Thinking.Type)
		require.Equal(t, 32768, out.Thinking.BudgetTokens)

		legacy := &ResponsesRequest{
			Model: "deepseek-v3",
			Input: json.RawMessage(`"solve"`),
		}
		legacyOut, err := ResponsesToAnthropicRequest(legacy)
		require.NoError(t, err)
		require.Equal(t, 8192, legacyOut.MaxTokens)
	})

	t.Run("fallback 8192 max_tokens clamps synthesized thinking budget below max_tokens", func(t *testing.T) {
		t.Parallel()
		for _, effort := range []string{"max", "xhigh", "high"} {
			req := &ResponsesRequest{
				Model:     "kimi-k1.5",
				Input:     json.RawMessage(`"solve"`),
				Reasoning: &ResponsesReasoning{Effort: effort},
			}
			out, err := ResponsesToAnthropicRequest(req)
			require.NoError(t, err)
			require.Equal(t, 8192, out.MaxTokens, "effort=%s", effort)
			require.NotNil(t, out.Thinking, "effort=%s", effort)
			require.Equal(t, "enabled", out.Thinking.Type, "effort=%s", effort)
			require.Less(t, out.Thinking.BudgetTokens, out.MaxTokens, "effort=%s", effort)
			require.Equal(t, 8192-defaultThinkingOutputHeadroom, out.Thinking.BudgetTokens, "effort=%s", effort)
		}

		// Medium effort (4096) already fits below 8192 and stays unchanged.
		medReq := &ResponsesRequest{
			Model:     "kimi-k1.5",
			Input:     json.RawMessage(`"solve"`),
			Reasoning: &ResponsesReasoning{Effort: "medium"},
		}
		medOut, err := ResponsesToAnthropicRequest(medReq)
		require.NoError(t, err)
		require.Equal(t, 8192, medOut.MaxTokens)
		require.NotNil(t, medOut.Thinking)
		require.Equal(t, 4096, medOut.Thinking.BudgetTokens)

		// Explicit max_output_tokens keeps max_tokens unchanged and clamps
		// synthesized thinking budget so Anthropic's 1024 <= budget_tokens < max_tokens
		// constraint always holds (or sets thinking.type="disabled" when max_tokens <= 1024).
		explicitCases := []struct {
			name       string
			maxTokens  int
			effort     string
			wantType   string
			wantBudget int
			wantEffort string
		}{
			{
				name:       "explicit 8192 with max effort clamps to 4096",
				maxTokens:  8192,
				effort:     "max",
				wantType:   "enabled",
				wantBudget: 4096,
				wantEffort: "max",
			},
			{
				name:       "explicit 2048 with high effort clamps to 1024",
				maxTokens:  2048,
				effort:     "high",
				wantType:   "enabled",
				wantBudget: 1024,
				wantEffort: "high",
			},
			{
				name:       "explicit 1025 with high effort clamps to 1024",
				maxTokens:  1025,
				effort:     "high",
				wantType:   "enabled",
				wantBudget: 1024,
				wantEffort: "high",
			},
			{
				name:       "explicit 1024 with high effort disables thinking instead of sending invalid budget",
				maxTokens:  1024,
				effort:     "high",
				wantType:   "disabled",
				wantBudget: 0,
				wantEffort: "high",
			},
			{
				name:       "explicit 32 with high effort disables thinking instead of sending invalid budget",
				maxTokens:  32,
				effort:     "high",
				wantType:   "disabled",
				wantBudget: 0,
				wantEffort: "high",
			},
			{
				name:      "explicit 32 with none effort keeps thinking disabled",
				maxTokens: 32,
				effort:    "none",
				wantType:  "disabled",
			},
		}
		for _, tc := range explicitCases {
			limit := tc.maxTokens
			expReq := &ResponsesRequest{
				Model:           "kimi-k1.5",
				Input:           json.RawMessage(`"solve"`),
				MaxOutputTokens: &limit,
				Reasoning:       &ResponsesReasoning{Effort: tc.effort},
			}
			expOut, err := ResponsesToAnthropicRequest(expReq)
			require.NoError(t, err, tc.name)
			require.Equal(t, tc.maxTokens, expOut.MaxTokens, tc.name)
			if tc.wantEffort != "" {
				require.NotNil(t, expOut.OutputConfig, tc.name)
				require.Equal(t, tc.wantEffort, expOut.OutputConfig.Effort, tc.name)
			}
			require.NotNil(t, expOut.Thinking, tc.name)
			require.Equal(t, tc.wantType, expOut.Thinking.Type, tc.name)
			require.Equal(t, tc.wantBudget, expOut.Thinking.BudgetTokens, tc.name)
			if tc.wantType == "enabled" {
				require.GreaterOrEqual(t, expOut.Thinking.BudgetTokens, minAnthropicThinkingBudget, tc.name)
				require.Less(t, expOut.Thinking.BudgetTokens, expOut.MaxTokens, tc.name)
			}
		}
	})
}
