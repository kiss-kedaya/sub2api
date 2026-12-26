package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGeminiResponseToChatCompletionsPreservesCachedUsage(t *testing.T) {
	geminiResp := map[string]any{
		"candidates":    []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": "ok"}}}, "finishReason": "STOP"}},
		"usageMetadata": map[string]any{"promptTokenCount": 14435, "cachedContentTokenCount": 6299, "candidatesTokenCount": 6},
	}
	rawData, err := json.Marshal(geminiResp)
	require.NoError(t, err)
	out, usage, err := geminiResponseToChatCompletions(geminiResp, "gemini-test", rawData, nil)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 6299, usage.CacheReadInputTokens)
	require.Equal(t, 8136, usage.InputTokens)
	require.Equal(t, 6299, out.Usage.PromptTokensDetails.CachedTokens)
	require.Equal(t, 14435, out.Usage.PromptTokens)
}

func TestGeminiResponseToChatCompletionsPreservesInlineData(t *testing.T) {
	tests := []struct {
		name  string
		parts []any
		want  string
	}{
		{
			name: "image only",
			parts: []any{
				map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": "aW1hZ2U="}},
			},
			want: "![image](data:image/png;base64,aW1hZ2U=)",
		},
		{
			name: "text and image",
			parts: []any{
				map[string]any{"text": "rendered image:\n"},
				map[string]any{"inlineData": map[string]any{"mimeType": "image/webp", "data": "d2VicA=="}},
			},
			want: "rendered image:\n![image](data:image/webp;base64,d2VicA==)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			geminiResp := map[string]any{
				"candidates": []any{map[string]any{
					"content":      map[string]any{"parts": tt.parts},
					"finishReason": "STOP",
				}},
			}
			rawData, err := json.Marshal(geminiResp)
			require.NoError(t, err)

			got, _, err := geminiResponseToChatCompletions(geminiResp, "gemini-test", rawData, nil)
			require.NoError(t, err)
			require.Len(t, got.Choices, 1)

			var content string
			require.NoError(t, json.Unmarshal(got.Choices[0].Message.Content, &content))
			require.Equal(t, tt.want, content)
			require.Equal(t, "stop", got.Choices[0].FinishReason)
		})
	}
}

func TestGeminiResponseToChatCompletionsOmitsInvalidInlineData(t *testing.T) {
	tests := []struct {
		name       string
		inlineData map[string]any
	}{
		{
			name:       "unsupported MIME type",
			inlineData: map[string]any{"mimeType": "image/svg+xml", "data": "PHN2Zz48L3N2Zz4="},
		},
		{
			name:       "malformed MIME type",
			inlineData: map[string]any{"mimeType": "image/png; charset=utf-8", "data": "aW1hZ2U="},
		},
		{
			name:       "malformed base64",
			inlineData: map[string]any{"mimeType": "image/png", "data": "not-valid-base64!!!"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			geminiResp := map[string]any{
				"candidates": []any{map[string]any{
					"content":      map[string]any{"parts": []any{map[string]any{"text": "before"}, map[string]any{"inlineData": tt.inlineData}, map[string]any{"text": "after"}}},
					"finishReason": "STOP",
				}},
			}
			rawData, err := json.Marshal(geminiResp)
			require.NoError(t, err)

			got, _, err := geminiResponseToChatCompletions(geminiResp, "gemini-test", rawData, nil)
			require.NoError(t, err)

			var content string
			require.NoError(t, json.Unmarshal(got.Choices[0].Message.Content, &content))
			require.Equal(t, "beforeafter", content)
		})
	}
}

