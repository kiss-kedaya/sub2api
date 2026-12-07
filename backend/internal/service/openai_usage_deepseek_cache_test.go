//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIUsageDeepSeekPromptCacheHitTokensCountAsCacheRead(t *testing.T) {
	// DeepSeek usage 只有 prompt_cache_hit/miss_tokens
	usage, ok := openAIUsageFromGJSON(gjson.Parse(`{"prompt_tokens":100,"completion_tokens":5,"prompt_cache_hit_tokens":80,"prompt_cache_miss_tokens":20}`))
	require.True(t, ok)
	require.Equal(t, 100, usage.InputTokens)
	require.Equal(t, 80, usage.CacheReadInputTokens)

	// 同时返回 prompt_tokens_details.cached_tokens 时以嵌套字段为准（含显式 0）
	usage, ok = openAIUsageFromGJSON(gjson.Parse(`{"prompt_tokens":100,"completion_tokens":5,"prompt_cache_hit_tokens":80,"prompt_tokens_details":{"cached_tokens":64}}`))
	require.True(t, ok)
	require.Equal(t, 64, usage.CacheReadInputTokens)

	usage, ok = openAIUsageFromGJSON(gjson.Parse(`{"prompt_tokens":100,"completion_tokens":5,"prompt_cache_hit_tokens":80,"prompt_tokens_details":{"cached_tokens":0}}`))
	require.True(t, ok)
	require.Equal(t, 0, usage.CacheReadInputTokens)

	// input_tokens_details.cached_tokens 优先级高于 prompt_tokens_details.cached_tokens 与顶层字段
	usage, ok = openAIUsageFromGJSON(gjson.Parse(`{"input_tokens":100,"output_tokens":5,"prompt_cache_hit_tokens":80,"prompt_tokens_details":{"cached_tokens":64},"input_tokens_details":{"cached_tokens":42}}`))
	require.True(t, ok)
	require.Equal(t, 42, usage.CacheReadInputTokens)

	// 顶层 cached_tokens 保持原有行为并优先于 prompt_cache_hit_tokens
	usage, ok = openAIUsageFromGJSON(gjson.Parse(`{"prompt_tokens":50,"completion_tokens":5,"cached_tokens":30,"prompt_cache_hit_tokens":80}`))
	require.True(t, ok)
	require.Equal(t, 30, usage.CacheReadInputTokens)
}
