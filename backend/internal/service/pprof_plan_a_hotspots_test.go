package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHasJSONIdentifierUnicodeEscape(t *testing.T) {
	trueCases := []struct {
		name string
		raw  string
	}{
		{"escaped underscore", `{"file\u005fid":"file-1"}`},
		{"escaped lowercase letter", `{"\u0066ile_id":"file-1"}`},
		{"escaped uppercase letter", `{"\u0056ideo_read":true}`},
		{"escaped uppercase hex", `{"video\u005Fread":true}`},
		{"escaped digit", `{"m":"gpt\u0036"}`},
		{"escaped hyphen", `{"m":"gpt\u002d6"}`},
		{"unicode casefold dotted I", `{"type":"v\u0130deo_read"}`},
		{"unicode casefold long s", `{"type":"re\u017fponses"}`},
		{"unicode casefold kelvin sign", `{"type":"\u212aey"}`},
		{"after harmless escapes", `{"html":"\u003cdiv\u003e","k":"file\u005fid"}`},
	}
	for _, tc := range trueCases {
		t.Run("true/"+tc.name, func(t *testing.T) {
			require.True(t, HasJSONIdentifierUnicodeEscape([]byte(tc.raw)))
		})
	}

	falseCases := []struct {
		name string
		raw  string
	}{
		{"empty", ``},
		{"plain ascii", `{"model":"gpt-6.1-sol","input":"hello"}`},
		{"go html escapes", `{"text":"\u003cscript\u003ea \u0026 b\u003c/script\u003e"}`},
		{"ansi control codes", `{"text":"\u001b[32mOK\u001b[0m\u0000\u000a"}`},
		{"smart quotes and line sep", `{"text":"\u2018hi\u2019 \u201cquote\u201d \u2028"}`},
		{"cjk and emoji", `{"text":"\u4e2d\u6587 \ud83d\ude80"}`},
		{"truncated escape", `{"text":"\u00`},
		{"non-hex escape", `{"text":"\u00zz"}`},
	}
	for _, tc := range falseCases {
		t.Run("false/"+tc.name, func(t *testing.T) {
			require.False(t, HasJSONIdentifierUnicodeEscape([]byte(tc.raw)))
		})
	}

	// Ensure obfuscated escapes still bypass fast-skip and get detected.
	obfuscatedFile := []byte(`{"model":"gpt-6","input":[{"role":"user","content":[{"type":"input_file","file\u005fid":"file-abc12345"}]}]}`)
	fids, err := ExtractOpenAIRequestFileIDs(obfuscatedFile, false)
	require.NoError(t, err)
	require.Equal(t, []string{"file-abc12345"}, fids)

	obfuscatedVideo := []byte(`{"model":"gpt-6","tools":[{"type":"video\u005fread","execution":"server"}]}`)
	require.True(t, HasOpenAIVideoReadOrVideoReferenceRequest(obfuscatedVideo))
	require.True(t, HasOpenAIServerVideoReadRequest(obfuscatedVideo))

	obfuscatedAudio := []byte(`{"model":"gpt-6","input":[{"role":"user","content":[{"type":"input\u005faudio","input_audio":{"data":"UklGRg==","format":"wav"}}]}]}`)
	norm, changed, err := normalizeOpenAIResponsesInputAudioParts(obfuscatedAudio)
	require.NoError(t, err)
	require.True(t, changed)
	require.Contains(t, string(norm), "data:audio/wav;base64,UklGRg==")

	obfuscatedReason := []byte(`{"model":"gpt-6","rea\u0073oning":{"effort":"high"}}`)
	capped, changed, err := ApplyOpenAIReasoningEffortPolicy(obfuscatedReason, "medium", nil, ReasoningEffortOverLimitDowngrade)
	require.NoError(t, err)
	require.True(t, changed)
	require.Contains(t, string(capped), `"medium"`)

	// Leading unicode-whitespace escapes (\u0020) and uppercase enum variants must
	// never bypass unquoted/ASCII-fold prefilters (audit Major #4).
	wsVideo := []byte(`{"model":"gpt-6","tools":[{"type":"\u0020video_read","execution":"server"}]}`)
	require.True(t, HasOpenAIVideoReadOrVideoReferenceRequest(wsVideo))
	require.True(t, HasOpenAIServerVideoReadRequest(wsVideo))

	upperVideo := []byte(`{"model":"gpt-6","tools":[{"type":" VIDEO_READ ","execution":"server"}]}`)
	require.True(t, HasOpenAIVideoReadOrVideoReferenceRequest(upperVideo))
	require.True(t, HasOpenAIServerVideoReadRequest(upperVideo))

	wsVideoRef := []byte(`{"model":"gpt-6","input":[{"type":"\u0020input_video_reference","execution":"server"}]}`)
	_, err = ExtractOpenAIRequestFileIDs(wsVideoRef, false)
	require.ErrorIs(t, err, ErrOpenAIFileMissingServerFileID)

	wsAudio := []byte(`{"model":"gpt-6","input":[{"role":"user","content":[{"type":"\u0020input_audio","data":"UklGRg==","format":"wav"}]}]}`)
	normWS, changedWS, err := normalizeOpenAIResponsesInputAudioParts(wsAudio)
	require.NoError(t, err)
	require.True(t, changedWS)
	require.Contains(t, string(normWS), "data:audio/wav;base64,UklGRg==")

	// Unicode dotted-I (\u0130 -> 'i' under strings.ToLower) must also bypass fast-skip.
	dottedIVideo := []byte(`{"model":"gpt-6","tools":[{"type":"v\u0130deo_read","execution":"server"}]}`)
	require.True(t, HasOpenAIVideoReadOrVideoReferenceRequest(dottedIVideo))
	require.True(t, HasOpenAIServerVideoReadRequest(dottedIVideo))
}

