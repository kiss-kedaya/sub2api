//go:build unit

package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ssefixture"
	"github.com/gin-gonic/gin"
)

var (
	benchPprofHotspotBytes  []byte
	benchPprofHotspotString string
)

func buildLargeHotspotToolsJSON(n, salt int) string {
	var sb strings.Builder
	_, _ = sb.WriteString("[")
	descPad := strings.Repeat(`Inspect workspace files and apply safe edits.\n支持中文注释和长说明文本。`, 6)
	for i := 0; i < n; i++ {
		if i > 0 {
			_ = sb.WriteByte(',')
		}
		_, _ = fmt.Fprintf(&sb,
			`{"type":"function","function":{"name":"tool_%d_%03d","description":"%s\nstep %d","parameters":{"type":"object","properties":{"path":{"type":"string","description":"target path"},"content":{"type":"string","description":"file contents"},"limit":{"type":"integer"}},"required":["path"]}}}`,
			salt, i, descPad, i,
		)
	}
	_, _ = sb.WriteString("]")
	return sb.String()
}

func BenchmarkPprofHotspot1_AppendCompatSeedJSON(b *testing.B) {
	// Realistic 90 KiB tools array (> old 64 KiB canonScratchPoolMaxOutBuf).
	tools90K := buildLargeHotspotToolsJSON(140, 1)
	// Realistic 24 KiB UTF-8 + newline system prompt JSON string.
	sysPrompt24K := `"` + strings.Repeat(`You are a coding assistant.\n请严格遵守所有工程规范与边界检查。\nLine \"quoted\" text.\n`, 260) + `"`

	// Warm memo for hit benchmark.
	warm := getCanonScratch()
	warm.outBuf = appendCompatSeedJSON(warm.outBuf[:0], tools90K, warm)
	putCanonScratch(warm)

	b.Run("Tools90KB_MemoHit", func(b *testing.B) {
		b.SetBytes(int64(len(tools90K)))
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			sc := getCanonScratch()
			out := appendCompatSeedJSON(sc.outBuf[:0], tools90K, sc)
			benchPprofHotspotBytes = out
			sc.outBuf = out
			putCanonScratch(sc)
		}
	})

	b.Run("Tools90KB_MemoMiss", func(b *testing.B) {
		variants := make([]string, 32)
		for i := range variants {
			variants[i] = buildLargeHotspotToolsJSON(140, 1000+i)
		}
		b.SetBytes(int64(len(variants[0])))
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			raw := variants[i%len(variants)]
			sc := getCanonScratch()
			// Use a fresh uncached length or unique variants; reset memo shard would mutate global,
			// so test the uncached canonicalizer directly alongside full appendCompatSeedJSON.
			out, _ := appendNormalizedCompatSeedJSON(sc.outBuf[:0], raw, sc)
			benchPprofHotspotBytes = out
			sc.outBuf = out
			putCanonScratch(sc)
		}
	})

	b.Run("UTF8MultilineSystem24KB", func(b *testing.B) {
		b.SetBytes(int64(len(sysPrompt24K)))
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			sc := getCanonScratch()
			out := appendCompatSeedJSON(sc.outBuf[:0], sysPrompt24K, sc)
			benchPprofHotspotBytes = out
			sc.outBuf = out
			putCanonScratch(sc)
		}
	})

	b.Run("CyberTranscript90KB_Repeat", func(b *testing.B) {
		var req strings.Builder
		_, _ = req.WriteString(`{"model":"gpt-5.4","instructions":`)
		_, _ = req.WriteString(sysPrompt24K)
		_, _ = req.WriteString(`,"input":[{"role":"user","content":"start"}`)
		turnPad := strings.Repeat(`tool result payload line with unicode 日志\n`, 80)
		for i := 0; i < 20; i++ {
			_, _ = fmt.Fprintf(&req, `,{"type":"function_call_output","call_id":"call_%d","output":"%s"}`, i, turnPad)
		}
		_, _ = req.WriteString(`]}`)
		body := []byte(req.String())
		// Warm memo.
		_ = deriveOpenAICyberTranscriptBlockKeys(42, body)
		b.SetBytes(int64(len(body)))
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			res := deriveOpenAICyberTranscriptBlockKeys(42, body)
			if len(res.lookupKeys) > 0 {
				benchPprofHotspotString = res.lookupKeys[0]
			}
		}
	})
}

