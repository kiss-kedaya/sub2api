package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestParseOpenAISSEDataFramePreservesEffectiveTypeSemantics(t *testing.T) {
	tests := []struct {
		name         string
		data         string
		fallbackType string
		wantType     string
		wantValid    bool
		wantDone     bool
	}{
		{name: "payload wins", data: `{"type":"response.completed"}`, fallbackType: "error", wantType: "response.completed", wantValid: true},
		{name: "event field fallback", data: `{"response":{"id":"resp_1"}}`, fallbackType: " response.done ", wantType: "response.done", wantValid: true},
		{name: "done sentinel", data: " [DONE] ", fallbackType: "response.completed", wantType: "response.completed", wantDone: true},
		{name: "malformed keeps best effort type", data: `{"type":"response.completed"} trailing`, fallbackType: "error", wantType: "response.completed"},
		{name: "empty", data: " \t ", fallbackType: " response.in_progress ", wantType: "response.in_progress"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame := parseOpenAISSEDataFrame([]byte(tt.data), tt.fallbackType)
			require.Equal(t, tt.wantType, frame.eventType)
			require.Equal(t, tt.wantValid, frame.validJSON)
			require.Equal(t, tt.wantDone, frame.isDone())
			require.Equal(t, effectiveOpenAISSEEventType([]byte(tt.data), tt.fallbackType), frame.eventType)
		})
	}
}

func TestOpenAISSEFrameHotPathClassifiers(t *testing.T) {
	delta := parseOpenAISSEDataFrame([]byte(`{"type":"response.output_text.delta","delta":"hello"}`), "")
	require.True(t, openAIStreamFrameStartsVisibleOutput(delta))
	require.False(t, openAISSEFrameMayContainImageOutput(delta))
	require.False(t, openAISSEFrameMayContainGrokSearch(delta))
	require.False(t, openAISSEEventMayNormalizeImageStatus(delta.eventType))

	done := parseOpenAISSEDataFrame([]byte(`{"type":"response.output_item.done","item":{"type":"web_search_call","id":"ws_1"}}`), "")
	require.True(t, openAISSEFrameMayContainImageOutput(done))
	require.True(t, openAISSEFrameMayContainGrokSearch(done))
	require.True(t, openAISSEEventMayNormalizeImageStatus(done.eventType))

	vendorImages := parseOpenAISSEDataFrame([]byte(`{"type":"vendor.images.done","data":[{"b64_json":"abc"}]}`), "")
	require.True(t, openAISSEFrameMayContainImageOutput(vendorImages))

	invalid := parseOpenAISSEDataFrame([]byte(`{"type":"response.output_item.done"`), "")
	require.False(t, openAISSEFrameMayContainImageOutput(invalid))
	require.False(t, openAISSEFrameMayContainGrokSearch(invalid))
}

