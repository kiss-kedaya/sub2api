package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsOnlyWebSearchToolInBody_LeavesClientCustomToolsUntouched(t *testing.T) {
	const schema = `{"type":"object","properties":{"query":{"type":"string"}}}`

	tests := []struct {
		name     string
		tool     string
		emulated bool
	}{
		{name: "client web_search with input_schema", tool: `{"name":"web_search","input_schema":` + schema + `}`, emulated: false},
		{name: "client web_search with null type", tool: `{"type":null,"name":"web_search","input_schema":` + schema + `}`, emulated: false},
		{name: "client web_search with custom type", tool: `{"type":"custom","name":"web_search","input_schema":` + schema + `}`, emulated: false},
		{name: "client web_search with nested custom input_schema", tool: `{"type":"custom","name":"web_search","custom":{"input_schema":` + schema + `}}`, emulated: false},
		{name: "client web_search with empty input_schema", tool: `{"name":"web_search","input_schema":{}}`, emulated: false},
		{name: "client google_search with input_schema", tool: `{"name":"google_search","input_schema":` + schema + `}`, emulated: false},
		{name: "built-in web_search_20250305", tool: `{"type":"web_search_20250305","name":"web_search"}`, emulated: true},
		{name: "built-in web_search_20250305 with input_schema", tool: `{"type":"web_search_20250305","name":"web_search","input_schema":` + schema + `}`, emulated: true},
		{name: "built-in google_search type", tool: `{"type":"google_search"}`, emulated: true},
		{name: "name only web_search", tool: `{"name":"web_search"}`, emulated: true},
		{name: "null input_schema still emulated", tool: `{"name":"web_search","input_schema":null}`, emulated: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"tools":[` + tt.tool + `]}`)
			require.Equal(t, tt.emulated, isOnlyWebSearchToolInBody(body))
		})
	}
}
