package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnthropicToResponses_ForcedWebSearchToolChoice(t *testing.T) {
	hostedTool := AnthropicTool{Type: "web_search_20250305", Name: "web_search"}
	hostedToolNewer := AnthropicTool{Type: "web_search_20260209", Name: "web_search"}
	hostedLookup := AnthropicTool{Type: "web_search_20250305", Name: "lookup"}
	clientWebSearch := AnthropicTool{Name: "web_search", Description: "Search docs", InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}
	clientRead := AnthropicTool{Name: "Read", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)}

	tests := []struct {
		name   string
		tools  []AnthropicTool
		choice string
		opts   *AnthropicToResponsesOptions
		want   string
	}{
		{
			name:   "hosted web search forced",
			tools:  []AnthropicTool{hostedTool},
			choice: `{"type":"tool","name":"web_search"}`,
			want:   `{"type":"web_search"}`,
		},
		{
			name:   "hosted web search beside function",
			tools:  []AnthropicTool{clientRead, hostedTool},
			choice: `{"type":"tool","name":"web_search"}`,
			want:   `{"type":"web_search"}`,
		},
		{
			name:   "newer hosted web search version",
			tools:  []AnthropicTool{hostedToolNewer},
			choice: `{"type":"tool","name":"web_search"}`,
			want:   `{"type":"web_search"}`,
		},
		{
			name:   "hosted under custom name",
			tools:  []AnthropicTool{hostedLookup},
			choice: `{"type":"tool","name":"lookup"}`,
			want:   `{"type":"web_search"}`,
		},
		{
			name:   "disable_parallel_tool_use",
			tools:  []AnthropicTool{hostedTool},
			choice: `{"type":"tool","name":"web_search","disable_parallel_tool_use":true}`,
			want:   `{"type":"web_search"}`,
		},
		{
			name:   "client function named web_search",
			tools:  []AnthropicTool{clientWebSearch},
			choice: `{"type":"tool","name":"web_search"}`,
			want:   `{"type":"function","name":"web_search"}`,
		},
		{
			name:   "client function after hosted wins as function",
			tools:  []AnthropicTool{hostedTool, clientWebSearch},
			choice: `{"type":"tool","name":"web_search"}`,
			want:   `{"type":"function","name":"web_search"}`,
		},
		{
			name:   "client function before hosted wins as function",
			tools:  []AnthropicTool{clientWebSearch, hostedTool},
			choice: `{"type":"tool","name":"web_search"}`,
			want:   `{"type":"function","name":"web_search"}`,
		},
		{
			name:   "FunctionToolChoiceOnly keeps function for Grok",
			tools:  []AnthropicTool{clientRead, hostedTool},
			choice: `{"type":"tool","name":"web_search"}`,
			opts:   &AnthropicToResponsesOptions{FunctionToolChoiceOnly: true},
			want:   `{"type":"function","name":"web_search"}`,
		},
		{
			name:   "other function forced",
			tools:  []AnthropicTool{clientRead, hostedTool},
			choice: `{"type":"tool","name":"Read"}`,
			want:   `{"type":"function","name":"Read"}`,
		},
		{
			name:   "auto",
			tools:  []AnthropicTool{hostedTool},
			choice: `{"type":"auto"}`,
			want:   `"auto"`,
		},
		{
			name:   "any",
			tools:  []AnthropicTool{hostedTool},
			choice: `{"type":"any"}`,
			want:   `"required"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &AnthropicRequest{
				Model:      "gpt-5.4",
				MaxTokens:  64,
				Messages:   []AnthropicMessage{{Role: "user", Content: json.RawMessage(`"search"`)}},
				Tools:      tt.tools,
				ToolChoice: json.RawMessage(tt.choice),
			}
			got, err := AnthropicToResponsesWithOptions(req, tt.opts)
			require.NoError(t, err)
			require.JSONEq(t, tt.want, string(got.ToolChoice))
		})
	}
}