func TestOpenAIFrameTTFTClassificationMatchesDataEntryPoint(t *testing.T) {
	tests := []struct {
		name         string
		data         string
		fallbackType string
		wantClient   bool
		wantVisible  bool
		wantSemantic bool
	}{
		{name: "empty"},
		{name: "whitespace", data: " \r\n\t "},
		{name: "empty with type", fallbackType: "response.output_text.delta"},
		{name: "done marker", data: " [DONE] ", fallbackType: "response.completed", wantClient: true},
		{name: "preamble payload", data: `{"type":"response.created"}`},
		{name: "preamble fallback", data: `{}`, fallbackType: " response.in_progress "},
		{name: "payload wins", data: `{"type":"response.created","delta":"hello"}`, fallbackType: "response.output_text.delta"},
		{name: "empty type uses fallback", data: `{"type":" ","delta":"hello"}`, fallbackType: " response.output_text.delta ", wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "trimmed payload type", data: `{"type":" response.output_text.delta ","delta":"hello"}`, wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "delta without payload type", data: `{"delta":"hello"}`, fallbackType: "response.output_text.delta", wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "semantic delta", data: `{"type":"response.output_text.delta","delta":"hello"}`, wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "empty delta", data: `{"type":"response.output_text.delta","delta":""}`},
		{name: "null delta", data: `{"type":"response.output_text.delta","delta":null}`},
		{name: "whitespace delta", data: `{"type":"response.output_text.delta","delta":" "}`},
		{name: "whitespace reasoning summary delta", data: `{"type":"response.reasoning_summary_text.delta","delta":"\n\t "}`},
		{name: "whitespace reasoning delta", data: `{"type":"response.reasoning_text.delta","delta":"  "}`},
		{name: "whitespace refusal delta", data: `{"type":"response.refusal.delta","delta":" "}`},
		{name: "whitespace audio transcript delta", data: `{"type":"response.audio_transcript.delta","delta":" "}`},
		{name: "codex keepalive", data: `{"type":"codex.client.keepalive"}`},
		{name: "keepalive", data: `{"type":"keepalive"}`},
		{name: "ping", data: `{"type":"ping"}`},
		{name: "audio done", data: `{"type":"response.audio.done"}`},
		{name: "empty audio delta", data: `{"type":"response.audio.delta","delta":""}`},
		{name: "silent audio delta", data: `{"type":"response.audio.delta","delta":"AAAAAAAA"}`},
		{name: "real audio delta", data: `{"type":"response.audio.delta","delta":"YXVkaW8="}`, wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "numeric delta compatibility", data: `{"type":"response.output_text.delta","delta":0}`, wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "empty added reasoning", data: `{"type":"response.output_item.added","item":{"type":"reasoning","summary":[]}}`, wantSemantic: true},
		{name: "empty added text", data: `{"type":"response.content_part.added","part":{"type":"output_text","text":""}}`, wantSemantic: true},
		{name: "whitespace added text", data: `{"type":"response.content_part.added","part":{"type":"output_text","text":" "}}`, wantSemantic: true},
		{name: "whitespace output text done", data: `{"type":"response.output_text.done","text":" "}`},
		{name: "non-whitespace output text done", data: `{"type":"response.output_text.done","text":"hi"}`, wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "whitespace content part done", data: `{"type":"response.content_part.done","part":{"type":"output_text","text":" "}}`},
		{name: "whitespace message item done", data: `{"type":"response.output_item.done","item":{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":" "}]}}`},
		{name: "empty reasoning item done", data: `{"type":"response.output_item.done","item":{"type":"reasoning","summary":[{"type":"summary_text","text":" "}]}}`},
		{name: "zero-arg function call item done", data: `{"type":"response.output_item.done","item":{"type":"function_call","name":"ping","arguments":""}}`, wantClient: true, wantSemantic: true},
		{name: "tool arguments", data: `{"type":"response.function_call_arguments.done","arguments":"{}"}`, wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "partial image", data: `{"type":"response.image_generation_call.partial_image","partial_image_b64":"YWJj"}`, wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "empty completed", data: `{"type":"response.completed","response":{"output":[]}}`, wantClient: true, wantSemantic: true},
		{name: "completed text", data: `{"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"hello"}]}]}}`, wantClient: true, wantVisible: true, wantSemantic: true},
		{name: "failed", data: `{"type":"response.failed"}`},
		{name: "retryable error", data: `{"type":"error","error":{"code":"server_is_overloaded","message":"server is overloaded"}}`},
		{name: "nonretryable error", data: `{"type":"error","error":{"code":"invalid_request_error","message":"invalid request"}}`, wantClient: true, wantSemantic: true},
		{name: "unknown event", data: `{"type":"vendor.progress"}`, wantClient: true, wantSemantic: true},
		{name: "no type", data: `{}`, wantClient: true, wantSemantic: true},
		{name: "scalar", data: `null`, wantClient: true, wantSemantic: true},
		{name: "malformed untyped", data: `{`, wantClient: true, wantSemantic: true},
		{name: "malformed preamble", data: `{"type":"response.created"} trailing`},
		{name: "malformed delta", data: `{"type":"response.output_text.delta","delta":"hello"} trailing`, wantClient: true, wantSemantic: true},
		{name: "malformed with fallback", data: `{`, fallbackType: "response.in_progress"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame := parseOpenAISSEDataFrame([]byte(tt.data), tt.fallbackType)
			// Both streaming loops pass the effective type to the legacy entry points.
			require.Equal(t, tt.wantClient, openAIStreamDataStartsClientOutput(tt.data, frame.eventType))
			require.Equal(t, tt.wantClient, openAIStreamFrameStartsClientOutput(frame))
			require.Equal(t, tt.wantVisible, openAIStreamDataStartsVisibleOutput(tt.data, frame.eventType))
			require.Equal(t, tt.wantVisible, openAIStreamFrameStartsVisibleOutput(frame))
			require.Equal(t, tt.wantSemantic, openAIStreamDataStartsSemanticTTFT(tt.data, frame.eventType))
			require.Equal(t, tt.wantSemantic, openAIStreamFrameStartsSemanticTTFT(frame))
			for _, mode := range []string{OpenAITTFTModeSemantic, OpenAITTFTModeVisible, "", "unknown"} {
				for _, forceOutput := range []bool{false, true} {
					want := forceOutput || tt.wantSemantic
					if mode == OpenAITTFTModeVisible {
						want = tt.wantVisible
					}
					require.Equal(t, want, openAIStreamDataStartsTTFT(tt.data, frame.eventType, forceOutput, mode), "data mode=%q force=%t", mode, forceOutput)
					require.Equal(t, want, openAIStreamFrameStartsTTFT(frame, forceOutput, mode), "frame mode=%q force=%t", mode, forceOutput)
				}
			}
		})
	}
}

