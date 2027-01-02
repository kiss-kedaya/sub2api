package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
)

func mustRawJSON(t *testing.T, s string) json.RawMessage {
	t.Helper()
	return json.RawMessage(s)
}

func TestShouldAutoInjectPromptCacheKeyForCompat(t *testing.T) {
	require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-5.5"))
	require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-5.5-pro"))
	require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-5.4"))
	require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-5.4-mini"))
	require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-5.2"))
	require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-5.3"))
	require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-5.3-codex"))
	require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-5.3-codex-spark"))
	require.False(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-4o"))
}

func TestShouldAutoInjectPromptCacheKeyForCompat_GPT6AstraForms(t *testing.T) {
	for _, model := range []string{
		"gpt-6",
		"gpt-6-astra",
		"openai/gpt-6",
		"openai/gpt-6-astra",
		"OPENAI/GPT-6_ASTRA",
		"provider/gpt-6-astra",
	} {
		require.True(t, shouldAutoInjectPromptCacheKeyForCompat(model), model)
	}

	for _, model := range []string{
		"gpt-6-terra",
		"gpt-6.1",
		"gpt-6-astra-preview",
		"gpt-6-astra-unrelated-name",
		"gpt-6-astra-2026-09-01",
		"gpt-6-astra-2026-09-01-extra",
		"gpt-6-astra-v",
		"gpt-6-astra-v1.beta",
		"claude-sonnet-4-5",
		"gpt-4o",
	} {
		require.False(t, shouldAutoInjectPromptCacheKeyForCompat(model), model)
	}
}

func TestDeriveCompatPromptCacheKey_StableAcrossLaterTurns(t *testing.T) {
	base := &apicompat.ChatCompletionsRequest{
		Model: "gpt-5.4",
		Messages: []apicompat.ChatMessage{
			{Role: "system", Content: mustRawJSON(t, `"You are helpful."`)},
			{Role: "user", Content: mustRawJSON(t, `"Hello"`)},
		},
	}
	extended := &apicompat.ChatCompletionsRequest{
		Model: "gpt-5.4",
		Messages: []apicompat.ChatMessage{
			{Role: "system", Content: mustRawJSON(t, `"You are helpful."`)},
			{Role: "user", Content: mustRawJSON(t, `"Hello"`)},
			{Role: "assistant", Content: mustRawJSON(t, `"Hi there!"`)},
			{Role: "user", Content: mustRawJSON(t, `"How are you?"`)},
		},
	}

	k1 := deriveCompatPromptCacheKey(base, "gpt-5.4")
	k2 := deriveCompatPromptCacheKey(extended, "gpt-5.4")
	require.Equal(t, k1, k2, "cache key should be stable across later turns")
	require.NotEmpty(t, k1)
}

func TestDeriveCompatPromptCacheKey_DiffersAcrossSessions(t *testing.T) {
	req1 := &apicompat.ChatCompletionsRequest{
		Model: "gpt-5.4",
		Messages: []apicompat.ChatMessage{
			{Role: "user", Content: mustRawJSON(t, `"Question A"`)},
		},
	}
	req2 := &apicompat.ChatCompletionsRequest{
		Model: "gpt-5.4",
		Messages: []apicompat.ChatMessage{
			{Role: "user", Content: mustRawJSON(t, `"Question B"`)},
		},
	}

	k1 := deriveCompatPromptCacheKey(req1, "gpt-5.4")
	k2 := deriveCompatPromptCacheKey(req2, "gpt-5.4")
	require.NotEqual(t, k1, k2, "different first user messages should yield different keys")
}

func TestDeriveCompatPromptCacheKey_UsesResolvedSparkFamily(t *testing.T) {
	req := &apicompat.ChatCompletionsRequest{
		Model: "gpt-5.3-codex-spark",
		Messages: []apicompat.ChatMessage{
			{Role: "user", Content: mustRawJSON(t, `"Question A"`)},
		},
	}

	k1 := deriveCompatPromptCacheKey(req, "gpt-5.3-codex-spark")
	k2 := deriveCompatPromptCacheKey(req, " openai/gpt-5.3-codex-spark ")
	require.NotEmpty(t, k1)
	require.Equal(t, k1, k2, "resolved spark family should derive a stable compat cache key")
}

func TestDeriveAnthropicCacheControlPromptCacheKey_UsesCacheControlAnchors(t *testing.T) {
	base := &apicompat.AnthropicRequest{
		Model: "claude-sonnet-4-5",
		System: mustRawJSON(t, `[
			{"type":"text","text":"project instructions","cache_control":{"type":"ephemeral"}}
		]`),
		Messages: []apicompat.AnthropicMessage{
			{Role: "user", Content: mustRawJSON(t, `[
				{"type":"text","text":"repo anchor","cache_control":{"type":"ephemeral"}}
			]`)},
		},
	}
	extended := &apicompat.AnthropicRequest{
		Model:  base.Model,
		System: base.System,
		Messages: []apicompat.AnthropicMessage{
			base.Messages[0],
			{Role: "assistant", Content: mustRawJSON(t, `[{"type":"text","text":"Opened."}]`)},
			{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"Run tests"}]`)},
		},
	}

	k1 := deriveAnthropicCacheControlPromptCacheKey(base)
	k2 := deriveAnthropicCacheControlPromptCacheKey(extended)
	require.NotEmpty(t, k1)
	require.Equal(t, k1, k2)
	require.True(t, strings.HasPrefix(k1, "anthropic-cache-"))
	require.False(t, strings.HasPrefix(k1, compatPromptCacheKeyPrefix))
}

func TestGPT6SolLunaCompatCacheIdentity(t *testing.T) {
	for _, model := range []string{"gpt-6.1-sol", "openai/gpt-6.1-sol-max", "gpt-6-sol", "openai/gpt-6-luna", "gpt-6-sol-max"} {
		require.True(t, shouldAutoInjectPromptCacheKeyForCompat(model), model)
	}
	for _, model := range []string{"gpt-6.1-sol-preview", "gpt-6.1-solitude", "gpt-6-sol-preview", "gpt-6-solitude", "gpt-6-luna-preview"} {
		require.False(t, shouldAutoInjectPromptCacheKeyForCompat(model), model)
	}
}

func TestDeriveCompatPromptCacheKey_IgnoresMidConversationSystemAndToolChoice(t *testing.T) {
	turn1 := &apicompat.ChatCompletionsRequest{
		Model:      "gpt-5.4",
		ToolChoice: mustRawJSON(t, `"auto"`),
		Messages: []apicompat.ChatMessage{
			{Role: "system", Content: mustRawJSON(t, `"You are helpful."`)},
			{Role: "developer", Content: mustRawJSON(t, `"Follow repository rules."`)},
			{Role: "user", Content: mustRawJSON(t, `"Hello"`)},
		},
	}
	turn2 := &apicompat.ChatCompletionsRequest{
		Model:      "gpt-5.4",
		ToolChoice: mustRawJSON(t, `{"type":"function","function":{"name":"run_tool"}}`),
		Messages: []apicompat.ChatMessage{
			{Role: "system", Content: mustRawJSON(t, `"You are helpful."`)},
			{Role: "developer", Content: mustRawJSON(t, `"Follow repository rules."`)},
			{Role: "user", Content: mustRawJSON(t, `"Hello"`)},
			{Role: "assistant", Content: mustRawJSON(t, `"Hi!"`)},
			{Role: "system", Content: mustRawJSON(t, `"Mid-turn injected tool reminder"`)},
			{Role: "developer", Content: mustRawJSON(t, `"Another mid-turn reminder"`)},
			{Role: "user", Content: mustRawJSON(t, `"Next turn"`)},
		},
	}
	differentLeadingDev := &apicompat.ChatCompletionsRequest{
		Model: "gpt-5.4",
		Messages: []apicompat.ChatMessage{
			{Role: "system", Content: mustRawJSON(t, `"You are helpful."`)},
			{Role: "developer", Content: mustRawJSON(t, `"Different rules."`)},
			{Role: "user", Content: mustRawJSON(t, `"Hello"`)},
		},
	}

	k1 := deriveCompatPromptCacheKey(turn1, "gpt-5.4")
	k2 := deriveCompatPromptCacheKey(turn2, "gpt-5.4")
	kDiff := deriveCompatPromptCacheKey(differentLeadingDev, "gpt-5.4")
	require.NotEmpty(t, k1)
	require.Equal(t, k1, k2, "mid-conversation system/developer messages and volatile tool_choice must not churn prompt_cache_key")
	require.NotEqual(t, k1, kDiff, "leading system/developer prefix must still differentiate sessions")
}

func TestDeriveAnthropicCacheControlPromptCacheKey_SlidingBreakpointsStayStable(t *testing.T) {
	t.Run("no system cache_control with sliding trailing breakpoints", func(t *testing.T) {
		turn1 := &apicompat.AnthropicRequest{
			Model:  "gpt-6.2-sol",
			System: mustRawJSON(t, `"You are helpful."`),
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"initial question","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		turn2 := &apicompat.AnthropicRequest{
			Model:  turn1.Model,
			System: turn1.System,
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"initial question"}]`)},
				{Role: "assistant", Content: mustRawJSON(t, `[{"type":"text","text":"answer 1","cache_control":{"type":"ephemeral"}}]`)},
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"follow up 1","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		turn3 := &apicompat.AnthropicRequest{
			Model:  turn1.Model,
			System: turn1.System,
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `"initial question"`)},
				{Role: "assistant", Content: mustRawJSON(t, `"answer 1"`)},
				{Role: "user", Content: mustRawJSON(t, `"follow up 1"`)},
				{Role: "assistant", Content: mustRawJSON(t, `[{"type":"text","text":"answer 2","cache_control":{"type":"ephemeral"}}]`)},
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"follow up 2","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		differentConv := &apicompat.AnthropicRequest{
			Model:  turn1.Model,
			System: turn1.System,
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"other conversation","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		noCacheControl := &apicompat.AnthropicRequest{
			Model:  turn1.Model,
			System: turn1.System,
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `"initial question"`)},
			},
		}

		k1 := deriveAnthropicCacheControlPromptCacheKey(turn1)
		k2 := deriveAnthropicCacheControlPromptCacheKey(turn2)
		k3 := deriveAnthropicCacheControlPromptCacheKey(turn3)
		require.NotEmpty(t, k1)
		require.Equal(t, k1, k2, "sliding breakpoints off messages[0] and onto assistant/user tail must keep key stable")
		require.Equal(t, k1, k3, "subsequent sliding turns and string-normalized messages[0] must keep key stable")
		require.NotEqual(t, k1, deriveAnthropicCacheControlPromptCacheKey(differentConv))
		require.Empty(t, deriveAnthropicCacheControlPromptCacheKey(noCacheControl), "absence of cache_control must return empty to preserve digest fallback")
	})

	t.Run("system cache_control plus sliding assistant and user breakpoints", func(t *testing.T) {
		sys := mustRawJSON(t, `[{"type":"text","text":"repo instructions","cache_control":{"type":"ephemeral"}}]`)
		turn1 := &apicompat.AnthropicRequest{
			Model:  "gpt-6.2-sol",
			System: sys,
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"task 1","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		turn2 := &apicompat.AnthropicRequest{
			Model:  turn1.Model,
			System: sys,
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"task 1"}]`)},
				{Role: "assistant", Content: mustRawJSON(t, `[{"type":"text","text":"done 1","cache_control":{"type":"ephemeral"}}]`)},
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"task 2","cache_control":{"type":"ephemeral"}}]`)},
			},
		}

		k1 := deriveAnthropicCacheControlPromptCacheKey(turn1)
		k2 := deriveAnthropicCacheControlPromptCacheKey(turn2)
		require.NotEmpty(t, k1)
		require.Equal(t, k1, k2)
	})

	t.Run("distinct plain system prompts with identical first user message do not collide", func(t *testing.T) {
		reqA := &apicompat.AnthropicRequest{
			Model:  "gpt-6.2-sol",
			System: mustRawJSON(t, `"You are assistant A."`),
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		reqB := &apicompat.AnthropicRequest{
			Model:  "gpt-6.2-sol",
			System: mustRawJSON(t, `"You are assistant B."`),
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		kA := deriveAnthropicCacheControlPromptCacheKey(reqA)
		kB := deriveAnthropicCacheControlPromptCacheKey(reqB)
		require.NotEmpty(t, kA)
		require.NotEmpty(t, kB)
		require.NotEqual(t, kA, kB, "distinct plain system prompts must not share previous_response_id cache key")
	})

	t.Run("image-only first user message does not shift anchor to turn 2 text", func(t *testing.T) {
		sys := mustRawJSON(t, `[{"type":"text","text":"vision assistant","cache_control":{"type":"ephemeral"}}]`)
		turn1 := &apicompat.AnthropicRequest{
			Model:  "gpt-6.2-sol",
			System: sys,
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]`)},
			},
		}
		turn2 := &apicompat.AnthropicRequest{
			Model:  "gpt-6.2-sol",
			System: sys,
			Messages: []apicompat.AnthropicMessage{
				turn1.Messages[0],
				{Role: "assistant", Content: mustRawJSON(t, `[{"type":"text","text":"I see an image","cache_control":{"type":"ephemeral"}}]`)},
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"describe details","cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		require.Equal(t, deriveAnthropicCacheControlPromptCacheKey(turn1), deriveAnthropicCacheControlPromptCacheKey(turn2))
	})

	t.Run("plain system with image-only ephemeral first user returns empty to preserve digest fallback", func(t *testing.T) {
		imgA := &apicompat.AnthropicRequest{
			Model:  "gpt-6.2-sol",
			System: mustRawJSON(t, `"Describe the image."`),
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"},"cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		imgB := &apicompat.AnthropicRequest{
			Model:  "gpt-6.2-sol",
			System: mustRawJSON(t, `"Describe the image."`),
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"BBBB"},"cache_control":{"type":"ephemeral"}}]`)},
			},
		}
		require.Empty(t, deriveAnthropicCacheControlPromptCacheKey(imgA))
		require.Empty(t, deriveAnthropicCacheControlPromptCacheKey(imgB))
	})

	t.Run("unicode-escaped cache_control key is recognized", func(t *testing.T) {
		req := &apicompat.AnthropicRequest{
			Model: "gpt-6.2-sol",
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: mustRawJSON(t, `[{"type":"text","text":"escaped key","\u0063ache_control":{"type":"ephemeral"}}]`)},
			},
		}
		require.NotEmpty(t, deriveAnthropicCacheControlPromptCacheKey(req))
	})
}
