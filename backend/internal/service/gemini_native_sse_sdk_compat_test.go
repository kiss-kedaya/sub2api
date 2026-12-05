package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Exact replicas of the 4 official Google Gemini SDK SSE stream parsers:
//   1. google.golang.org/genai       (googleapis/go-genai api_client.go)
//   2. google-genai                  (googleapis/python-genai _api_client.py)
//   3. @google/genai                 (googleapis/js-genai src/_api_client.ts)
//   4. @google/generative-ai (legacy)(google-gemini/generative-ai-js stream-reader.ts)
// ---------------------------------------------------------------------------

type parsedGeminiSDKStream struct {
	chunks       []map[string]any
	text         string
	finishReason string
	promptTokens int
	candTokens   int
}

func summarizeGeminiSDKChunks(chunks []map[string]any) parsedGeminiSDKStream {
	out := parsedGeminiSDKStream{chunks: chunks}
	var sb strings.Builder
	for _, chunk := range chunks {
		if cands, ok := chunk["candidates"].([]any); ok && len(cands) > 0 {
			if cand, ok := cands[0].(map[string]any); ok {
				if fr, ok := cand["finishReason"].(string); ok && fr != "" {
					out.finishReason = fr
				}
				if content, ok := cand["content"].(map[string]any); ok {
					if parts, ok := content["parts"].([]any); ok {
						for _, p := range parts {
							if part, ok := p.(map[string]any); ok {
								if thought, _ := part["thought"].(bool); thought {
									continue
								}
								if txt, ok := part["text"].(string); ok {
									_, _ = sb.WriteString(txt)
								}
							}
						}
					}
				}
			}
		}
		if um, ok := chunk["usageMetadata"].(map[string]any); ok {
			if v, ok := um["promptTokenCount"].(float64); ok {
				out.promptTokens = int(v)
			}
			if v, ok := um["candidatesTokenCount"].(float64); ok {
				out.candTokens = int(v)
			}
		}
	}
	out.text = sb.String()
	return out
}

// 1. Replica of googleapis/go-genai api_client.go: scan() + iterateResponseStream().
func goGenAIDropCR(data []byte) []byte {
	if len(data) > 0 && data[len(data)-1] == '\r' {
		return data[0 : len(data)-1]
	}
	return data
}

func goGenAIScan(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.Index(data, []byte("\n\n")); i >= 0 {
		return i + 2, goGenAIDropCR(data[0:i]), nil
	}
	if i := bytes.Index(data, []byte("\r\n\r\n")); i >= 0 {
		return i + 4, goGenAIDropCR(data[0:i]), nil
	}
	if atEOF {
		return len(data), goGenAIDropCR(data), nil
	}
	return 0, nil, nil
}

func parseWithGoGenAISDK(raw string) (parsedGeminiSDKStream, error) {
	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Split(goGenAIScan)
	var chunks []map[string]any
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		prefix, data, _ := bytes.Cut(line, []byte(":"))
		switch string(prefix) {
		case "data":
			respRaw := make(map[string]any)
			if err := json.Unmarshal(data, &respRaw); err != nil {
				return parsedGeminiSDKStream{}, fmt.Errorf("iterateResponseStream: error unmarshalling data %s:%s. error: %w", string(prefix), string(data), err)
			}
			if respRaw["error"] != nil {
				return parsedGeminiSDKStream{}, fmt.Errorf("iterateResponseStream: api error: %v", respRaw["error"])
			}
			chunks = append(chunks, respRaw)
		default:
			var respWithError struct {
				ErrorInfo map[string]any `json:"error,omitempty"`
			}
			if err := json.Unmarshal(line, &respWithError); err != nil || respWithError.ErrorInfo == nil {
				return parsedGeminiSDKStream{}, fmt.Errorf("iterateResponseStream: invalid stream chunk: %s:%s", string(prefix), string(data))
			}
			return parsedGeminiSDKStream{}, fmt.Errorf("iterateResponseStream: api error: %v", respWithError.ErrorInfo)
		}
	}
	if err := scanner.Err(); err != nil {
		return parsedGeminiSDKStream{}, err
	}
	return summarizeGeminiSDKChunks(chunks), nil
}

// 2. Replica of googleapis/python-genai _api_client.py: _SseLineDecoder +
// _RawJsonLineBuffer + _iter_response_stream + _load_json_from_response.
func pythonGenAISplitSSELines(raw string) []string {
	var lines []string
	var cur strings.Builder
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '\r':
			lines = append(lines, cur.String())
			cur.Reset()
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i++
			}
		case '\n':
			lines = append(lines, cur.String())
			cur.Reset()
		default:
			_ = cur.WriteByte(raw[i])
		}
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

type pythonRawJSONLineBuffer struct {
	lines    []string
	depth    int
	inString bool
	escaped  bool
}

func (b *pythonRawJSONLineBuffer) addLine(line string) (string, bool) {
	for i := 0; i < len(line); i++ {
		c := line[i]
		if b.inString {
			if b.escaped {
				b.escaped = false
			} else if c == '\\' {
				b.escaped = true
			} else if c == '"' {
				b.inString = false
			}
		} else {
			switch c {
			case '"':
				b.inString = true
			case '{':
				b.depth++
			case '}':
				b.depth--
			}
		}
	}
	b.lines = append(b.lines, line)
	if b.depth == 0 {
		return b.flush(), true
	}
	return "", false
}