func TestOpenAIFrameTTFTReusesParsedPayload(t *testing.T) {
	data := []byte(`{"type":"response.image_generation_call.partial_image","partial_image_b64":"` + strings.Repeat("A", 16*1024) + `"}`)
	frame := parseOpenAISSEDataFrame(data, "")
	allocs := testing.AllocsPerRun(100, func() {
		benchmarkOpenAISSEHotPathBoolSink = openAIStreamFrameStartsTTFT(frame, false, OpenAITTFTModeVisible)
	})
	require.True(t, benchmarkOpenAISSEHotPathBoolSink)
	require.Zero(t, allocs, "classifying an already parsed plain image payload must not allocate another frame")
}

func TestSplitOpenAIConcatenatedJSONDocumentsPrefilterPreservesRepairSemantics(t *testing.T) {
	require.False(t, mayContainOpenAIConcatenatedJSONDocuments([]byte(`{"type":"response.output_text.delta","delta":"hello"}`)))
	require.True(t, mayContainOpenAIConcatenatedJSONDocuments([]byte("{\"type\":\"response.created\"} \r\n\t {\"type\":\"response.completed\"}")))

	documents, repaired := splitOpenAIConcatenatedJSONDocuments([]byte("{\"type\":\"response.created\"} \r\n\t {\"type\":\"response.completed\"}"))
	require.True(t, repaired)
	require.Len(t, documents, 2)

	// The prefilter may conservatively match a boundary-looking string. The
	// decoder must still reject it as a single valid document, unchanged.
	documents, repaired = splitOpenAIConcatenatedJSONDocuments([]byte(`{"type":"response.output_text.delta","delta":"} {"}`))
	require.False(t, repaired)
	require.Nil(t, documents)
}

// 内置检索工具的按次计费由 openAINativeSearchBillingApplies 决定：
// OpenAI / Grok / Anthropic 通道计数收费；DeepSeek 原生内置搜索/读网页不单独收工具费（0）。
func TestOpenAIStreamingCountsNativeSearchForEveryPlatform(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tt := range []struct {
		platform string
		want     int
	}{
		{platform: PlatformOpenAI, want: 1},
		{platform: PlatformGrok, want: 1},
		{platform: PlatformDeepseek, want: 0},
		{platform: PlatformAnthropic, want: 1},
	} {
		t.Run(tt.platform, func(t *testing.T) {
			body := strings.Join([]string{
				`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"web_search_call","id":"ws_1","call_id":"call_1"}}`,
				"",
				`data: {"type":"response.completed","response":{"id":"resp_1","output":[{"type":"web_search_call","id":"ws_1","call_id":"call_1"}],"usage":{"input_tokens":4,"output_tokens":2}}}`,
				"",
			}, "\n")
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			svc := &OpenAIGatewayService{
				cfg: &config.Config{Gateway: config.GatewayConfig{
					MaxLineSize: defaultMaxLineSize,
				}},
				toolCorrector: NewCodexToolCorrector(),
			}
			account := &Account{ID: 1, Name: "hot-path-test", Platform: tt.platform, Type: AccountTypeAPIKey}

			result, err := svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "gpt-test", "gpt-test")
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tt.want, result.searchCount)
			require.Equal(t, 4, result.usage.InputTokens)
			require.Equal(t, 2, result.usage.OutputTokens)
		})
	}
}

