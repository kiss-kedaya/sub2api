package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMergeGeminiFrameWithoutParts_NilAndGuards(t *testing.T) {
	require.Nil(t, soleGeminiCandidate(nil))
	require.Nil(t, soleGeminiCandidate(map[string]any{}))
	require.Nil(t, soleGeminiCandidate(map[string]any{"candidates": []any{nil}}))
	require.Nil(t, soleGeminiCandidate(map[string]any{"candidates": []any{map[string]any{"index": float64(1)}}}))
	require.Nil(t, soleGeminiCandidate(map[string]any{"candidates": []any{map[string]any{}, map[string]any{"index": float64(1)}}}))

	// Must not panic on nil answer or nil frame.
	mergeGeminiFrameWithoutParts(nil, map[string]any{"candidates": []any{map[string]any{"finishReason": "MAX_TOKENS"}}})
	answer := map[string]any{
		"candidates": []any{
			map[string]any{
				"content":           map[string]any{"role": "model", "parts": []any{map[string]any{"text": "hi"}}},
				"groundingMetadata": map[string]any{"webSearchQueries": []any{"go"}},
			},
		},
	}
	mergeGeminiFrameWithoutParts(answer, nil)

	// Copies finishReason/finishMessage/safetyRatings without clobbering content or groundingMetadata.
	frame := map[string]any{
		"candidates": []any{
			map[string]any{
				"content":           map[string]any{},
				"groundingMetadata": map[string]any{"webSearchQueries": []any{"overwrite"}},
				"finishReason":      "SAFETY",
				"finishMessage":     "blocked",
				"safetyRatings":     []any{map[string]any{"blocked": true}},
			},
		},
	}
	mergeGeminiFrameWithoutParts(answer, frame)
	candidates, ok := answer["candidates"].([]any)
	require.True(t, ok)
	require.Len(t, candidates, 1)
	cand, ok := candidates[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "SAFETY", cand["finishReason"])
	require.Equal(t, "blocked", cand["finishMessage"])
	grounding, ok := cand["groundingMetadata"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, []any{"go"}, grounding["webSearchQueries"])
	content, ok := cand["content"].(map[string]any)
	require.True(t, ok)
	parts, ok := content["parts"].([]any)
	require.True(t, ok)
	require.Len(t, parts, 1)
}

func TestCollectGeminiSSEObserved_PreservesFinalFrameWithoutParts(t *testing.T) {
	sse := strings.Join([]string{
		`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial "}]}}]}}`,
		`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"answer"}]},"groundingMetadata":{"webSearchQueries":["q1"]}}]}}`,
		`data: {"response":{"candidates":[{"content":{},"finishReason":"SAFETY","finishMessage":"blocked","safetyRatings":[{"blocked":true}]}]}}`,
	}, "\n\n") + "\n\n"

	collected, _, _, err := collectGeminiSSEObservedWithContext(context.Background(), strings.NewReader(sse), true, nil)
	require.NoError(t, err)
	raw, err := json.Marshal(collected)
	require.NoError(t, err)

	require.Equal(t, "partial answer", gjson.GetBytes(raw, "candidates.0.content.parts.0.text").String())
	require.Equal(t, "SAFETY", gjson.GetBytes(raw, "candidates.0.finishReason").String())
	require.Equal(t, "blocked", gjson.GetBytes(raw, "candidates.0.finishMessage").String())
	require.True(t, gjson.GetBytes(raw, "candidates.0.safetyRatings.0.blocked").Bool())
	require.Equal(t, "q1", gjson.GetBytes(raw, "candidates.0.groundingMetadata.webSearchQueries.0").String())
}

func TestAntigravityNonStreamingFinalFrameWithoutParts(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		model        = "gemini-2.5-flash"
		messagesBody = `{"model":"` + model + `","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`
		nativeBody   = `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
		textFrame    = `{"candidates":[{"content":{"role":"model","parts":[{"text":"partial "}]}}]}`
		moreText     = `{"candidates":[{"content":{"role":"model","parts":[{"text":"answer"}]}}]}`
		maxTokens    = `{"candidates":[{"content":{"role":"model"},"finishReason":"MAX_TOKENS"}]}`
		safety       = `{"candidates":[{"content":{},"finishReason":"SAFETY","finishMessage":"blocked","safetyRatings":[{"blocked":true}]}]}`
	)

	account := newAntigravityCompatAccount(AccountTypeOAuth)
	account.Credentials["model_mapping"] = map[string]any{model: model}

	for _, tc := range []struct {
		name     string
		mode     string
		frames   []string
		wantPath string
		wantVal  string
	}{
		{name: "messages_max_tokens", mode: "messages", frames: []string{textFrame, moreText, maxTokens}, wantPath: "stop_reason", wantVal: `"max_tokens"`},
		{name: "native_max_tokens", mode: "native", frames: []string{textFrame, moreText, maxTokens}, wantPath: "candidates.0.finishReason", wantVal: `"MAX_TOKENS"`},
		{name: "native_safety", mode: "native", frames: []string{textFrame, moreText, safety}, wantPath: "candidates.0.finishReason", wantVal: `"SAFETY"`},
		{name: "native_safety_finish_message", mode: "native", frames: []string{textFrame, moreText, safety}, wantPath: "candidates.0.finishMessage", wantVal: `"blocked"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sse strings.Builder
			for _, f := range tc.frames {
				_, _ = sse.WriteString(`data: {"response":` + f + "}\n\n")
			}
			upstream := &queuedHTTPUpstreamStub{responses: []*http.Response{{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse.String())),
			}}}
			svc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, upstream)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			if tc.mode == "messages" {
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(messagesBody))
				_, err := svc.Forward(context.Background(), c, account, []byte(messagesBody), false)
				require.NoError(t, err)
				require.Equal(t, `["partial answer"]`, gjson.Get(rec.Body.String(), "content.#.text").Raw)
			} else {
				c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/"+model+":generateContent", strings.NewReader(nativeBody))
				_, err := svc.ForwardGemini(context.Background(), c, account, model, "generateContent", false, []byte(nativeBody), false)
				require.NoError(t, err)
				require.Equal(t, `"partial answer"`, gjson.Get(rec.Body.String(), "candidates.0.content.parts.0.text").Raw)
			}
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, tc.wantVal, gjson.Get(rec.Body.String(), tc.wantPath).Raw, rec.Body.String())
		})
	}
}