func (b *pythonRawJSONLineBuffer) flush() string {
	chunk := strings.Join(b.lines, "")
	b.lines = nil
	b.depth = 0
	b.inString = false
	b.escaped = false
	return chunk
}

func parseWithPythonGenAISDK(raw string) (parsedGeminiSDKStream, error) {
	var rawBuf pythonRawJSONLineBuffer
	var dataBuf []string
	var rawChunks []string

	for _, line := range pythonGenAISplitSSELines(raw) {
		if line == "" {
			if len(dataBuf) > 0 {
				rawChunks = append(rawChunks, strings.Join(dataBuf, "\n"))
				dataBuf = nil
			}
			continue
		}
		if strings.HasPrefix(line, "data: ") {
			dataBuf = append(dataBuf, line[len("data: "):])
			continue
		}
		if chunk, ok := rawBuf.addLine(line); ok {
			rawChunks = append(rawChunks, chunk)
		}
	}
	if rem := rawBuf.flush(); rem != "" {
		rawChunks = append(rawChunks, rem)
	}
	if len(dataBuf) > 0 {
		rawChunks = append(rawChunks, strings.Join(dataBuf, "\n"))
	}

	chunks := make([]map[string]any, 0, len(rawChunks))
	for _, c := range rawChunks {
		var parsed map[string]any
		if err := json.Unmarshal([]byte(c), &parsed); err != nil {
			return parsedGeminiSDKStream{}, fmt.Errorf("UnknownApiResponseError: Failed to parse response as JSON. Raw response: %s", c)
		}
		chunks = append(chunks, parsed)
	}
	return summarizeGeminiSDKChunks(chunks), nil
}

// 3. Replica of googleapis/js-genai src/_api_client.ts: processStreamResponse().
func parseWithJSGenAISDK(raw string) (parsedGeminiSDKStream, error) {
	const dataPrefix = "data:"
	delimiters := []string{"\n\n", "\r\r", "\r\n\r\n"}
	buffer := raw
	var chunks []map[string]any

	for {
		delimIdx := -1
		delimLen := 0
		for _, d := range delimiters {
			idx := strings.Index(buffer, d)
			if idx != -1 && (delimIdx == -1 || idx < delimIdx) {
				delimIdx = idx
				delimLen = len(d)
			}
		}
		if delimIdx == -1 {
			break
		}
		eventString := buffer[:delimIdx]
		buffer = buffer[delimIdx+delimLen:]
		trimmedEvent := strings.TrimSpace(eventString)
		if strings.HasPrefix(trimmedEvent, dataPrefix) {
			processed := strings.TrimSpace(trimmedEvent[len(dataPrefix):])
			var parsed map[string]any
			if err := json.Unmarshal([]byte(processed), &parsed); err != nil {
				return parsedGeminiSDKStream{}, fmt.Errorf("js-genai JSON.parse failed on %q: %w", processed, err)
			}
			chunks = append(chunks, parsed)
		}
	}
	if strings.TrimSpace(buffer) != "" {
		return parsedGeminiSDKStream{}, fmt.Errorf("Incomplete JSON segment at the end: %q", buffer)
	}
	return summarizeGeminiSDKChunks(chunks), nil
}

// 4. Replica of google-gemini/generative-ai-js src/requests/stream-reader.ts:
// responseLineRE = /^data\: (.*)(?:\n\n|\r\r|\r\n\r\n)/ + getResponseStream() + aggregateResponses().
var legacyGeminiResponseLineRE = regexp.MustCompile(`^data: ([^\r\n]*)(?:\n\n|\r\r|\r\n\r\n)`)

func parseWithLegacyGenerativeAISDK(raw string) (parsedGeminiSDKStream, error) {
	currentText := raw
	var chunks []map[string]any
	for {
		loc := legacyGeminiResponseLineRE.FindStringSubmatchIndex(currentText)
		if loc == nil {
			break
		}
		jsonPayload := currentText[loc[2]:loc[3]]
		var parsed map[string]any
		if err := json.Unmarshal([]byte(jsonPayload), &parsed); err != nil {
			return parsedGeminiSDKStream{}, fmt.Errorf("Error parsing JSON response: %q: %w", jsonPayload, err)
		}
		chunks = append(chunks, parsed)
		currentText = currentText[loc[1]:]
	}
	if strings.TrimSpace(currentText) != "" {
		return parsedGeminiSDKStream{}, fmt.Errorf("Failed to parse stream: leftover=%q", currentText)
	}
	return summarizeGeminiSDKChunks(chunks), nil
}

func assertAllFourGoogleSDKsParseCleanly(t *testing.T, wire string, wantText, wantFinish string, wantPrompt, wantCand int) {
	t.Helper()
	parsers := []struct {
		name string
		fn   func(string) (parsedGeminiSDKStream, error)
	}{
		{"go-genai", parseWithGoGenAISDK},
		{"python-genai", parseWithPythonGenAISDK},
		{"js-genai", parseWithJSGenAISDK},
		{"legacy-generative-ai-js", parseWithLegacyGenerativeAISDK},
	}
	for _, p := range parsers {
		got, err := p.fn(wire)
		require.NoErrorf(t, err, "SDK %s failed to parse wire:\n%q", p.name, wire)
		require.Equalf(t, wantText, got.text, "SDK %s text mismatch", p.name)
		require.Equalf(t, wantFinish, got.finishReason, "SDK %s finishReason mismatch", p.name)
		require.Equalf(t, wantPrompt, got.promptTokens, "SDK %s promptTokenCount mismatch", p.name)
		require.Equalf(t, wantCand, got.candTokens, "SDK %s candidatesTokenCount mismatch", p.name)
	}
}