var (
	benchmarkOpenAISSEHotPathBoolSink  bool
	benchmarkOpenAISSEHotPathIntSink   int
	benchmarkOpenAISSEHotPathBytesSink []byte
)

func BenchmarkOpenAIPassthroughFrameTTFT(b *testing.B) {
	for _, payload := range []struct {
		name string
		data []byte
	}{
		{"text", []byte(`{"type":"response.output_text.delta","sequence_number":42,"delta":"streaming response benchmark payload"}`)},
		{"image16K", []byte(`{"type":"response.image_generation_call.partial_image","partial_image_b64":"` + strings.Repeat("A", 16*1024) + `"}`)},
	} {
		for _, mode := range []string{OpenAITTFTModeSemantic, OpenAITTFTModeVisible} {
			b.Run(payload.name+"/"+mode+"/data", func(b *testing.B) {
				data := string(payload.data)
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					frame := parseOpenAISSEDataFrame(payload.data, "")
					benchmarkOpenAISSEHotPathBoolSink = openAIStreamDataStartsTTFT(data, frame.eventType, false, mode)
				}
			})
			b.Run(payload.name+"/"+mode+"/frame", func(b *testing.B) {
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					frame := parseOpenAISSEDataFrame(payload.data, "")
					benchmarkOpenAISSEHotPathBoolSink = openAIStreamFrameStartsTTFT(frame, false, mode)
				}
			})
		}
	}
}

func BenchmarkOpenAIResponsesSSEHotPath(b *testing.B) {
	data := []byte(`{"type":"response.output_text.delta","sequence_number":42,"delta":"streaming response benchmark payload"}`)

	b.Run("legacy repeated frame scans", func(b *testing.B) {
		imageCounter := newOpenAIImageOutputCounter()
		doneItems := newResponsesStreamOutputItems()
		seenSearch := make(map[string]struct{})
		seenImages := make(map[string]struct{})
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchmarkOpenAISSEHotPathBytesSink, benchmarkOpenAISSEHotPathBoolSink = normalizeCompletedImageGenerationStatus(data)
			imageCounter.AddSSEData(data)
			benchmarkOpenAISSEHotPathIntSink = countGrokNativeSearchCallsInSSEDataDedup(data, seenSearch)
			_, benchmarkOpenAISSEHotPathBoolSink = extractImageGenerationOutputFromSSEData(data, seenImages)
			doneItems.Observe(data)
			benchmarkOpenAISSEHotPathBoolSink = openAIStreamDataStartsVisibleOutput(string(data), "")
		}
	})

	b.Run("single parsed frame with guards", func(b *testing.B) {
		imageCounter := newOpenAIImageOutputCounter()
		doneItems := newResponsesStreamOutputItems()
		seenImages := make(map[string]struct{})
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			frame := parseOpenAISSEDataFrame(data, "")
			if openAISSEEventMayNormalizeImageStatus(frame.eventType) {
				benchmarkOpenAISSEHotPathBytesSink, benchmarkOpenAISSEHotPathBoolSink = normalizeCompletedImageGenerationStatusFrame(frame)
			}
			if openAISSEFrameMayContainImageOutput(frame) {
				imageCounter.AddSSEFrame(frame)
			}
			// PlatformOpenAI bypasses Grok search accounting entirely.
			if frame.eventType == "response.output_item.done" {
				_, benchmarkOpenAISSEHotPathBoolSink = extractImageGenerationOutputFromSSEFrame(frame, seenImages)
				doneItems.ObserveFrame(frame)
			}
			benchmarkOpenAISSEHotPathBoolSink = openAIStreamFrameStartsVisibleOutput(frame)
		}
	})

	payload := string(data)
	eventType := "response.output_text.delta"
	b.Run("three classifiers parse data", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchmarkOpenAISSEHotPathIntSink = 0
			if openAIStreamDataStartsClientOutput(payload, eventType) {
				benchmarkOpenAISSEHotPathIntSink++
			}
			if openAIStreamDataStartsVisibleOutput(payload, eventType) {
				benchmarkOpenAISSEHotPathIntSink++
			}
			if openAIStreamDataStartsTTFT(payload, eventType, false, OpenAITTFTModeVisible) {
				benchmarkOpenAISSEHotPathIntSink++
			}
		}
	})

	b.Run("three classifiers reuse frame", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(data)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			frame := parseOpenAISSEDataFrame(data, eventType)
			benchmarkOpenAISSEHotPathIntSink = 0
			if openAIStreamFrameStartsClientOutput(frame) {
				benchmarkOpenAISSEHotPathIntSink++
			}
			if openAIStreamFrameStartsVisibleOutput(frame) {
				benchmarkOpenAISSEHotPathIntSink++
			}
			if openAIStreamFrameStartsTTFT(frame, false, OpenAITTFTModeVisible) {
				benchmarkOpenAISSEHotPathIntSink++
			}
		}
	})
}