func TestConvertGeminiToClaudeMessageOmitsInlineDataForAnthropicMessages(t *testing.T) {
	geminiResp := map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"parts": []any{
				map[string]any{"text": "before"},
				map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": "aW1hZ2U="}},
				map[string]any{"functionCall": map[string]any{"name": "get_weather", "args": map[string]any{"city": "Paris"}}},
				map[string]any{"text": "after"},
			}},
			"finishReason": "STOP",
		}},
	}
	rawData, err := json.Marshal(geminiResp)
	require.NoError(t, err)

	withInlineData, _ := convertGeminiToClaudeMessage(geminiResp, "gemini-test", rawData, true)
	contentWithInlineData, ok := withInlineData["content"].([]any)
	require.True(t, ok)
	require.Len(t, contentWithInlineData, 4)
	require.Equal(t, map[string]any{"type": "text", "text": "before"}, contentWithInlineData[0])
	require.Equal(t, map[string]any{"type": "text", "text": "![image](data:image/png;base64,aW1hZ2U=)"}, contentWithInlineData[1])
	toolUse, ok := contentWithInlineData[2].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "tool_use", toolUse["type"])
	require.Equal(t, "get_weather", toolUse["name"])
	require.Equal(t, map[string]any{"type": "text", "text": "after"}, contentWithInlineData[3])

	withoutInlineData, _ := convertGeminiToClaudeMessage(geminiResp, "gemini-test", rawData, false)
	contentWithoutInlineData, ok := withoutInlineData["content"].([]any)
	require.True(t, ok)
	require.Len(t, contentWithoutInlineData, 3)
	require.Equal(t, map[string]any{"type": "text", "text": "before"}, contentWithoutInlineData[0])
	toolUseWithoutInlineData, ok := contentWithoutInlineData[1].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "tool_use", toolUseWithoutInlineData["type"])
	require.Equal(t, "get_weather", toolUseWithoutInlineData["name"])
	require.Equal(t, map[string]any{"type": "text", "text": "after"}, contentWithoutInlineData[2])
}

func TestGeminiResponseToChatCompletionsRetainsTextAndToolBehavior(t *testing.T) {
	geminiResp := map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"parts": []any{
				map[string]any{"text": "checking"},
				map[string]any{"functionCall": map[string]any{
					"name": "get_weather",
					"args": map[string]any{"city": "Paris"},
				}},
			}},
			"finishReason": "STOP",
		}},
	}
	rawData, err := json.Marshal(geminiResp)
	require.NoError(t, err)

	got, _, err := geminiResponseToChatCompletions(geminiResp, "gemini-test", rawData, nil)
	require.NoError(t, err)
	require.Len(t, got.Choices, 1)

	choice := got.Choices[0]
	var content string
	require.NoError(t, json.Unmarshal(choice.Message.Content, &content))
	require.Equal(t, "checking", content)
	require.Equal(t, "tool_calls", choice.FinishReason)
	require.Len(t, choice.Message.ToolCalls, 1)
	require.Equal(t, "get_weather", choice.Message.ToolCalls[0].Function.Name)
	require.JSONEq(t, `{"city":"Paris"}`, choice.Message.ToolCalls[0].Function.Arguments)
}

func TestGeminiResponseToChatCompletionsIsolatesThoughtsAndUsesChatCmplID(t *testing.T) {
	geminiResp := map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"parts": []any{
				map[string]any{"text": "internal chain of thought", "thought": true, "thoughtSignature": "sig_abc"},
				map[string]any{"text": "", "thought": true, "thoughtSignature": "sig_only"},
				map[string]any{"text": "Final answer."},
			}},
			"finishReason": "STOP",
		}},
		"usageMetadata": map[string]any{
			"promptTokenCount":     12,
			"candidatesTokenCount": 5,
			"thoughtsTokenCount":   8,
		},
	}
	rawData, err := json.Marshal(geminiResp)
	require.NoError(t, err)

	got, _, err := geminiResponseToChatCompletions(geminiResp, "gemini-4-carbon", rawData, nil)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(got.ID, "chatcmpl-"), "expected chatcmpl- ID, got %q", got.ID)
	require.Len(t, got.Choices, 1)

	var content string
	require.NoError(t, json.Unmarshal(got.Choices[0].Message.Content, &content))
	require.Equal(t, "Final answer.", content)
	require.Equal(t, "internal chain of thought", got.Choices[0].Message.ReasoningContent)

	claudeMsg, _ := convertGeminiToClaudeMessage(geminiResp, "gemini-4-carbon", rawData, false)
	blocks, ok := claudeMsg["content"].([]any)
	require.True(t, ok)
	require.Len(t, blocks, 2)
	require.Equal(t, map[string]any{"type": "thinking", "thinking": "internal chain of thought", "signature": "sig_abc"}, blocks[0])
	require.Equal(t, map[string]any{"type": "text", "text": "Final answer."}, blocks[1])
}

