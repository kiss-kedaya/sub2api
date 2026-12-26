//go:build unit

package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnthropicAndVertexJSONRewritesPreserveLargeIntegers(t *testing.T) {
	const largeInt = "1234567890123456789"

	t.Run("StripEmptyTextBlocks", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"assistant","content":[{"type":"text","text":""},{"type":"tool_use","id":"toolu_1","name":"get_order","input":{"order_id":` + largeInt + `}}]}]}`)
		out := string(StripEmptyTextBlocks(body))
		require.NotContains(t, out, `"text":""`)
		require.Contains(t, out, largeInt)
	})

	t.Run("FilterThinkingBlocksForRetry", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","thinking":{"type":"enabled","budget_tokens":1024},"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"plan","signature":"stale"},{"type":"tool_use","id":"toolu_1","name":"get_order","input":{"order_id":` + largeInt + `}}]}]}`)
		out := string(FilterThinkingBlocksForRetry(body, "claude-sonnet-4-5"))
		require.NotContains(t, out, `"signature":"stale"`)
		require.Contains(t, out, largeInt)
	})

	t.Run("FilterSignatureSensitiveBlocksForRetry", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","thinking":{"type":"enabled","budget_tokens":1024},"tools":[{"name":"get_order","input_schema":{"type":"object","properties":{"order_id":{"type":"integer","maximum":` + largeInt + `}}}}],"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"plan","signature":"stale"},{"type":"tool_use","id":"toolu_1","name":"get_order","input":{"order_id":` + largeInt + `}}]}]}`)
		out := string(FilterSignatureSensitiveBlocksForRetry(body, "claude-sonnet-4-5"))
		require.Equal(t, 2, strings.Count(out, largeInt), out)
	})

	t.Run("filterThinkingBlocksDecoded", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","tools":[{"name":"get_order","input_schema":{"type":"object","properties":{"order_id":{"type":"integer","maximum":` + largeInt + `}}}}],"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"plan"},{"type":"tool_use","id":"toolu_1","name":"get_order","input":{"order_id":` + largeInt + `}}]}]}`)
		out := string(filterThinkingBlocksDecoded(body))
		require.Equal(t, 2, strings.Count(out, largeInt), out)
	})

	t.Run("FilterWebSearchHistoryBlocks", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"assistant","content":[{"type":"server_tool_use","id":"` + webSearchToolUseIDPrefix + `1","name":"web_search","input":{"query":"q"}},{"type":"tool_use","id":"toolu_1","name":"get_order","input":{"order_id":` + largeInt + `}}]}]}`)
		out := string(FilterWebSearchHistoryBlocks(body, "claude-sonnet-4-5"))
		require.NotContains(t, out, webSearchToolUseIDPrefix)
		require.Contains(t, out, largeInt)
	})

	t.Run("buildVertexAnthropicRequestBody", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":1024,"tools":[{"name":"get_order","input_schema":{"type":"object","properties":{"order_id":{"type":"integer","maximum":` + largeInt + `}}}}],"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"get_order","input":{"order_id":` + largeInt + `}}]}]}`)
		outBytes, err := buildVertexAnthropicRequestBody(body)
		require.NoError(t, err)
		out := string(outBytes)
		require.Equal(t, 2, strings.Count(out, largeInt), out)
		require.Contains(t, out, `"anthropic_version"`)
	})
}