func TestExtractOpenAISIWCRequiredCapabilities_FastVsGJSONParity(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty object", `{}`},
		{"standard responses text", `{"model":"gpt-6","tools":[{"type":"function","name":"ls"},{"type":"web_search"}],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hello \u003cworld\u003e \u4e2d\u6587"}]},{"type":"function_call","call_id":"c1"},{"type":"function_call_output","call_id":"c1","output":"ok"}]}`},
		{"utf8 bom", "\xef\xbb\xbf" + `{"max_tool_calls":3,"audio":{"voice":"alloy"}}`},
		{"explicit nulls", `{"max_tool_calls":null,"audio":null,"modalities":["text"],"tools":[],"input":[]}`},
		{"modalities audio", `{"modalities":["text"," AUDIO "]}`},
		{"tools video_read default", `{"tools":[{"type":"VIDEO_READ"}]}`},
		{"tools video_read server", `{"tools":[{"type":"video_read","execution":"server"}]}`},
		{"tools video_read client", `{"tools":[{"type":"video_read","execution":" CLIENT "}]}`},
		{"tools video_read execution before type", `{"tools":[{"execution":"client","type":"video_read"}]}`},
		{"tools code_interpreter", `{"tools":[{"type":"code_interpreter"}]}`},
		{"input video tool continuation items", `{"input":[{"type":"video_metadata_call"},{"type":"video_metadata_call_output","output":"ok"},{"type":"video_read_call"},{"type":"video_read_call_output","output":"ok"}]}`},
		{"input item_reference and compaction_trigger", `{"input":[{"type":"item_reference","id":"rs_1"},{"type":"compaction_trigger"}]}`},
		{"input unknown item type", `{"input":[{"type":"computer_call"}]}`},
		{"input multimodal image", `{"input":[{"type":"message","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`},
		{"input audio data uri in input_file", `{"input":[{"type":"message","content":[{"type":"input_file","file_data":"data:audio/mp3;base64,AA=="}]}]}`},
		{"input video extension in filename", `{"input":[{"type":"message","content":[{"type":"input_file","filename":"clip.mp4"}]}]}`},
		{"input output array multimodal", `{"input":[{"type":"function_call_output","output":[{"type":"input_text","text":"hi"},{"type":"input_image","image_url":"https://example.com/a.png"}]}]}`},
		{"messages audio_url", `{"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"audio_url","audio_url":{"url":"https://example.com/a.wav"}}]}]}`},
		{"duplicate top-level keys first-wins", `{"audio":null,"audio":{"voice":"alloy"},"max_tool_calls":null,"max_tool_calls":5}`},
		{"non-string type values parity", `{"tools":[{"type":123}],"input":[{"type":true,"content":[{"type":456}]}]}`},
		{"nested content array", `{"input":[{"type":"message","content":[{"type":"message","content":[{"type":"input_video_reference","video_id":"v1"}]}]}]}`},
		{"malformed json fallback", `{"tools":[{"type":"code_interpreter"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.body)
			want := extractOpenAISIWCRequiredCapabilitiesGJSON(raw)
			got := ExtractOpenAISIWCRequiredCapabilities(raw)
			require.Equal(t, want, got, "fast vs gjson capability mask mismatch for %s", tc.name)
		})
	}

	// Bonus hardening over legacy gjson prefilter: single-pass fast scanner also
	// catches \u-escaped top-level/nested keys like "too\u006cs" and "\u0074ype".
	t.Run("escaped keys and values detected", func(t *testing.T) {
		raw := []byte(`{"too\u006cs":[{"\u0074ype":"video\u005fread"}]}`)
		require.Equal(t, OpenAISIWCCapabilityVideoRead, ExtractOpenAISIWCRequiredCapabilities(raw))
		rawClient := []byte(`{"too\u006cs":[{"\u0074ype":"video\u005fread","exec\u0075tion":"cli\u0065nt"}]}`)
		require.Equal(t, OpenAISIWCCapabilityVideoReadClient, ExtractOpenAISIWCRequiredCapabilities(rawClient))
	})
}

func TestEstimateBalancePreauthorizationTokens_Issue1343CodexLongSession(t *testing.T) {
	// Reproduce GitHub issue #1343: Codex /v1/responses long session carrying
	// multi-hundred-KB reasoning.encrypted_content + function_call_output with
	// array multimodal base64 image must NOT blow up to 200k-1M tokens or stall
	// for seconds in tiktoken.
	encBlob := strings.Repeat("gAAAAABmEncryptedReasoningPayloadChunk0123456789+/=", 800)   // ~40 KB each
	imgBlob := "data:image/png;base64," + strings.Repeat("iVBORw0KGgoAAAANSUhEUgAA", 20000) // ~480 KB

	items := make([]any, 0, 14)
	for i := 0; i < 10; i++ {
		items = append(items, map[string]any{
			"type":              "reasoning",
			"summary":           []any{map[string]any{"type": "summary_text", "text": "checked config"}},
			"encrypted_content": encBlob,
		})
	}
	items = append(items,
		map[string]any{
			"type":    "function_call_output",
			"call_id": "call_img_1",
			"output": []any{
				map[string]any{"type": "input_text", "text": "Screenshot captured."},
				map[string]any{"type": "input_image", "image_url": imgBlob},
			},
		},
		map[string]any{
			"type": "message",
			"role": "user",
			"content": []any{
				map[string]any{"type": "input_text", "text": strings.Repeat("Please inspect the screenshot and fix the layout bug. ", 30)},
			},
		},
	)
	body, err := json.Marshal(map[string]any{
		"model":  "gpt-6.1-sol",
		"stream": true,
		"input":  items,
	})
	require.NoError(t, err)
	require.Greater(t, len(body), 800_000)

	start := time.Now()
	got := EstimateBalancePreauthorizationTokensForStream(body, true)
	elapsed := time.Since(start)

	require.GreaterOrEqual(t, got.InputTokens, DefaultBalancePreauthorizationInputTokens)
	require.Less(t, got.InputTokens, 5_000, "encrypted_content and base64 screenshot must not inflate preauth input estimate")
	require.Equal(t, DefaultBalancePreauthorizationOutputWindow, got.OutputTokens)
	require.Less(t, elapsed, 250*time.Millisecond, "preauth estimation must stay sub-millisecond/fast, got %v", elapsed)

	// Audit Major #3: an adversarial >=2M-token body on an unknown model alias
	// must NEVER downgrade to defaultIncompleteInputCapFallback (200k) or bump
	// disconnect-billing's gatewayInputEstimateHitCapTotal counter.
	capBefore := GatewayInputEstimateHitCapTotal()
	hugeText := strings.Repeat("a b c d ", 800_000) // ~2.17M tokens
	hugeBody := []byte(`{"model":"custom-1m-alias","stream":true,"input":"` + hugeText + `"}`)
	hugeEst := EstimateBalancePreauthorizationTokensForStream(hugeBody, true)
	require.Equal(t, maxIncompleteInputTokens, hugeEst.InputTokens, "preauth must cap upwards at maxIncompleteInputTokens without downgrading to 200k")
	require.Equal(t, capBefore, GatewayInputEstimateHitCapTotal(), "preauth must not pollute disconnect-billing cap metric")
}

type planAFlushOrderWriter struct {
	gin.ResponseWriter
	released         *atomic.Bool
	firstFlushLogged atomic.Bool
	releasedAtFlush  atomic.Bool
}

func (w *planAFlushOrderWriter) Flush() {
	if w.firstFlushLogged.CompareAndSwap(false, true) {
		w.releasedAtFlush.Store(w.released.Load())
	}
	w.ResponseWriter.Flush()
}

func TestAnthropicPassthrough_MarksInputUsageObservedBeforeRelease(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name         string
		messageStart string
		wantObserved bool
	}{
		{
			name:         "with_positive_input_tokens",
			messageStart: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4\",\"usage\":{\"input_tokens\":1234,\"cache_read_input_tokens\":500,\"output_tokens\":0}}}\n\n",
			wantObserved: true,
		},
		{
			name:         "without_message_start_usage",
			messageStart: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4\",\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n",
			wantObserved: false,
		},
		{
			name:         "cache_read_only_does_not_mark_observed",
			messageStart: "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4\",\"usage\":{\"input_tokens\":0,\"cache_read_input_tokens\":500,\"output_tokens\":0}}}\n\n",
			wantObserved: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pr, pw := io.Pipe()
			go func() {
				_, _ = io.WriteString(pw, tc.messageStart)
				_, _ = io.WriteString(pw, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n")
				_, _ = io.WriteString(pw, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
				_ = pw.Close()
			}()

			cfg := &config.Config{RunMode: config.RunModeSimple}
			svc := &GatewayService{cfg: cfg}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			var released atomic.Bool
			var observedAtRelease atomic.Bool
			ow := &planAFlushOrderWriter{ResponseWriter: c.Writer, released: &released}
			c.Writer = ow
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

			var hookCtx context.Context
			hookCtx, hook := WithRequestBodyReleaseHook(c.Request.Context(), c, func(_ *Account) {
				observedAtRelease.Store(IsStreamInputUsageObserved(hookCtx, c))
				released.Store(true)
			})
			defer hook.Clear(c)
			c.Request = c.Request.WithContext(hookCtx)

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       pr,
			}
			account := &Account{ID: 77, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
			res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(hookCtx, resp, c, account, time.Now(), "claude-sonnet-4")
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, released.Load(), "TriggerRequestBodyRelease must fire")
			require.True(t, ow.releasedAtFlush.Load(), "TriggerRequestBodyRelease must fire before flusher.Flush()")
			require.Equal(t, tc.wantObserved, observedAtRelease.Load())
		})
	}
}

func buildPlanAResponsesFixture250KB() []byte {
	var b bytes.Buffer
	_, _ = b.WriteString(`{"model":"gpt-6.1-sol","stream":true,"tools":[`)
	for i := 0; i < 20; i++ {
		if i > 0 {
			_ = b.WriteByte(',')
		}
		_, _ = b.WriteString(`{"type":"function","name":"tool_`)
		_ = b.WriteByte(byte('a' + (i % 26)))
		_, _ = b.WriteString(`","description":"Inspect \u003chtml\u003e and \u4e2d\u6587 payload","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}`)
	}
	_, _ = b.WriteString(`],"input":[`)
	chunk := strings.Repeat(`log line \u003cinfo\u003e \u4e2d\u6587 status ok; `, 40)
	for i := 0; i < 120; i++ {
		if i > 0 {
			_ = b.WriteByte(',')
		}
		_, _ = b.WriteString(`{"type":"message","role":"user","content":[{"type":"input_text","text":"`)
		_, _ = b.WriteString(chunk)
		_, _ = b.WriteString(`"}]}`)
	}
	_, _ = b.WriteString(`]}`)
	return b.Bytes()
}

func BenchmarkPlanA_ResponsesPreForwardScans_250KB(b *testing.B) {
	body := buildPlanAResponsesFixture250KB()
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fids, err := ExtractOpenAIRequestFileIDs(body, false)
		if err != nil || len(fids) != 0 {
			b.Fatalf("unexpected file ids: %v %v", fids, err)
		}
		hasVideo := HasOpenAIVideoReadOrVideoReferenceRequest(body)
		if hasVideo && HasOpenAIServerVideoReadRequest(body) {
			b.Fatal("unexpected server video")
		}
		if mask := ExtractOpenAISIWCRequiredCapabilities(body); mask != 0 {
			b.Fatalf("unexpected siwc mask: %v", mask)
		}
	}
}

func BenchmarkPlanA_ApplyOpenAIReasoningEffortPolicy_250KB(b *testing.B) {
	body := buildPlanAResponsesFixture250KB()
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, changed, err := ApplyOpenAIReasoningEffortPolicy(body, "high", nil, ReasoningEffortOverLimitDowngrade)
		if err != nil || changed || len(out) != len(body) {
			b.Fatalf("unexpected policy result: changed=%v err=%v", changed, err)
		}
	}
}

func BenchmarkPlanA_NormalizeResponsesInputAudio_250KB(b *testing.B) {
	body := buildPlanAResponsesFixture250KB()
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, changed, err := normalizeOpenAIResponsesInputAudioParts(body)
		if err != nil || changed || len(out) != len(body) {
			b.Fatalf("unexpected audio result: changed=%v err=%v", changed, err)
		}
	}
}

func BenchmarkPlanA_PreauthEstimate_250KB(b *testing.B) {
	body := buildPlanAResponsesFixture250KB()
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		est := EstimateBalancePreauthorizationTokensForStream(body, true)
		if est.InputTokens < DefaultBalancePreauthorizationInputTokens {
			b.Fatalf("unexpected estimate: %+v", est)
		}
	}
}