func TestGeminiChatCompletionsStreamingIsolatesThoughtsAndUsesChatCmplID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	sseBody := strings.Join([]string{
		`data: {"candidates":[{"content":{"parts":[{"text":"step 1 ","thought":true}],"role":"model"}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"text":"step 2","thought":true,"thoughtSignature":"sig_1"}],"role":"model"}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"text":"Hello "}],"role":"model"}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"text":"world!"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"thoughtsTokenCount":6}}`,
		``,
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}

	svc := &GeminiMessagesCompatService{}
	res, err := svc.handleChatCompletionsStreamingResponseFromGeminiWithIntervals(
		c, resp, time.Now(), "gemini-4-carbon", false, true, 0, 0,
	)
	require.NoError(t, err)
	require.NotNil(t, res)

	var reasoningBuf, contentBuf strings.Builder
	var chunkIDs []string
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			continue
		}
		var chunk struct {
			ID      string `json:"id"`
			Choices []struct {
				Delta struct {
					Content          *string `json:"content"`
					ReasoningContent *string `json:"reasoning_content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		require.NoError(t, json.Unmarshal([]byte(payload), &chunk))
		if chunk.ID != "" {
			chunkIDs = append(chunkIDs, chunk.ID)
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.ReasoningContent != nil {
				_, _ = reasoningBuf.WriteString(*ch.Delta.ReasoningContent)
			}
			if ch.Delta.Content != nil {
				_, _ = contentBuf.WriteString(*ch.Delta.Content)
			}
		}
	}

	require.NotEmpty(t, chunkIDs)
	for _, id := range chunkIDs {
		require.True(t, strings.HasPrefix(id, "chatcmpl-"), "expected chatcmpl- chunk ID, got %q", id)
	}
	require.Equal(t, "step 1 step 2", reasoningBuf.String())
	require.Equal(t, "Hello world!", contentBuf.String())
}

func TestGeminiMessagesStreamingIsolatesThoughts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	sseBody := strings.Join([]string{
		`data: {"candidates":[{"content":{"parts":[{"text":"let me think","thought":true,"thoughtSignature":"sig_x"}],"role":"model"}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"text":"Answer."}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"thoughtsTokenCount":4}}`,
		``,
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}

	svc := &GeminiMessagesCompatService{}
	res, err := svc.handleStreamingResponseWithIntervals(
		c, resp, time.Now(), "gemini-4-carbon", 0, 0,
	)
	require.NoError(t, err)
	require.NotNil(t, res)

	out := w.Body.String()
	require.Contains(t, out, `"thinking":"","type":"thinking"`)
	require.Contains(t, out, `"thinking":"let me think","type":"thinking_delta"`)
	require.Contains(t, out, `"signature":"sig_x","type":"signature_delta"`)
	require.Contains(t, out, `"text":"Answer.","type":"text_delta"`)
	require.NotContains(t, out, `"text":"let me think"`)
}

func TestCollectGeminiSSEKeepsThoughtsSeparateFromText(t *testing.T) {
	t.Run("unsigned thought", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`data: {"candidates":[{"content":{"parts":[{"text":"think A ","thought":true}],"role":"model"}}]}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"think B","thought":true}],"role":"model"}}]}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"Hello "}],"role":"model"}}]}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"world"}],"role":"model"},"finishReason":"STOP"}]}`,
			``,
		}, "\n")

		collected, _, _, err := collectGeminiSSEObservedWithLimits(context.Background(), strings.NewReader(sseBody), false, 0, 0, nil)
		require.NoError(t, err)

		raw, err := json.Marshal(collected)
		require.NoError(t, err)
		claudeMsg, _ := convertGeminiToClaudeMessage(collected, "gemini-4-carbon", raw, false)
		blocks, ok := claudeMsg["content"].([]any)
		require.True(t, ok)
		require.Len(t, blocks, 2)
		require.Equal(t, map[string]any{"type": "thinking", "thinking": "think A think B"}, blocks[0])
		require.Equal(t, map[string]any{"type": "text", "text": "Hello world"}, blocks[1])
	})

	t.Run("signed thought followed by answer retains thoughtSignature", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`data: {"candidates":[{"content":{"parts":[{"text":"think A ","thought":true}],"role":"model"}}]}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"think B","thought":true,"thoughtSignature":"sig_stream_1"}],"role":"model"}}]}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"Hello "}],"role":"model"}}]}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"world"}],"role":"model"},"finishReason":"STOP"}]}`,
			``,
		}, "\n")

		collected, _, _, err := collectGeminiSSEObservedWithLimits(context.Background(), strings.NewReader(sseBody), false, 0, 0, nil)
		require.NoError(t, err)

		parts := extractGeminiParts(collected)
		require.Len(t, parts, 2)
		require.Equal(t, map[string]any{
			"text":             "think A think B",
			"thought":          true,
			"thoughtSignature": "sig_stream_1",
		}, parts[0])
		require.Equal(t, map[string]any{"text": "Hello world"}, parts[1])

		raw, err := json.Marshal(collected)
		require.NoError(t, err)
		claudeMsg, _ := convertGeminiToClaudeMessage(collected, "gemini-4-carbon", raw, false)
		blocks, ok := claudeMsg["content"].([]any)
		require.True(t, ok)
		require.Len(t, blocks, 2)
		require.Equal(t, map[string]any{
			"type":      "thinking",
			"thinking":  "think A think B",
			"signature": "sig_stream_1",
		}, blocks[0])
		require.Equal(t, map[string]any{"type": "text", "text": "Hello world"}, blocks[1])
	})

	t.Run("signature-only trailing thought chunk retains thoughtSignature", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`data: {"candidates":[{"content":{"parts":[{"text":"deep thought","thought":true}],"role":"model"}}]}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"","thought":true,"thoughtSignature":"sig_tail_2"}],"role":"model"}}]}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"Final."}],"role":"model"},"finishReason":"STOP"}]}`,
			``,
		}, "\n")

		collected, _, _, err := collectGeminiSSEObservedWithLimits(context.Background(), strings.NewReader(sseBody), false, 0, 0, nil)
		require.NoError(t, err)

		raw, err := json.Marshal(collected)
		require.NoError(t, err)
		claudeMsg, _ := convertGeminiToClaudeMessage(collected, "gemini-4-carbon", raw, false)
		blocks, ok := claudeMsg["content"].([]any)
		require.True(t, ok)
		require.Len(t, blocks, 2)
		require.Equal(t, map[string]any{
			"type":      "thinking",
			"thinking":  "deep thought",
			"signature": "sig_tail_2",
		}, blocks[0])
		require.Equal(t, map[string]any{"type": "text", "text": "Final."}, blocks[1])
	})
}

func TestGeminiMessagesStreamingEmptyThoughtChunkDoesNotSplitToolUse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	sseBody := strings.Join([]string{
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"get_weather","args":"{\"city\":"}}],"role":"model"}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"text":"","thought":true,"thoughtSignature":"sig_mid"}],"role":"model"}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"get_weather","args":"{\"city\":\"Paris\"}"}}],"role":"model"},"finishReason":"STOP"}]}`,
		``,
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}

	svc := &GeminiMessagesCompatService{}
	res, err := svc.handleStreamingResponseWithIntervals(
		c, resp, time.Now(), "gemini-4-carbon", 0, 0,
	)
	require.NoError(t, err)
	require.NotNil(t, res)

	out := w.Body.String()
	require.Equal(t, 1, strings.Count(out, `"type":"tool_use"`), "empty thought chunk must not split an active tool_use block: %s", out)
	require.NotContains(t, out, `"type":"signature_delta"`)
}