func TestParseOpenAISSEDataFrame_ZeroCopyMatchesGJSONEdgeCases(t *testing.T) {
	cases := []struct {
		name         string
		data         string
		fallbackType string
	}{
		{name: "plain delta", data: `{"type":"response.output_text.delta","delta":"hello"}`},
		{name: "whitespace around type", data: `{"type":"  response.completed  ","response":{"id":"r1"}}`},
		{name: "duplicate type keeps first", data: `{"type":"response.created","type":"response.completed"}`},
		{name: "nested type ignored before top level", data: `{"nested":{"type":"wrong"},"type":"response.done"}`},
		{name: "nested type only uses fallback", data: `{"nested":{"type":"wrong"}}`, fallbackType: "response.in_progress"},
		{name: "escaped key before type", data: `{"\u0074ype":"response.completed","other":1}`},
		{name: "escaped key after type", data: `{"type":"response.completed","a\nb":"c"}`},
		{name: "escaped value in type", data: `{"type":"response\u002ecompleted"}`},
		{name: "numeric type", data: `{"type":123,"type":"response.completed"}`},
		{name: "null type", data: `{"type":null}`, fallbackType: "response.done"},
		{name: "bool type", data: `{"type":true}`},
		{name: "object type", data: `{"type":{"nested":1}}`},
		{name: "array type", data: `{"type":["a","b"]}`},
		{name: "utf8 non-ascii delta", data: `{"type":"response.output_text.delta","delta":"你好世界"}`},
		{name: "unknown vendor type", data: `{"type":"vendor.custom.event","x":1}`},
		{name: "empty object", data: `{}`, fallbackType: "response.created"},
		{name: "array root", data: `[1,2,3]`, fallbackType: "fallback"},
		{name: "scalar null", data: `null`, fallbackType: "fallback"},
		{name: "scalar number", data: `42`, fallbackType: "fallback"},
		{name: "malformed trailing bytes", data: `{"type":"response.completed"} trailing`, fallbackType: "error"},
		{name: "malformed truncated", data: `{"type":"response.completed"`, fallbackType: "error"},
		{name: "malformed raw control char", data: "{\"type\":\"bad\x01type\"}", fallbackType: "error"},
		{name: "malformed bad escape", data: `{"type":"bad\a"}`, fallbackType: "error"},
		{name: "malformed leading zero number", data: `{"type":"response.completed","n":01}`, fallbackType: "error"},
		{name: "utf8 bom prefix", data: "\xef\xbb\xbf{\"type\":\"response.completed\"}", fallbackType: "fallback"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.data)
			trimmed := bytes.TrimSpace(raw)
			wantValid := gjson.ValidBytes(trimmed)
			wantPayloadType := strings.TrimSpace(gjson.ParseBytes(trimmed).Get("type").String())
			wantEventType := wantPayloadType
			if wantEventType == "" {
				wantEventType = strings.TrimSpace(tc.fallbackType)
			}

			frame := parseOpenAISSEDataFrame(raw, tc.fallbackType)
			require.Equal(t, wantValid, frame.validJSON, "validJSON mismatch")
			require.Equal(t, wantPayloadType, frame.payloadEventType, "payloadEventType mismatch")
			require.Equal(t, wantEventType, frame.eventType, "eventType mismatch")

			if wantValid {
				trusted := parseTrustedOpenAISSEDataFrame(raw, tc.fallbackType)
				require.True(t, trusted.validJSON)
				require.Equal(t, wantPayloadType, trusted.payloadEventType, "trusted payloadEventType mismatch")
				require.Equal(t, wantEventType, trusted.eventType, "trusted eventType mismatch")
			}
		})
	}
}

