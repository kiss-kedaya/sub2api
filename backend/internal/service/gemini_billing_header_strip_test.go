//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestConvertClaudeMessagesToGeminiGenerateContent_BillingHeader(t *testing.T) {
	const header = "x-anthropic-billing-header: cch=abc;"
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

	for _, tc := range []struct {
		name   string
		system any
		want   string
	}{
		{"header string", header, ""},
		{"header block only", []any{text(header)}, ""},
		{"mixed blocks", []any{text(header), text("first "), text(header), text(" second"), text(header)}, "first \n second"},
		{"multiline block", []any{text("first "), text(header + "\r\n second\n\nthird")}, "first \n second\n\nthird"},
		{"later header line", "keep\n" + header, "keep\n" + header},
		{"plain string", " plain ", "plain"},
		{"leading space", " " + header, header},
		{"different case", []any{text("X-anthropic-billing-header: value")}, "X-anthropic-billing-header: value"},
		{"missing separator space", "x-anthropic-billing-header:value", "x-anthropic-billing-header:value"},
		{"embedded header", []any{text("see " + header), nil, text(" "), text("last")}, "see " + header + "\nlast"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"system":   tc.system,
				"messages": []any{map[string]any{"role": "user", "content": header}},
			})
			require.NoError(t, err)
			out, err := convertClaudeMessagesToGeminiGenerateContent(body)
			require.NoError(t, err)

			var req map[string]any
			require.NoError(t, json.Unmarshal(out, &req))
			require.Equal(t, []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": header}}}}, req["contents"])
			if tc.want == "" {
				require.NotContains(t, req, "systemInstruction")
			} else {
				require.Equal(t, map[string]any{"parts": []any{map[string]any{"text": tc.want}}}, req["systemInstruction"])
			}
		})
	}
}

func TestBuildAntigravityCompatGeminiBody_LeavesBillingHeaderUntouched(t *testing.T) {
	const header = "x-anthropic-billing-header: cch=abc;"
	svc := &AntigravityGatewayService{}
	anth, err := apicompat.ResponsesToAnthropicRequest(&apicompat.ResponsesRequest{
		Model:        "gemini-2.5-flash",
		Instructions: header + "\nHello",
		Input:        json.RawMessage(`"hi"`),
	})
	require.NoError(t, err)
	body, err := json.Marshal(anth)
	require.NoError(t, err)

	wrapped, err := svc.buildAntigravityCompatGeminiBody(context.Background(), body, nil, "project-1", "gemini-2.5-flash")
	require.NoError(t, err)
	// Antigravity compat uses buildGeminiGenerateContent(body, nil), keeping billing header untouched on Gemini path.
	require.Equal(t, header+"\nHello", gjson.GetBytes(wrapped, "request.systemInstruction.parts.1.text").String())
}
