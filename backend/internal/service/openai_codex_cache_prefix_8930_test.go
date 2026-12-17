//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexGPT62CachePrefixPreservesClientGuidance(t *testing.T) {
	for _, model := range []string{"gpt-6.2-sol", "gpt-6.2-astra"} {
		t.Run(model, func(t *testing.T) {
			input := []any{
				map[string]any{"type": "message", "role": "system", "content": "stable first"},
				map[string]any{"type": "message", "role": "user", "content": "turn one"},
				map[string]any{"type": "message", "role": "developer", "content": "later guidance"},
			}
			body := map[string]any{"model": model, "input": input, "instructions": "  just this turn  "}
			require.NoError(t, applyCodexOAuthTransform(body, true, false).Error)
			require.Equal(t, "  just this turn  ", body["instructions"])
			items := mustType[[]any](t, body["input"])
			require.Len(t, items, 3)
			require.Equal(t, "developer", mustType[map[string]any](t, items[0])["role"])
			require.Equal(t, "stable first", extractTextFromContent(mustType[map[string]any](t, items[0])["content"]))
			require.Equal(t, "turn one", extractTextFromContent(mustType[map[string]any](t, items[1])["content"]))
			require.Equal(t, "later guidance", extractTextFromContent(mustType[map[string]any](t, items[2])["content"]))
		})
	}
}

func TestCodexGPT62CachePrefixDefaultAndContinuation(t *testing.T) {
	const model = "gpt-6.2-sol"
	body := map[string]any{"model": model, "input": "hello"}
	require.NoError(t, applyCodexOAuthTransform(body, true, false).Error)
	require.Empty(t, body["instructions"])
	items := mustType[[]any](t, body["input"])
	require.Len(t, items, 2)
	require.Equal(t, "developer", mustType[map[string]any](t, items[0])["role"])
	require.Equal(t, defaultCodexSynthInstructions(model), extractTextFromContent(mustType[map[string]any](t, items[0])["content"]))
	require.NoError(t, applyCodexOAuthTransform(body, true, false).Error)
	require.Len(t, body["input"], 2)

	caller := map[string]any{"model": model, "input": []any{map[string]any{"role": "developer", "content": "caller prefix"}}}
	require.NoError(t, applyCodexOAuthTransform(caller, false, false).Error)
	callerItems := mustType[[]any](t, caller["input"])
	require.Len(t, callerItems, 1)
	require.Equal(t, "caller prefix", extractTextFromContent(mustType[map[string]any](t, callerItems[0])["content"]))
	require.Empty(t, caller["instructions"])

	continuation := map[string]any{"model": model, "input": "follow up", "previous_response_id": "resp_fixture"}
	require.NoError(t, applyCodexOAuthTransform(continuation, false, false).Error)
	require.Len(t, continuation["input"], 1)
	require.Equal(t, "resp_fixture", continuation["previous_response_id"])
}

func TestCodexGPT63AndMetadataCachePrefix(t *testing.T) {
	const model = "gpt-6.3-astra"
	update := map[string]any{"type": "configuration_update", "reasoning": map[string]any{"effort": "high"}}
	addTools := map[string]any{"type": "additional_tools", "tools": []any{}}
	user := map[string]any{"type": "message", "role": "user", "content": "hi"}

	t.Run("user after leading metadata inserts developer prefix after metadata", func(t *testing.T) {
		body := map[string]any{"model": model, "input": []any{addTools, update, user}}
		res := applyCodexOAuthTransform(body, false, false)
		require.NoError(t, res.Error)
		require.Equal(t, "", body["instructions"])
		items := mustType[[]any](t, body["input"])
		require.Len(t, items, 4)
		require.Equal(t, "additional_tools", mustType[map[string]any](t, items[0])["type"])
		require.Equal(t, "configuration_update", mustType[map[string]any](t, items[1])["type"])
		require.Equal(t, "developer", mustType[map[string]any](t, items[2])["role"])
		require.Equal(t, defaultCodexSynthInstructions(model), extractTextFromContent(mustType[map[string]any](t, items[2])["content"]))
		require.Equal(t, "user", mustType[map[string]any](t, items[3])["role"])
	})

	t.Run("client developer or system after leading metadata is preserved without duplicate default", func(t *testing.T) {
		for _, role := range []string{"developer", "system"} {
			body := map[string]any{
				"model": model,
				"input": []any{
					update,
					map[string]any{"type": "message", "role": role, "content": "client base"},
					user,
				},
			}
			res := applyCodexOAuthTransform(body, false, false)
			require.NoError(t, res.Error)
			require.Equal(t, "", body["instructions"])
			items := mustType[[]any](t, body["input"])
			require.Len(t, items, 3)
			require.Equal(t, "configuration_update", mustType[map[string]any](t, items[0])["type"])
			require.Equal(t, "developer", mustType[map[string]any](t, items[1])["role"])
			require.Equal(t, "client base", extractTextFromContent(mustType[map[string]any](t, items[1])["content"]))
			require.Equal(t, "user", mustType[map[string]any](t, items[2])["role"])
		}
	})

	t.Run("mid-turn system after user rewrites to developer and inserts default prefix", func(t *testing.T) {
		body := map[string]any{
			"model": model,
			"input": []any{
				map[string]any{"role": "user", "content": "hi"},
				map[string]any{"role": "system", "content": "mid reminder"},
			},
		}
		res := applyCodexOAuthTransform(body, false, false)
		require.NoError(t, res.Error)
		require.Equal(t, "", body["instructions"])
		items := mustType[[]any](t, body["input"])
		require.Len(t, items, 3)
		require.Equal(t, "developer", mustType[map[string]any](t, items[0])["role"])
		require.Equal(t, defaultCodexSynthInstructions(model), extractTextFromContent(mustType[map[string]any](t, items[0])["content"]))
		require.Equal(t, "user", mustType[map[string]any](t, items[1])["role"])
		require.Equal(t, "developer", mustType[map[string]any](t, items[2])["role"])
		require.Equal(t, "mid reminder", extractTextFromContent(mustType[map[string]any](t, items[2])["content"]))
	})

	t.Run("previous_response_id continuation skips developer prefix insertion", func(t *testing.T) {
		body := map[string]any{"model": model, "input": "follow up", "previous_response_id": "resp_prev"}
		res := applyCodexOAuthTransform(body, false, false)
		require.NoError(t, res.Error)
		require.Equal(t, "", body["instructions"])
		items := mustType[[]any](t, body["input"])
		require.Len(t, items, 1)
		require.Equal(t, "user", mustType[map[string]any](t, items[0])["role"])
	})
}