type sseFlushCountingWriter struct {
	gin.ResponseWriter
	mu           sync.Mutex
	buf          bytes.Buffer
	flushedLen   int
	flushCount   atomic.Int64
	notify       chan struct{}
	blockFlush   int64
	flushBlocked chan struct{}
	releaseFlush <-chan struct{}
}

func newSSEFlushCountingWriter() *sseFlushCountingWriter {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	return &sseFlushCountingWriter{
		ResponseWriter: c.Writer,
		notify:         make(chan struct{}, 64),
	}
}

func (w *sseFlushCountingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	_, _ = w.buf.Write(p)
	w.mu.Unlock()
	return w.ResponseWriter.Write(p)
}

func (w *sseFlushCountingWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *sseFlushCountingWriter) Flush() {
	w.mu.Lock()
	w.flushedLen = w.buf.Len()
	w.mu.Unlock()
	count := w.flushCount.Add(1)
	w.ResponseWriter.Flush()
	select {
	case w.notify <- struct{}{}:
	default:
	}
	if count == w.blockFlush && w.flushBlocked != nil {
		close(w.flushBlocked)
		if w.releaseFlush != nil {
			<-w.releaseFlush
		}
	}
}

func (w *sseFlushCountingWriter) Body() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (w *sseFlushCountingWriter) FlushedBody() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()[:w.flushedLen]
}

