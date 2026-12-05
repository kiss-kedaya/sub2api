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
		{model: "deepseek-v4-pro", want: 8192},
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

		// Explicit max_output_tokens leaves existing budget synthesis behavior unchanged.
		explicit := 8192
		expReq := &ResponsesRequest{
			Model:           "kimi-k1.5",
			Input:           json.RawMessage(`"solve"`),
			MaxOutputTokens: &explicit,
			Reasoning:       &ResponsesReasoning{Effort: "max"},
		}
		expOut, err := ResponsesToAnthropicRequest(expReq)
		require.NoError(t, err)
		require.Equal(t, 8192, expOut.MaxTokens)
		require.NotNil(t, expOut.Thinking)
		require.Equal(t, 32768, expOut.Thinking.BudgetTokens)
	})
}