func TestCodexGPT62CachePrefixKeepsLegacyAndTemplateTurnSemantics(t *testing.T) {
	legacy := map[string]any{"model": "gpt-6.1-sol", "input": "hello"}
	require.NoError(t, applyCodexOAuthTransform(legacy, true, false).Error)
	require.Equal(t, defaultCodexSynthInstructions("gpt-6.1-sol"), legacy["instructions"])

	stable := map[string]any{"model": "gpt-6.2-astra", "input": []any{map[string]any{"role": "user", "content": "hello"}}}
	changed, err := applyForcedCodexInstructionsTemplate(stable, "stable server guidance", forcedCodexInstructionsTemplateData{})
	require.NoError(t, err)
	require.True(t, changed)
	require.Empty(t, stable["instructions"])
	require.Equal(t, "stable server guidance", extractTextFromContent(mustType[map[string]any](t, mustType[[]any](t, stable["input"])[0])["content"]))
	turn := map[string]any{"model": "gpt-6.2-astra", "instructions": "only this turn", "input": []any{}}
	_, err = applyForcedCodexInstructionsTemplate(turn, "template: {{ .ExistingInstructions }}", forcedCodexInstructionsTemplateData{ExistingInstructions: "only this turn"})
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(mustType[string](t, turn["instructions"]), "only this turn"))
	require.Empty(t, turn["input"])
}

func TestForwardCodexGPT62CachePrefixOnWire(t *testing.T) {
	cases := []struct {
		name, body, instructions, firstDeveloper string
		passthrough, fieldExists                 bool
	}{
		{"provided prefix", "{\"model\":\"gpt-6.2-astra\",\"input\":[{\"type\":\"message\",\"role\":\"developer\",\"content\":[{\"type\":\"input_text\",\"text\":\"stable prefix\"}]},{\"type\":\"message\",\"role\":\"user\",\"content\":[{\"type\":\"input_text\",\"text\":\"hi\"}]}],\"stream\":true}", "", "stable prefix", false, true},
		{"default prefix", "{\"model\":\"gpt-6.2-astra\",\"input\":\"hi\",\"stream\":true}", "", defaultCodexSynthInstructions("gpt-6.2-astra"), false, true},
		{"gpt-6.3 default prefix", "{\"model\":\"gpt-6.3-astra\",\"input\":\"hi\",\"stream\":true}", "", defaultCodexSynthInstructions("gpt-6.3-astra"), false, true},
		{"turn-scoped instructions", "{\"model\":\"gpt-6.2-astra\",\"input\":[{\"type\":\"message\",\"role\":\"system\",\"content\":[{\"type\":\"input_text\",\"text\":\"client system\"}]},{\"type\":\"message\",\"role\":\"user\",\"content\":[{\"type\":\"input_text\",\"text\":\"hi\"}]}],\"instructions\":\"this turn only\",\"stream\":true}", "this turn only", "client system", false, true},
		{"passthrough keeps instructions absent", "{\"model\":\"gpt-6.2-astra\",\"input\":[{\"type\":\"message\",\"role\":\"developer\",\"content\":[{\"type\":\"input_text\",\"text\":\"stable prefix\"}]},{\"type\":\"message\",\"role\":\"user\",\"content\":[{\"type\":\"input_text\",\"text\":\"hi\"}]}],\"stream\":true}", "", "stable prefix", true, false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			s := newAstraOAuthSetup(t, tt.passthrough)
			expectedModel := gjson.Get(tt.body, "model").String()
			s.upstream.resp = &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(codexCompletedSSE("{\"id\":\"resp_8930\",\"model\":\"" + expectedModel + "\",\"output\":[],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}"))),
			}
			_, err := s.svc.Forward(context.Background(), s.c, s.account, []byte(tt.body))
			require.NoError(t, err)
			sent := gjson.ParseBytes(s.upstream.lastBody)
			require.Equal(t, expectedModel, sent.Get("model").String())
			require.Equal(t, tt.fieldExists, sent.Get("instructions").Exists())
			require.Equal(t, tt.instructions, sent.Get("instructions").String())
			items := sent.Get("input").Array()
			require.Len(t, items, 2)
			require.Equal(t, "developer", items[0].Get("role").String())
			require.Equal(t, tt.firstDeveloper, extractTextFromContent(items[0].Get("content").Value()))
			require.Equal(t, "user", items[len(items)-1].Get("role").String())
		})
	}
}