func TestHandleStreamingResponse_BatchFlushesBurstAndFlushesTrickleImmediately(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("burst_batches_flushes", func(t *testing.T) {
		first := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_burst\"}}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"tok\"}\n\n"
		var sb strings.Builder
		const burstDeltas = 4
		for i := 0; i < burstDeltas; i++ {
			_, _ = sb.WriteString("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"tok\"}\n\n")
		}
		_, _ = sb.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_burst\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n")
		burst := sb.String()

		allowBurst := make(chan struct{})
		eofReached := make(chan struct{})
		reader := &stagedOpenAISSEReadCloser{
			segments:   [][]byte{[]byte(first), []byte(burst)},
			gates:      []<-chan struct{}{nil, allowBurst},
			eofReached: eofReached,
		}
		releaseFirstFlush := make(chan struct{})
		fw := newSSEFlushCountingWriter()
		fw.blockFlush = 1
		fw.flushBlocked = make(chan struct{})
		fw.releaseFlush = releaseFirstFlush
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Writer = fw
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       reader,
		}
		svc := &OpenAIGatewayService{
			cfg:           &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize, StreamDataIntervalTimeout: 30}},
			toolCorrector: NewCodexToolCorrector(),
		}

		resCh := make(chan *openaiStreamingResult, 1)
		errCh := make(chan error, 1)
		go func() {
			res, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, &Account{ID: 1, Platform: PlatformOpenAI}, time.Now(), "gpt-5", "gpt-5")
			resCh <- res
			errCh <- err
		}()

		waitOpenAIResponseFlushSignal(t, fw.flushBlocked)
		close(allowBurst)
		waitOpenAIResponseFlushSignal(t, eofReached)
		close(releaseFirstFlush)

		require.NoError(t, <-errCh)
		res := <-resCh
		require.NotNil(t, res)
		require.Equal(t, 10, res.usage.InputTokens)
		require.Equal(t, 5, res.usage.OutputTokens)
		require.Equal(t, burstDeltas+1, strings.Count(fw.FlushedBody(), `"delta":"tok"`))
		require.Equal(t, int64(2), fw.flushCount.Load(), "queued burst should flush once after the initial token flush")
	})

	t.Run("trickle_flushes_every_event_without_delay", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()

		fw := newSSEFlushCountingWriter()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Writer = fw
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       pr,
		}
		svc := &OpenAIGatewayService{
			cfg:           &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			toolCorrector: NewCodexToolCorrector(),
		}

		done := make(chan error, 1)
		go func() {
			_, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, &Account{ID: 1, Platform: PlatformOpenAI}, time.Now(), "gpt-5", "gpt-5")
			done <- err
		}()

		for idx, tok := range []string{"alpha", "beta", "gamma"} {
			_, err := io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\""+tok+"\"}\n\n")
			require.NoError(t, err)
			deadline := time.After(2 * time.Second)
			for !strings.Contains(fw.FlushedBody(), `"`+tok+`"`) {
				select {
				case <-fw.notify:
				case <-deadline:
					t.Fatalf("trickled token %q was not flushed promptly", tok)
				}
			}
			require.Equal(t, int64(idx+1), fw.flushCount.Load(), "each trickled token must trigger its own flush before the next arrives")
		}
		_, err := io.WriteString(pw, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_trickle\",\"status\":\"completed\",\"usage\":{\"input_tokens\":2,\"output_tokens\":3}}}\n\n")
		require.NoError(t, err)
		require.NoError(t, pw.Close())

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(3 * time.Second):
			t.Fatal("trickle stream did not finish")
		}
		require.Equal(t, int64(4), fw.flushCount.Load())
	})

	t.Run("large_lines_after_semantic_output_preserve_backpressure", func(t *testing.T) {
		largeChunk := strings.Repeat("Z", 12*1024)
		body := strings.Join([]string{
			`data: {"type":"response.output_text.delta","delta":"first"}`,
			"",
			`data: {"type":"response.output_text.delta","delta":"` + largeChunk + `"}`,
			"",
			`data: {"type":"response.completed","response":{"id":"resp_large","status":"completed","usage":{"input_tokens":3,"output_tokens":9}}}`,
			"",
		}, "\n")
		fw := newSSEFlushCountingWriter()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Writer = fw
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		svc := &OpenAIGatewayService{
			cfg:           &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			toolCorrector: NewCodexToolCorrector(),
		}

		res, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, &Account{ID: 1, Platform: PlatformOpenAI}, time.Now(), "gpt-5", "gpt-5")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, 9, res.usage.OutputTokens)
		require.Contains(t, fw.Body(), largeChunk)
	})
}

type mockStreamOutcomeReporter struct {
	mu        sync.Mutex
	enabled   bool
	disabled  bool
	textMarks int
	terminals []string
}

func (m *mockStreamOutcomeReporter) EnableDirectStreamOutcome() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enabled = true
	return true
}

func (m *mockStreamOutcomeReporter) DisableDirectStreamOutcome() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disabled = true
}

func (m *mockStreamOutcomeReporter) MarkStreamTextDelta() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.textMarks++
}

func (m *mockStreamOutcomeReporter) ReportStreamTerminal(terminal string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.terminals = append(m.terminals, terminal)
}