func BenchmarkPprofHotspot2_RequestedModelWriteSSEBytes(b *testing.B) {
	enabledTrue := func() bool { return true }
	hdr := http.Header{"Content-Type": {"text/event-stream"}}

	for _, tc := range []struct {
		name      string
		frames    [][]byte
		protocol  string
		model     string
		chunkSize int
	}{
		{"chat_1000_write_per_frame", ssefixture.ChatStream(1000), "openai", "client-model", 0},
		{"chat_1000_write_4KB_chunks", ssefixture.ChatStream(1000), "openai", "client-model", 4096},
		{"chat_1000_same_model_4KB", ssefixture.ChatStream(1000), "openai", "model-a", 4096},
		{"responses_1000_write_4KB_chunks", ssefixture.ResponsesStream(1000), "openai", "client-model", 4096},
		{"anthropic_1000_write_4KB_chunks", ssefixture.AnthropicStream(1000), "anthropic", "client-model", 4096},
	} {
		stream := ssefixture.Join(tc.frames)
		var chunks [][]byte
		if tc.chunkSize <= 0 {
			chunks = tc.frames
		} else {
			for off := 0; off < len(stream); off += tc.chunkSize {
				chunks = append(chunks, stream[off:min(off+tc.chunkSize, len(stream))])
			}
		}
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(stream)))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				dw := discardGinWriter{header: hdr, status: http.StatusOK}
				w := &requestedModelResponseWriter{
					ResponseWriter: &dw,
					protocol:       tc.protocol,
					model:          tc.model,
					enabled:        enabledTrue,
				}
				for _, ch := range chunks {
					_, _ = w.Write(ch)
				}
				w.finish()
			}
		})
	}
}

func buildResponsesSSEBenchmarkPayload(deltaCount int) []byte {
	var sb strings.Builder
	// 12 KiB response.created preamble (> 4 KiB async ack threshold).
	instrPad := strings.Repeat("system instruction context ", 450)
	_, _ = fmt.Fprintf(&sb, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_bench_1\",\"model\":\"gpt-5.4\",\"status\":\"in_progress\",\"instructions\":\"%s\",\"output\":[]}}\n\n", instrPad)
	_, _ = sb.WriteString("event: response.in_progress\ndata: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"resp_bench_1\",\"model\":\"gpt-5.4\",\"status\":\"in_progress\",\"output\":[]}}\n\n")
	_, _ = sb.WriteString("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"rs_1\",\"type\":\"reasoning\",\"summary\":[]}}\n\n")
	for i := 0; i < deltaCount/2; i++ {
		_, _ = fmt.Fprintf(&sb, "event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"item_id\":\"rs_1\",\"output_index\":0,\"summary_index\":0,\"delta\":\"step %d reasoning chunk \"}\n\n", i)
	}
	_, _ = sb.WriteString("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[]}}\n\n")
	for i := 0; i < deltaCount; i++ {
		_, _ = fmt.Fprintf(&sb, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\"output_index\":1,\"content_index\":0,\"delta\":\"token_%d \"}\n\n", i)
	}
	// 8 KiB output_item.done (> 4 KiB async ack threshold).
	itemText := strings.Repeat("assembled output text segment ", 260)
	_, _ = fmt.Fprintf(&sb, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"%s\"}]}}\n\n", itemText)
	// 12 KiB response.completed terminal.
	_, _ = fmt.Fprintf(&sb, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_bench_1\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"%s\"}]}],\"usage\":{\"input_tokens\":1200,\"output_tokens\":%d,\"total_tokens\":%d}}}\n\n", itemText, deltaCount, 1200+deltaCount)
	return []byte(sb.String())
}

func BenchmarkPprofHotspot3_HandleStreamingResponseWithReasoning(b *testing.B) {
	gin.SetMode(gin.TestMode)
	payload := buildResponsesSSEBenchmarkPayload(400)
	svc := &OpenAIGatewayService{
		cfg:           &config.Config{},
		toolCorrector: NewCodexToolCorrector(),
	}
	account := &Account{
		ID:       77,
		Name:     "bench-openai",
		Platform: PlatformOpenAI,
		Type:     AccountTypeOAuth,
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	ctx := context.Background()

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		dw := &discardGinWriter{header: make(http.Header, 8), status: http.StatusOK}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req
		c.Writer = dw
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(bytes.NewReader(payload)),
		}
		res, err := svc.handleStreamingResponseWithReasoning(ctx, resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4", "medium")
		if err != nil || res == nil || res.usage == nil || res.usage.OutputTokens != 400 {
			b.Fatalf("unexpected streaming result: res=%v err=%v", res, err)
		}
	}
}