// Positive control: prove our SDK replicas reproduce the exact production bugs
// for comment lines (":\n\n") and bare blank lines ("\n\n"), while accepting
// geminiNativeSSEKeepaliveFrame ("data: {}\n\n").
func TestGeminiSDKParserReplicas_RejectCommentsAndBareBlankLinesAcceptEmptyObject(t *testing.T) {
	const realChunk = `data: {"candidates":[{"content":{"parts":[{"text":"ok"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}` + "\n\n"

	// SSE comment ":\n\n" crashes Go, Python, and legacy JS SDKs.
	commentStream := ":\n\n" + realChunk
	_, err := parseWithGoGenAISDK(commentStream)
	require.ErrorContains(t, err, "iterateResponseStream: invalid stream chunk: :")
	_, err = parseWithPythonGenAISDK(commentStream)
	require.ErrorContains(t, err, "UnknownApiResponseError")
	_, err = parseWithLegacyGenerativeAISDK(commentStream)
	require.ErrorContains(t, err, "Failed to parse stream")

	// Bare blank line "\n\n" breaks legacy @google/generative-ai because of ^data: anchor.
	blankLineStream := "\n\n" + realChunk
	_, err = parseWithLegacyGenerativeAISDK(blankLineStream)
	require.ErrorContains(t, err, "Failed to parse stream")

	// Empty JSON object "data: {}\n\n" passes ALL 4 official Google SDKs.
	keepaliveStream := geminiNativeSSEKeepaliveFrame + realChunk
	assertAllFourGoogleSDKsParseCleanly(t, keepaliveStream, "ok", "STOP", 5, 2)
}

