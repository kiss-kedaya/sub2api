package apicompat

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnthropicUsageMerge_PlaceholderZeroDeltaPreservesStartCache(t *testing.T) {
	var dst AnthropicUsage
	require.NoError(t, dst.UnmarshalJSON([]byte(`{"input_tokens":10,"output_tokens":0,"cache_creation_input_tokens":2000,"cache_read_input_tokens":8000,"cache_creation":{"ephemeral_5m_input_tokens":500,"ephemeral_1h_input_tokens":1500}}`)))

	var zeroDelta AnthropicUsage
	require.NoError(t, zeroDelta.UnmarshalJSON([]byte(`{"input_tokens":0,"output_tokens":25,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0}}`)))
	dst.Merge(zeroDelta)

	require.Equal(t, 10, dst.InputTokens)
	require.Equal(t, 25, dst.OutputTokens)
	require.Equal(t, 2000, dst.CacheCreationInputTokens)
	require.Equal(t, 8000, dst.CacheReadInputTokens)
	require.NotNil(t, dst.CacheCreation)
	require.NotNil(t, dst.CacheCreation.Ephemeral5mInputTokens)
	require.NotNil(t, dst.CacheCreation.Ephemeral1hInputTokens)
	require.Equal(t, 500, *dst.CacheCreation.Ephemeral5mInputTokens)
	require.Equal(t, 1500, *dst.CacheCreation.Ephemeral1hInputTokens)

	var authDelta AnthropicUsage
	require.NoError(t, authDelta.UnmarshalJSON([]byte(`{"input_tokens":0,"output_tokens":30,"cache_creation_input_tokens":0,"cache_read_input_tokens":10000}`)))
	dst.Merge(authDelta)

	require.Equal(t, 0, dst.InputTokens)
	require.Equal(t, 30, dst.OutputTokens)
	require.Equal(t, 0, dst.CacheCreationInputTokens)
	require.Equal(t, 10000, dst.CacheReadInputTokens)
	require.Nil(t, dst.CacheCreation)
}