func TestGeminiChatCompletionsStreamingDuplicateThoughtDoesNotSplitToolUse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	sseBody := strings.Join([]string{
		`data: {"candidates":[{"content":{"parts":[{"text":"plan","thought":true}],"role":"model"}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"get_weather","args":"{\"city\":"}}],"role":"model"}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"text":"plan","thought":true,"thoughtSignature":"sig_dup"}],"role":"model"}}]}`,
		``,
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"get_weather","args":"{\"city\":\"Paris\"}"}}],"role":"model"},"finishReason":"STOP"}]}`,
		``,
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}

	svc := &GeminiMessagesCompatService{}
	res, err := svc.handleChatCompletionsStreamingResponseFromGeminiWithIntervals(
		c, resp, time.Now(), "gemini-4-carbon", false, true, 0, 0,
	)
	require.NoError(t, err)
	require.NotNil(t, res)

	var toolStarts int
	var argsBuf strings.Builder
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		if payload == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		require.NoError(t, json.Unmarshal([]byte(payload), &chunk))
		for _, ch := range chunk.Choices {
			for _, tc := range ch.Delta.ToolCalls {
				if tc.ID != "" {
					toolStarts++
				}
				_, _ = argsBuf.WriteString(tc.Function.Arguments)
			}
		}
	}

	require.Equal(t, 1, toolStarts, "zero-delta thought chunk must not split an active tool_use block")
	require.JSONEq(t, `{"city":"Paris"}`, argsBuf.String())
}

func TestConvertClaudeMessagesToGeminiGenerateContent_PreservesAssistantThinkingHistory(t *testing.T) {
	// Round-trip: Gemini response -> Claude assistant message -> next-turn Gemini request.
	geminiResp := map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"parts": []any{
				map[string]any{"text": "step 1 analysis", "thought": true, "thoughtSignature": "sig_rt_1"},
				map[string]any{"text": "Here is the answer."},
			}},
			"finishReason": "STOP",
		}},
	}
	rawResp, err := json.Marshal(geminiResp)
	require.NoError(t, err)

	claudeAssistantMsg, _ := convertGeminiToClaudeMessage(geminiResp, "gemini-4-carbon", rawResp, false)
	assistantBlocks, ok := claudeAssistantMsg["content"].([]any)
	require.True(t, ok)
	// Also append an unsigned thinking block and an empty thinking block to cover both edge cases.
	assistantBlocks = append(assistantBlocks,
		map[string]any{"type": "thinking", "thinking": "unsigned thought"},
		map[string]any{"type": "thinking", "thinking": ""},
		map[string]any{"type": "thinking", "thinking": "   ", "signature": "ignored_empty"},
	)

	claudeReq := map[string]any{
		"model":      "gemini-4-carbon",
		"max_tokens": 128,
		"messages": []any{
			map[string]any{"role": "user", "content": "Explain why."},
			map[string]any{"role": "assistant", "content": assistantBlocks},
			map[string]any{"role": "user", "content": "Follow-up question."},
		},
	}
	reqBytes, err := json.Marshal(claudeReq)
	require.NoError(t, err)

	outBytes, err := convertClaudeMessagesToGeminiGenerateContent(reqBytes)
	require.NoError(t, err)

	var out map[string]any
	require.NoError(t, json.Unmarshal(outBytes, &out))

	contents, ok := out["contents"].([]any)
	require.True(t, ok)
	require.Len(t, contents, 3)

	modelTurn, ok := contents[1].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "model", modelTurn["role"])

	parts, ok := modelTurn["parts"].([]any)
	require.True(t, ok)
	require.Len(t, parts, 3)
	require.Equal(t, map[string]any{
		"text":             "step 1 analysis",
		"thought":          true,
		"thoughtSignature": "sig_rt_1",
	}, parts[0])
	require.Equal(t, map[string]any{
		"text": "Here is the answer.",
	}, parts[1])
	require.Equal(t, map[string]any{
		"text":    "unsigned thought",
		"thought": true,
	}, parts[2])
}