func TestGeminiNativeStreaming_StripsCommentsAndPreservesFramingAcrossAllSDKs(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("ai_studio_passthrough_strips_comments_and_paired_blank_lines", func(t *testing.T) {
		upstream := strings.Join([]string{
			":",
			"",
			": keepalive",
			"",
			"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Hello\"}],\"role\":\"model\"}}]}",
			": mid-block comment must not split active event",
			"",
			":",
			"",
			"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\" world\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":12,\"candidatesTokenCount\":5}}",
			"",
			": trailing comment",
			"",
		}, "\n") + "\n"

		svc := &GeminiMessagesCompatService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream; charset=utf-8"}},
			Body:       io.NopCloser(strings.NewReader(upstream)),
		}
		res, err := svc.handleNativeStreamingResponse(c, resp, time.Now(), false, nil, "", nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 12, res.usage.InputTokens)
		require.Equal(t, 5, res.usage.OutputTokens)
		require.NotNil(t, res.firstTokenMs)

		wire := rec.Body.String()
		require.NotContains(t, wire, "\n:")
		require.False(t, strings.HasPrefix(wire, ":"))
		require.False(t, strings.HasPrefix(wire, "\n"))
		assertAllFourGoogleSDKsParseCleanly(t, wire, "Hello world", "STOP", 12, 5)
	})

	t.Run("ai_studio_crlf_interleaved_with_comment_heartbeat_normalizes_for_go_genai_single_buffer", func(t *testing.T) {
		// Regression for go-genai scan() checking "\n\n" before "\r\n\r\n":
		// nonterminal CRLF data -> CRLF comment heartbeat -> terminal CRLF data
		// must emit consistent LF framing so go-genai never merges event 1 with
		// the translated data: {} keepalive when read in one buffer.
		upstream := ": pre-ping\r\n\r\n" +
			"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"cr\"}],\"role\":\"model\"}}]}\r\n\r\n" +
			": mid-ping\r\n\r\n" +
			"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"lf\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":4,\"candidatesTokenCount\":2}}\r\n\r\n" +
			": trailing-ping\r\n\r\n"

		svc := &GeminiMessagesCompatService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(upstream)),
		}
		res, err := svc.handleNativeStreamingResponse(c, resp, time.Now(), false, nil, "", nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		wire := rec.Body.String()
		require.NotContains(t, wire, "\r\n", "CRLF framing must be normalized to LF for go-genai single-buffer scan()")
		require.True(t, strings.HasPrefix(wire, geminiNativeSSEKeepaliveFrame))
		require.Equal(t, 2, strings.Count(wire, geminiNativeSSEKeepaliveFrame), "expected pre-ping and mid-ping heartbeats, but no trailing heartbeat after STOP")
		assertAllFourGoogleSDKsParseCleanly(t, wire, "crlf", "STOP", 4, 2)
	})

	t.Run("oauth_unwrapped_stream_has_no_triple_newline_or_comments", func(t *testing.T) {
		upstream := ": keepalive\n\n" +
			"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"part1\"}],\"role\":\"model\"}}]}}\n\n" +
			":\n\n" +
			"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"part2\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":20,\"candidatesTokenCount\":7}}}\n\n"

		svc := &GeminiMessagesCompatService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(upstream)),
		}
		res, err := svc.handleNativeStreamingResponse(c, resp, time.Now(), true, nil, "", nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		wire := rec.Body.String()
		require.NotContains(t, wire, "\n\n\n")
		assertAllFourGoogleSDKsParseCleanly(t, wire, "part1part2", "STOP", 20, 7)
	})

	t.Run("event_error_preserved_when_comment_interleaves", func(t *testing.T) {
		const reqID = "20261205120000123456"
		upstream := "event: error\n" +
			": keepalive comment\n" +
			"data: {\"code\":500,\"status\":\"INTERNAL\",\"message\":\"upstream https://relay.internal.example/v1 failed (request id: " + reqID + ")\"}\n\n"

		svc := &GeminiMessagesCompatService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
		group := &Group{ID: 901, Platform: PlatformGemini, RedactUpstreamErrors: true}
		c.Set("api_key", &APIKey{ID: 901, Group: group})
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(upstream)),
		}
		res, err := svc.handleNativeStreamingResponse(c, resp, time.Now(), false, nil, "", nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)

		wire := rec.Body.String()
		require.True(t, strings.HasPrefix(wire, "event: error\ndata: "))
		require.NotContains(t, wire, ": keepalive comment")
		require.NotContains(t, wire, "relay.internal.example")
		require.NotContains(t, wire, reqID)
		require.NotContains(t, wire, "\n\n\n")
	})

	t.Run("event_error_redaction_survives_interleaved_metadata_and_custom_field", func(t *testing.T) {
		const reqID = "20261205120000999888"
		// Case A: SSE metadata id: 1 is stripped cleanly while preserving event: error redaction.
		upstreamWithMetadata := "event: error\n" +
			"id: 1\n" +
			"data: {\"code\":500,\"status\":\"INTERNAL\",\"message\":\"upstream https://relay.internal.example/v1 failed (request id: " + reqID + ")\"}\n\n"
		// Case B: Non-metadata custom line flushes pendingErrorHeader early; eventType=="error" must still redact.
		upstreamWithCustom := "event: error\n" +
			"x-trace: 1\n" +
			"data: {\"code\":500,\"status\":\"INTERNAL\",\"message\":\"upstream https://relay.internal.example/v1 failed (request id: " + reqID + ")\"}\n\n"

		for _, tc := range []struct {
			name       string
			upstream   string
			wantPrefix string
		}{
			{"metadata_id_stripped", upstreamWithMetadata, "event: error\ndata: "},
			{"custom_field_preserved_and_redacted", upstreamWithCustom, "event: error\nx-trace: 1\ndata: "},
		} {
			t.Run(tc.name, func(t *testing.T) {
				// Native Gemini streaming path
				{
					svc := &GeminiMessagesCompatService{}
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
					group := &Group{ID: 902, Platform: PlatformGemini, RedactUpstreamErrors: true}
					c.Set("api_key", &APIKey{ID: 902, Group: group})
					c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))

					resp := &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(tc.upstream)),
					}
					res, err := svc.handleNativeStreamingResponse(c, resp, time.Now(), false, nil, "", nil)
					require.NoError(t, err)
					require.NotNil(t, res)
					require.True(t, res.nonBillableUpstreamError)

					wire := rec.Body.String()
					require.True(t, strings.HasPrefix(wire, tc.wantPrefix), "wire=%q", wire)
					require.NotContains(t, wire, "id: 1")
					require.NotContains(t, wire, "relay.internal.example")
					require.NotContains(t, wire, reqID)
					require.NotContains(t, wire, "\n\n\n")
				}

				// Antigravity Gemini streaming path
				{
					svc := newAntigravityTestService(&config.Config{
						Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
					})
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
					group := &Group{ID: 903, Platform: PlatformAntigravity, RedactUpstreamErrors: true}
					c.Set("api_key", &APIKey{ID: 903, Group: group})
					c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))

					resp := &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(tc.upstream)),
					}
					res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
					require.NoError(t, err)
					require.NotNil(t, res)
					require.True(t, res.nonBillableUpstreamError)

					wire := rec.Body.String()
					require.True(t, strings.HasPrefix(wire, tc.wantPrefix), "wire=%q", wire)
					require.NotContains(t, wire, "id: 1")
					require.NotContains(t, wire, "relay.internal.example")
					require.NotContains(t, wire, reqID)
					require.NotContains(t, wire, "\n\n\n")
				}
			})
		}
	})

	t.Run("standalone_comment_translates_to_heartbeat_and_suppresses_after_prompt_block_or_finish", func(t *testing.T) {
		// Pre-TTFT comment translates to data: {}\n\n (proxy heartbeat), while
		// comments after promptFeedback.blockReason or finishReason are suppressed
		// so legacy @google/generative-ai's lastResponse stays the terminal chunk.
		blockedUpstream := ": pre-ttft ping\n\n" +
			"retry: 3000\n" +
			"id: 7\n" +
			"data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\"},\"usageMetadata\":{\"promptTokenCount\":10}}\n\n" +
			": trailing ping after block\n\n"

		svc := &GeminiMessagesCompatService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(blockedUpstream)),
		}
		res, err := svc.handleNativeStreamingResponse(c, resp, time.Now(), false, nil, "", nil)
		require.NoError(t, err)
		require.NotNil(t, res)

		wire := rec.Body.String()
		require.True(t, strings.HasPrefix(wire, geminiNativeSSEKeepaliveFrame), "pre-TTFT comment must translate to data: {} heartbeat: %q", wire)
		require.NotContains(t, wire, "retry: 3000")
		require.NotContains(t, wire, "id: 7")
		require.False(t, strings.HasSuffix(wire, geminiNativeSSEKeepaliveFrame), "must not emit synthetic data: {} after promptFeedback.blockReason: %q", wire)
		// Verify legacy SDK sees promptFeedback on the final chunk!
		legacyParsed, err := parseWithLegacyGenerativeAISDK(wire)
		require.NoError(t, err)
		require.Len(t, legacyParsed.chunks, 2)
		require.NotNil(t, legacyParsed.chunks[len(legacyParsed.chunks)-1]["promptFeedback"])

		// Same guarantee for Antigravity when keepaliveInterval==0.
		agSvc := newAntigravityTestService(&config.Config{
			Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
		})
		agRec := httptest.NewRecorder()
		agC, _ := gin.CreateTestContext(agRec)
		agC.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
		agResp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(blockedUpstream)),
		}
		_, err = agSvc.handleGeminiStreamingResponse(agC, agResp, time.Now())
		require.NoError(t, err)
		agWire := agRec.Body.String()
		require.True(t, strings.HasPrefix(agWire, geminiNativeSSEKeepaliveFrame), "antigravity keepaliveInterval=0 must translate standalone comment: %q", agWire)
		require.False(t, strings.HasSuffix(agWire, geminiNativeSSEKeepaliveFrame), "antigravity must not emit data: {} after promptFeedback.blockReason: %q", agWire)

		// Nested functionCall args mentioning promptFeedback/blockReason must NOT suppress keepalives.
		nestedUpstream := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"inspect\",\"args\":{\"promptFeedback\":{\"blockReason\":\"SAFETY\"}}}}],\"role\":\"model\"}}]}\n\n" +
			": mid-stream ping must survive nested strings\n\n" +
			"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"done\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":5,\"candidatesTokenCount\":1}}\n\n"
		nestedRec := httptest.NewRecorder()
		nestedC, _ := gin.CreateTestContext(nestedRec)
		nestedC.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
		nestedResp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(nestedUpstream)),
		}
		_, err = svc.handleNativeStreamingResponse(nestedC, nestedResp, time.Now(), false, nil, "", nil)
		require.NoError(t, err)
		require.Contains(t, nestedRec.Body.String(), geminiNativeSSEKeepaliveFrame, "nested promptFeedback/blockReason in functionCall args must not suppress subsequent heartbeats")
		assertAllFourGoogleSDKsParseCleanly(t, nestedRec.Body.String(), "done", "STOP", 5, 1)
	})

	t.Run("empty_json_keepalive_does_not_latch_first_token_ms", func(t *testing.T) {
		pr, pw := io.Pipe()
		firstRealSentAt := make(chan time.Time, 1)
		go func() {
			defer func() { _ = pw.Close() }()
			_, _ = io.WriteString(pw, "data: {}\n\n")
			time.Sleep(60 * time.Millisecond)
			firstRealSentAt <- time.Now()
			_, _ = io.WriteString(pw,
				"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"delayed\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":9,\"candidatesTokenCount\":3}}\n\n",
			)
		}()

		svc := &GeminiMessagesCompatService{}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
		start := time.Now()
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       pr,
		}
		res, err := svc.handleNativeStreamingResponse(c, resp, start, false, nil, "", nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.firstTokenMs)
		sentAt := <-firstRealSentAt
		minExpected := int(sentAt.Sub(start).Milliseconds()) - 5
		if minExpected < 0 {
			minExpected = 0
		}
		require.GreaterOrEqual(t, *res.firstTokenMs, minExpected, "data: {} keepalive must not prematurely latch firstTokenMs")
		assertAllFourGoogleSDKsParseCleanly(t, rec.Body.String(), "delayed", "STOP", 9, 3)
	})
}

