package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPromptCacheTTLBridges(t *testing.T) {
	t.Run("ResponsesToChat preserves prompt_cache_options only when opted in", func(t *testing.T) {
		req := &ResponsesRequest{
			Model:              "kimi-k2.5",
			Input:              json.RawMessage(`"hello"`),
			PromptCacheOptions: json.RawMessage(`{"mode":"implicit","ttl":"1h"}`),
		}
		plain, err := ResponsesToChatCompletionsRequestWithOptions(req, nil)
		require.NoError(t, err)
		require.Empty(t, plain.PromptCacheOptions)

		kimi, err := ResponsesToChatCompletionsRequestWithOptions(req, &ResponsesToChatOptions{
			PreservePromptCacheOptions: true,
		})
		require.NoError(t, err)
		require.JSONEq(t, `{"mode":"implicit","ttl":"1h"}`, string(kimi.PromptCacheOptions))
	})

	t.Run("AnthropicToResponses maps top-level and block-level TTL for Kimi", func(t *testing.T) {
		topReq := &AnthropicRequest{
			Model:        "kimi-k2.5",
			MaxTokens:    64,
			CacheControl: &AnthropicCacheControl{Type: "ephemeral", TTL: "1h"},
			Messages:     []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}
		plain, err := AnthropicToResponsesWithOptions(topReq, nil)
		require.NoError(t, err)
		require.Empty(t, plain.PromptCacheOptions)

		kimiTop, err := AnthropicToResponsesWithOptions(topReq, &AnthropicToResponsesOptions{
			PreservePromptCacheOptions: true,
		})
		require.NoError(t, err)
		require.JSONEq(t, `{"mode":"implicit","ttl":"1h"}`, string(kimiTop.PromptCacheOptions))

		blockReq := &AnthropicRequest{
			Model:     "kimi-k2.5",
			MaxTokens: 64,
			System:    json.RawMessage(`[{"type":"text","text":"sys","cache_control":{"type":"ephemeral","ttl":"1h"}}]`),
			Messages:  []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"hi"`)}},
		}
		kimiBlock, err := AnthropicToResponsesWithOptions(blockReq, &AnthropicToResponsesOptions{
			PreservePromptCacheOptions: true,
		})
		require.NoError(t, err)
		require.JSONEq(t, `{"mode":"implicit","ttl":"1h"}`, string(kimiBlock.PromptCacheOptions))
	})

	t.Run("AnthropicToChat maps prompt_cache_options and block-level TTL for Kimi", func(t *testing.T) {
		req := &AnthropicRequest{
			Model:     "kimi-k2.5",
			MaxTokens: 64,
			Messages: []AnthropicMessage{
				{
					Role:    "user",
					Content: json.RawMessage(`[{"type":"text","text":"hello","cache_control":{"type":"ephemeral","ttl":"1h"}}]`),
				},
			},
		}
		plain, err := AnthropicToChatCompletionsRequestWithOptions(req, nil)
		require.NoError(t, err)
		require.Empty(t, plain.PromptCacheOptions)

		kimi, err := AnthropicToChatCompletionsRequestWithOptions(req, &AnthropicToChatCompletionsOptions{
			PreservePromptCacheOptions: true,
		})
		require.NoError(t, err)
		require.JSONEq(t, `{"mode":"implicit","ttl":"1h"}`, string(kimi.PromptCacheOptions))
	})

	t.Run("ResponsesToAnthropic maps prompt_cache_options to top-level cache_control", func(t *testing.T) {
		req := &ResponsesRequest{
			Model:              "kimi-k2.5",
			Input:              json.RawMessage(`"hello"`),
			PromptCacheOptions: json.RawMessage(`{"mode":"implicit","ttl":"1h"}`),
		}
		plain, err := ResponsesToAnthropicRequestWithOptions(req, nil)
		require.NoError(t, err)
		require.Nil(t, plain.CacheControl)

		kimi, err := ResponsesToAnthropicRequestWithOptions(req, &ResponsesToAnthropicOptions{
			PreservePromptCacheOptions: true,
		})
		require.NoError(t, err)
		require.NotNil(t, kimi.CacheControl)
		require.Equal(t, "ephemeral", kimi.CacheControl.Type)
		require.Equal(t, "1h", kimi.CacheControl.TTL)

		marshaled, err := json.Marshal(kimi)
		require.NoError(t, err)
		require.Equal(t, "1h", gjson.GetBytes(marshaled, "cache_control.ttl").String())
	})
}