func TestHandleStreamingResponse_DirectStreamOutcomeReporting(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runCase := func(t *testing.T, platform, body string) (*mockStreamOutcomeReporter, requesttiming.Snapshot, error) {
		t.Helper()
		collector := requesttiming.New(time.Now(), 0)
		var snap requesttiming.Snapshot
		collector.WhenFinished(func(s requesttiming.Snapshot) { snap = s })

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req = req.WithContext(requesttiming.With(req.Context(), collector))
		c.Request = req

		reporter := &mockStreamOutcomeReporter{}
		SetStreamOutcomeReporter(c, reporter)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		svc := &OpenAIGatewayService{
			cfg:           &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			toolCorrector: NewCodexToolCorrector(),
		}
		_, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, &Account{ID: 1, Platform: platform}, time.Now(), "gpt-5", "gpt-5")
		collector.Finish(rec.Code, false)
		return reporter, snap, err
	}

	t.Run("completed_with_text", func(t *testing.T) {
		body := strings.Join([]string{
			`data: {"type":"response.created","response":{"id":"r1"}}`,
			"",
			`data: {"type":"response.output_text.delta","delta":"hello"}`,
			"",
			`data: {"type":"response.output_text.delta","delta":" world"}`,
			"",
			`data: {"type":"response.completed","response":{"id":"r1","status":"completed","usage":{"input_tokens":5,"output_tokens":2}}}`,
			"",
		}, "\n")
		rep, snap, err := runCase(t, PlatformOpenAI, body)
		require.NoError(t, err)
		require.True(t, rep.enabled)
		require.False(t, rep.disabled)
		require.Equal(t, 1, rep.textMarks, "MarkStreamTextDelta should fire once per stream")
		require.Equal(t, []string{"completed"}, rep.terminals)
		require.Equal(t, "completed", snap.Terminal)
		require.Contains(t, snap.Events, "first_semantic")
		require.Contains(t, snap.Events, "first_visible")
		require.Contains(t, snap.Events, "terminal")
	})

	t.Run("failed_terminal_after_output", func(t *testing.T) {
		body := strings.Join([]string{
			`data: {"type":"response.output_text.delta","delta":"partial"}`,
			"",
			`data: {"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"boom"}}}`,
			"",
		}, "\n")
		rep, snap, err := runCase(t, PlatformOpenAI, body)
		require.Error(t, err)
		require.True(t, rep.enabled)
		require.Equal(t, 1, rep.textMarks)
		require.Equal(t, []string{"failed"}, rep.terminals)
		require.Equal(t, "failed", snap.Terminal)
	})

	t.Run("incomplete_early_eof", func(t *testing.T) {
		body := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"
		rep, snap, err := runCase(t, PlatformOpenAI, body)
		require.Error(t, err)
		require.True(t, rep.enabled)
		require.Equal(t, 1, rep.textMarks)
		require.Equal(t, []string{"incomplete"}, rep.terminals)
		require.Equal(t, "incomplete", snap.Terminal)
	})

	t.Run("pre_output_failover_restores_outcome_observer", func(t *testing.T) {
		body := strings.Join([]string{
			`data: {"type":"response.created","response":{"id":"r_failover"}}`,
			"",
			`data: {"type":"error","error":{"code":"rate_limit_exceeded","message":"rate limit exceeded"}}`,
			"",
		}, "\n")
		rep, _, err := runCase(t, PlatformOpenAI, body)
		require.Error(t, err)
		require.True(t, rep.enabled)
		require.True(t, rep.disabled, "pre-output failover must restore OutcomeObserver for subsequent attempts")
		require.Empty(t, rep.terminals)
	})

	t.Run("non_guarded_platform_completed", func(t *testing.T) {
		body := strings.Join([]string{
			`data: {"type":"response.output_text.delta","delta":"hi"}`,
			"",
			`data: {"type":"response.completed","response":{"id":"r_grok","status":"completed","usage":{"input_tokens":3,"output_tokens":1}}}`,
			"",
		}, "\n")
		rep, snap, err := runCase(t, PlatformGrok, body)
		require.NoError(t, err)
		require.True(t, rep.enabled)
		require.Equal(t, 1, rep.textMarks)
		require.Equal(t, []string{"completed"}, rep.terminals)
		require.Equal(t, "completed", snap.Terminal)
	})

	t.Run("text_delta_with_failed_status_without_error_field", func(t *testing.T) {
		body := strings.Join([]string{
			`data: {"type":"response.output_text.delta","delta":"hi","status":"failed"}`,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		rep, snap, err := runCase(t, PlatformOpenAI, body)
		require.NoError(t, err)
		require.True(t, rep.enabled)
		require.Equal(t, 0, rep.textMarks, "failed text delta must not mark successful text")
		require.Equal(t, []string{"failed"}, rep.terminals)
		require.Equal(t, "failed", snap.Terminal)
	})
}