func TestAntigravityGeminiStreaming_StripsCommentsAndEmitsSDKSafeKeepalive(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("strips_upstream_comments_and_extra_blank_lines_across_all_sdks", func(t *testing.T) {
		svc := newAntigravityTestService(&config.Config{
			Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
		})
		upstream := ":\n\n" +
			": keepalive\n\n" +
			"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Alpha\"}],\"role\":\"model\"}}]}}\n\n" +
			": mid-stream ping\n\n" +
			"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Beta\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":15,\"candidatesTokenCount\":6}}}\n\n" +
			":\n\n"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(upstream)),
		}
		res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 15, res.usage.InputTokens)
		require.Equal(t, 6, res.usage.OutputTokens)

		wire := rec.Body.String()
		require.NotContains(t, wire, ":\n")
		require.NotContains(t, wire, ": keepalive")
		require.NotContains(t, wire, "\n\n\n")
		assertAllFourGoogleSDKsParseCleanly(t, wire, "AlphaBeta", "STOP", 15, 6)
	})

	t.Run("emits_data_empty_object_keepalive_during_upstream_comment_wait_and_preserves_ttft", func(t *testing.T) {
		svc := newAntigravityTestService(&config.Config{
			Gateway: config.GatewayConfig{
				MaxLineSize:             defaultMaxLineSize,
				StreamKeepaliveInterval: 1,
			},
		})
		pr, pw := io.Pipe()
		allowToken := make(chan struct{})
		firstTokenSentAt := make(chan time.Time, 1)

		go func() {
			defer func() { _ = pw.Close() }()
			pingTicker := time.NewTicker(200 * time.Millisecond)
			defer pingTicker.Stop()
		waitLoop:
			for {
				select {
				case <-allowToken:
					break waitLoop
				case <-pingTicker.C:
					if _, err := io.WriteString(pw, ": PING\n\n"); err != nil {
						return
					}
				}
			}
			firstTokenSentAt <- time.Now()
			_, _ = io.WriteString(pw,
				"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ready\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":30,\"candidatesTokenCount\":9}}}\n\n",
			)
		}()

		c, rec := newFlushObservingGinContext()
		start := time.Now()
		type outMsg struct {
			res *antigravityStreamResult
			err error
		}
		done := make(chan outMsg, 1)
		go func() {
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       pr,
			}
			res, err := svc.handleGeminiStreamingResponse(c, resp, start)
			done <- outMsg{res: res, err: err}
		}()

		select {
		case chunk := <-rec.chunks:
			require.Equal(t, geminiNativeSSEKeepaliveFrame, chunk)
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for antigravity gemini data:{} keepalive")
		}
		close(allowToken)
		sentAt := <-firstTokenSentAt

		var out outMsg
		select {
		case out = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for handleGeminiStreamingResponse completion")
		}
		require.NoError(t, out.err)
		require.NotNil(t, out.res)
		require.NotNil(t, out.res.firstTokenMs)
		minExpected := int(sentAt.Sub(start).Milliseconds()) - 5
		if minExpected < 0 {
			minExpected = 0
		}
		require.GreaterOrEqual(t, *out.res.firstTokenMs, minExpected)

		wire := rec.bodyString()
		require.NotContains(t, wire, ": PING")
		require.NotContains(t, wire, ":\n\n")
		assertAllFourGoogleSDKsParseCleanly(t, wire, "ready", "STOP", 30, 9)
	})

	t.Run("gemini_interval_timeout_after_ctx_cancel_preserves_output_tokens", func(t *testing.T) {
		svc := newAntigravityTestService(&config.Config{
			Gateway: config.GatewayConfig{
				MaxLineSize:               defaultMaxLineSize,
				StreamDataIntervalTimeout: 1,
			},
		})
		c, rec := newFlushObservingGinContext()
		baseCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// Chunk 1 sends 1 line (no extra blank line): Err() call #1 is before chunk 1,
		// call #2 is the loop-top guard right before parking in select.
		syncCtx := newCountingCancelContext(baseCtx, 2)
		c.Request = c.Request.WithContext(syncCtx)

		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		go func() {
			_, _ = io.WriteString(pw, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello observed output tokens before silent timeout\"}]}}]}}\n")
		}()

		type outMsg struct {
			res *antigravityStreamResult
			err error
		}
		done := make(chan outMsg, 1)
		go func() {
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: pr}
			res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
			done <- outMsg{res: res, err: err}
		}()

		select {
		case chunk := <-rec.chunks:
			require.Contains(t, chunk, "hello observed output tokens")
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for first chunk flush")
		}
		select {
		case <-syncCtx.reached:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for loop-top guard before select")
		}
		cancel()

		select {
		case out := <-done:
			require.NoError(t, out.err, "ctx-canceled interval timeout must not emit stream_timeout error")
			require.NotNil(t, out.res)
			require.True(t, out.res.clientDisconnect)
			require.Greater(t, out.res.outputTokens, 0)
			require.NotContains(t, rec.bodyString(), "stream_timeout")
			require.GreaterOrEqual(t, syncCtx.errCalls.Load(), int32(3), "must exercise intervalCh branch after passing loop-top guard")
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for interval timeout disconnect return")
		}
	})

	t.Run("gemini_eof_after_ctx_cancel_preserves_output_tokens", func(t *testing.T) {
		svc := newAntigravityTestService(&config.Config{
			Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
		})
		c, rec := newFlushObservingGinContext()
		baseCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		syncCtx := newCountingCancelContext(baseCtx, 2)
		c.Request = c.Request.WithContext(syncCtx)

		pr, pw := io.Pipe()
		type outMsg struct {
			res *antigravityStreamResult
			err error
		}
		done := make(chan outMsg, 1)
		go func() {
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: pr}
			res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
			done <- outMsg{res: res, err: err}
		}()

		_, err := io.WriteString(pw, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"observed output before eof after cancel\"}]}}]}}\n")
		require.NoError(t, err)
		select {
		case chunk := <-rec.chunks:
			require.Contains(t, chunk, "observed output before eof")
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for first chunk flush")
		}
		select {
		case <-syncCtx.reached:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for loop-top guard before select")
		}
		cancel()
		_ = pw.Close()

		select {
		case out := <-done:
			require.NoError(t, out.err)
			require.NotNil(t, out.res)
			require.True(t, out.res.clientDisconnect)
			require.Greater(t, out.res.outputTokens, 0)
			require.GreaterOrEqual(t, syncCtx.errCalls.Load(), int32(3), "must exercise EOF branch after passing loop-top guard")
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for EOF disconnect return")
		}
	})

	t.Run("claude_eof_after_final_events_write_failure_preserves_output_tokens", func(t *testing.T) {
		svc := newAntigravityTestService(&config.Config{
			Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
		})
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		// Chunk 1 succeeds in a single cw.Write; finalEvents at EOF fails cw.Write.
		c.Writer = &antigravityFailingWriter{ResponseWriter: c.Writer, failAfter: 1}

		upstream := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"claude observed output before final write fails\"}]}}]}}\n\n"
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(upstream))}
		res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)
		require.Greater(t, res.outputTokens, 0)
	})

	t.Run("claude_completed_stream_not_marked_disconnected_if_ctx_cancels_after_final_write", func(t *testing.T) {
		svc := newAntigravityTestService(&config.Config{
			Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
		})
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
		// Cancel ctx right after finalEvents (2nd Write, containing message_stop) succeeds,
		// simulating a healthy client closing its socket immediately after receiving message_stop.
		c.Writer = &cancelOnWriteWriter{ResponseWriter: c.Writer, cancelAfterWrites: 2, cancel: cancel}

		upstream := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"complete response\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":4}}}\n\n"
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(upstream))}
		res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect, "stream whose finalEvents wrote cleanly must not be classified as disconnected")
		require.Equal(t, 4, res.usage.OutputTokens)
	})

	t.Run("claude_eof_empty_stream_after_ctx_cancel_skips_failover", func(t *testing.T) {
		svc := newAntigravityTestService(&config.Config{
			Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
		})
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		baseCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		syncCtx := newCountingCancelContext(baseCtx, 2)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(syncCtx)

		pr, pw := io.Pipe()
		type outMsg struct {
			res *antigravityStreamResult
			err error
		}
		done := make(chan outMsg, 1)
		go func() {
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: pr}
			res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
			done <- outMsg{res: res, err: err}
		}()

		_, err := io.WriteString(pw, ": ping\n")
		require.NoError(t, err)
		select {
		case <-syncCtx.reached:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for loop-top guard before select")
		}
		cancel()
		_ = pw.Close()

		select {
		case out := <-done:
			require.NoError(t, out.err, "canceled client must not trigger UpstreamFailoverError on empty EOF")
			require.NotNil(t, out.res)
			require.True(t, out.res.clientDisconnect)
			require.GreaterOrEqual(t, syncCtx.errCalls.Load(), int32(3), "must exercise empty EOF branch after passing loop-top guard")
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for claude empty EOF return")
		}
	})

	t.Run("claude_interval_timeout_after_ctx_cancel_preserves_output_tokens", func(t *testing.T) {
		svc := newAntigravityTestService(&config.Config{
			Gateway: config.GatewayConfig{
				MaxLineSize:               defaultMaxLineSize,
				StreamDataIntervalTimeout: 1,
			},
		})
		c, rec := newFlushObservingGinContext()
		baseCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		syncCtx := newCountingCancelContext(baseCtx, 2)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(syncCtx)

		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		go func() {
			_, _ = io.WriteString(pw, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"claude observed output before interval timeout\"}]}}]}}\n")
		}()

		type outMsg struct {
			res *antigravityStreamResult
			err error
		}
		done := make(chan outMsg, 1)
		go func() {
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: pr}
			res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
			done <- outMsg{res: res, err: err}
		}()

		select {
		case chunk := <-rec.chunks:
			require.Contains(t, chunk, "claude observed output")
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for first claude chunk flush")
		}
		select {
		case <-syncCtx.reached:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for loop-top guard before select")
		}
		cancel()

		select {
		case out := <-done:
			require.NoError(t, out.err, "ctx-canceled claude interval timeout must not emit stream_timeout error")
			require.NotNil(t, out.res)
			require.True(t, out.res.clientDisconnect)
			require.Greater(t, out.res.outputTokens, 0)
			require.NotContains(t, rec.bodyString(), "stream_timeout")
			require.GreaterOrEqual(t, syncCtx.errCalls.Load(), int32(3), "must exercise intervalCh branch after passing loop-top guard")
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for claude interval timeout disconnect return")
		}
	})
}

// countingCancelContext lets tests synchronize deterministically past the
// loop-top geminiClientGone(c) check before canceling ctx, ensuring select
// handles the subsequent EOF or intervalCh wakeup.
type countingCancelContext struct {
	context.Context
	target   int32
	errCalls atomic.Int32
	reached  chan struct{}
}

func newCountingCancelContext(parent context.Context, target int32) *countingCancelContext {
	return &countingCancelContext{
		Context: parent,
		target:  target,
		reached: make(chan struct{}),
	}
}

func (c *countingCancelContext) Err() error {
	err := c.Context.Err()
	if c.errCalls.Add(1) == c.target {
		close(c.reached)
	}
	return err
}

type cancelOnWriteWriter struct {
	gin.ResponseWriter
	cancelAfterWrites int
	writes            int
	cancel            context.CancelFunc
}

func (w *cancelOnWriteWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.writes++
	if w.writes == w.cancelAfterWrites && w.cancel != nil {
		w.cancel()
	}
	return n, err
}

func TestGeminiNativeSSEFramer_ZeroAllocHotPath(t *testing.T) {
	const (
		dataLine    = "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}],\"role\":\"model\"}}]}\n"
		commentLine = ": keepalive\n"
		metaLine    = "id: 42\n"
		blankLine   = "\n"
	)
	payloadBytes := []byte(`{"candidates":[{"content":{"parts":[{"text":"hello"}],"role":"model"}}]}`)
	emptyKeepaliveBytes := []byte("{}")

	framer := geminiNativeSSEFramer{translateCommentToPing: true}
	// Warm up reusable scratch buffer once (end with inEventBlock == false).
	_ = framer.FrameDataPassthrough(dataLine)
	_ = framer.FrameDataTerminated(payloadBytes)

	allocs := testing.AllocsPerRun(100, func() {
		kind, _, out := framer.Classify(commentLine)
		if kind != geminiSSELineEmit || !bytes.Equal(out, geminiNativeSSEKeepaliveBytes) {
			t.Fatal("expected comment translated to keepalive")
		}
		kind, _, _ = framer.Classify(blankLine)
		if kind != geminiSSELineSkip {
			t.Fatal("expected unpaired blank skip")
		}
		kind, _, _ = framer.Classify(metaLine)
		if kind != geminiSSELineSkip {
			t.Fatal("expected metadata skip")
		}
		kind, _, _ = framer.Classify(dataLine)
		if kind != geminiSSELineData {
			t.Fatal("expected data line")
		}
		_ = isGeminiEmptyKeepalivePayload(payloadBytes)
		_ = isGeminiEmptyKeepalivePayload(emptyKeepaliveBytes)
		_ = bytes.Contains(payloadBytes, geminiMalformedFnCallNeedle)
		framer.ObserveTerminal(payloadBytes, false)
		_ = framer.FrameDataTerminated(payloadBytes)
		kind, _, _ = framer.Classify(blankLine)
		if kind != geminiSSELineSkip {
			t.Fatal("expected blank skip after terminated frame")
		}
		kind, _, _ = framer.Classify(dataLine)
		if kind != geminiSSELineData {
			t.Fatal("expected data line")
		}
		_ = framer.FrameDataPassthrough(dataLine)
		kind, _, out = framer.Classify(blankLine)
		if kind != geminiSSELineEmit || len(out) != 1 {
			t.Fatal("expected active event terminator")
		}
	})
	require.Equal(t, float64(0), allocs, "Gemini native SSE framer hot path must perform 0 allocations per frame")
}

func BenchmarkGeminiNativeSSEFramerHotPath(b *testing.B) {
	const (
		dataLine    = "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}],\"role\":\"model\"}}]}\n"
		commentLine = ": keepalive\n"
		metaLine    = "id: 42\n"
		blankLine   = "\n"
	)
	payloadBytes := []byte(`{"candidates":[{"content":{"parts":[{"text":"hello"}],"role":"model"}}]}`)

	framer := geminiNativeSSEFramer{translateCommentToPing: true}
	_ = framer.FrameDataTerminated(payloadBytes)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = framer.Classify(commentLine)
		_, _, _ = framer.Classify(blankLine)
		_, _, _ = framer.Classify(metaLine)
		_, _, _ = framer.Classify(dataLine)
		_ = isGeminiEmptyKeepalivePayload(payloadBytes)
		_ = bytes.Contains(payloadBytes, geminiMalformedFnCallNeedle)
		framer.ObserveTerminal(payloadBytes, false)
		_ = framer.FrameDataTerminated(payloadBytes)
		_, _, _ = framer.Classify(blankLine)
	}
}

func TestGeminiBridgeStreamKeepalive_OutputPassesAllFourGoogleSDKs(t *testing.T) {
	protocols := []string{APIProtocolChatCompletions, APIProtocolResponses}
	for _, protocol := range protocols {
		t.Run(protocol, func(t *testing.T) {
			pr, pw := io.Pipe()
			c, rec := newFlushObservingGinContext()
			svc := &GeminiMessagesCompatService{}
			keepaliveInterval := 35 * time.Millisecond
			allowFirst := make(chan struct{})
			allowSecond := make(chan struct{})

			go func() {
				defer func() { _ = pw.Close() }()
				<-allowFirst
				if protocol == APIProtocolChatCompletions {
					_, _ = io.WriteString(pw, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"chunk1\"},\"finish_reason\":null}]}\n\n")
				} else {
					_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"content_index\":0,\"delta\":\"chunk1\"}\n\n")
				}
				<-allowSecond
				if protocol == APIProtocolChatCompletions {
					_, _ = io.WriteString(pw,
						"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"chunk2\"},\"finish_reason\":null}]}\n\n"+
							"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"+
							"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":50,\"completion_tokens\":12,\"total_tokens\":62}}\n\n"+
							"data: [DONE]\n\n",
					)
				} else {
					_, _ = io.WriteString(pw,
						"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"content_index\":0,\"delta\":\"chunk2\"}\n\n"+
							"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":50,\"output_tokens\":12,\"total_tokens\":62}}}\n\n",
					)
				}
			}()

			done := make(chan error, 1)
			go func() {
				_, _, _, err := svc.pipeOpenAIStreamAsGemini(
					context.Background(), c, pr, "gemini-2.5-flash", protocol, time.Now(), false, nil, keepaliveInterval,
				)
				done <- err
			}()

			// Wait for pre-first-token keepalive.
			select {
			case chunk := <-rec.chunks:
				require.Equal(t, geminiNativeSSEKeepaliveFrame, chunk)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for pre-first-token keepalive")
			}
			close(allowFirst)

			// Wait for chunk1 followed by mid-stream keepalive.
			sawChunk1 := false
			sawMidKeepalive := false
			deadline := time.After(2 * time.Second)
			for !sawMidKeepalive {
				select {
				case chunk := <-rec.chunks:
					if strings.Contains(chunk, `"chunk1"`) {
						sawChunk1 = true
					} else if sawChunk1 && chunk == geminiNativeSSEKeepaliveFrame {
						sawMidKeepalive = true
					}
				case <-deadline:
					t.Fatalf("timed out waiting for mid-stream keepalive (sawChunk1=%v)", sawChunk1)
				}
			}
			close(allowSecond)

			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for bridge stream completion")
			}

			wire := rec.bodyString()
			require.NotContains(t, wire, ":\n\n")
			assertAllFourGoogleSDKsParseCleanly(t, wire, "chunk1chunk2", "STOP", 50, 12)
		})
	}
}
