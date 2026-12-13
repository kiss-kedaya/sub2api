//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPprofHotspot1_CanonicalStringAndCompactLenEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"plain_ascii", `"hello world 123"`},
		{"std_escapes_and_utf8", `"line1\nline2\r\n\t\"quoted\"\\path 中文 🚀"`},
		{"valid_utf8_fffd", "\"prefix \xef\xbf\xbd suffix\""},
		{"html_chars_must_escape", `"a < b && c > d"`},
		{"bs_ff_slash_escapes", `"a\bb\fc\/d"`},
		{"unicode_escape_ascii", `"\u0041\u003C"`},
		{"surrogate_pair_emoji", `"\ud83d\ude00"`},
		{"unpaired_surrogate", `"\ud800\u0061"`},
		{"raw_line_sep_u2028", "\"before\u2028after\u2029end\""},
		{"invalid_utf8_byte", "\"bad\xffbyte\""},
		{"raw_control_char", "\"bad\x00ctrl\""},
		{"dangling_backslash", `"unterminated\`},
		{"embedded_unescaped_quote", `"a"+"b"`},
		{"trailing_garbage", `"ok" trailing`},
		{"object_with_utf8_and_html", `{"z":"中文\n\"ok\"","a":"<tag>&x","n":-0,"f":1.50}`},
		{"whitespace_padded_object", strings.Repeat(" \t\r\n", 4096) + `{"b":"  keep inner spaces  ","a":1}`},
		{"float_overflow_invalid_canon", `{"b":1e999,"a":1}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := legacyNormalizeCompatSeedJSON(json.RawMessage(tc.raw))
			sc := getCanonScratch()
			defer putCanonScratch(sc)

			gotAppend := string(appendCompatSeedJSON(nil, tc.raw, sc))
			require.Equal(t, want, gotAppend, "appendCompatSeedJSON mismatch")

			slice, nextBuf := compatSeedJSONSlice(sc.outBuf, tc.raw, sc)
			sc.outBuf = nextBuf
			require.Equal(t, want, string(slice), "compatSeedJSONSlice mismatch")

			// validJSONCompactLen must agree with validJSON on validity and never
			// strip whitespace inside string values.
			b := []byte(tc.raw)
			wantValid := validJSON(b)
			gotValid, compactLen := validJSONCompactLen(b)
			require.Equal(t, wantValid, gotValid)
			if gotValid {
				require.GreaterOrEqual(t, compactLen, 2)
				require.LessOrEqual(t, compactLen, len(b))
			}
		})
	}

	// Verify whitespace inside strings is preserved in compactLen, while outer
	// whitespace is excluded.
	padded := []byte(strings.Repeat(" ", 40000) + `{"text":"` + strings.Repeat(" ", 500) + `"}` + strings.Repeat("\n", 40000))
	ok, compactLen := validJSONCompactLen(padded)
	require.True(t, ok)
	require.Equal(t, len(`{"text":"`)+500+len(`"}`), compactLen)
}

func TestPprofHotspot1_CompatSeedMemoPutBytesDetachedAndConcurrent(t *testing.T) {
	memo := newCompatSeedMemo(4, 16<<10)

	// 1. Both raw == canon and raw != canon must store detached copies.
	rawCanon := []byte(`{"a":"` + strings.Repeat("x", compatSeedMemoMinItem+64) + `"}`)
	canonSame := append([]byte(nil), rawCanon...)
	memo.putBytes(rawCanon, canonSame)

	rawUnsorted := []byte(`{"z":1,"a":"` + strings.Repeat("y", compatSeedMemoMinItem+64) + `"}`)
	canonSorted := []byte(`{"a":"` + strings.Repeat("y", compatSeedMemoMinItem+64) + `","z":1}`)
	memo.putBytes(rawUnsorted, canonSorted)

	// Mutate caller slices in place; memo entries must remain untouched.
	savedCanon := string(rawCanon)
	savedUnsorted := string(rawUnsorted)
	savedSorted := string(canonSorted)
	for i := range rawCanon {
		rawCanon[i] = '!'
		canonSame[i] = '?'
	}
	for i := range rawUnsorted {
		rawUnsorted[i] = '!'
		canonSorted[i] = '?'
	}

	gotSame, ok := memo.get([]byte(savedCanon))
	require.True(t, ok)
	require.Equal(t, savedCanon, gotSame)

	gotSorted, ok := memo.get([]byte(savedUnsorted))
	require.True(t, ok)
	require.Equal(t, savedSorted, gotSorted)

	// 2. Entry larger than shard budget is safely skipped without corrupting curBytes.
	huge := bytes.Repeat([]byte("a"), 8<<10)
	memo.putBytes(huge, huge)
	_, ok = memo.get(huge)
	require.False(t, ok)

	// 3. Concurrent putBytes + get under -race.
	docs := make([][]byte, 16)
	want := make([]string, 16)
	for i := range docs {
		docs[i] = []byte(fmt.Sprintf(`{"z":%d,"a":"%s"}`, i, strings.Repeat("m", 300+i*17)))
		want[i] = legacyNormalizeCompatSeedJSON(docs[i])
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 400; i++ {
				idx := (i + id) % len(docs)
				if got, hit := memo.get(docs[idx]); hit {
					if got != want[idx] {
						t.Errorf("memo mismatch for %d", idx)
						return
					}
					continue
				}
				memo.putBytes(docs[idx], []byte(want[idx]))
			}
		}(g)
	}
	wg.Wait()
}

func TestPprofHotspot1_CanonScratchPoolCapEnforcement(t *testing.T) {
	sc := &canonScratch{
		members: make([]canonMember, 0, canonScratchPoolMaxMembers+64),
		keyBuf:  make([]byte, 0, canonScratchPoolMaxKeyBuf+1024),
		strBuf:  make([]byte, 0, canonScratchPoolMaxStrBuf+1024),
		outBuf:  make([]byte, 0, canonScratchPoolMaxOutBuf+1024),
	}
	putCanonScratch(sc)
	require.LessOrEqual(t, cap(sc.members), canonScratchPoolMaxMembers)
	require.LessOrEqual(t, cap(sc.keyBuf), canonScratchPoolMaxKeyBuf)
	require.LessOrEqual(t, cap(sc.strBuf), canonScratchPoolMaxStrBuf)
	require.LessOrEqual(t, cap(sc.outBuf), canonScratchPoolMaxOutBuf)

	// Normal 128 KiB outBuf (<= 256 KiB cap) is retained rather than discarded.
	scMid := &canonScratch{
		members: make([]canonMember, 0, 32),
		keyBuf:  make([]byte, 0, 256),
		strBuf:  make([]byte, 0, 4096),
		outBuf:  make([]byte, 0, 128<<10),
	}
	putCanonScratch(scMid)
	require.Equal(t, 128<<10, cap(scMid.outBuf))
}

func TestPprofHotspot2_RequestedModelWriteSSEEdgeCasesAndPoolCap(t *testing.T) {
	t.Run("write_bytes_mixed_unchanged_rewritten_and_oversized_split", func(t *testing.T) {
		enabled := true
		c, recorder, finish := requestedModelWriterTestContext(t, "openai", &enabled)
		c.Status(http.StatusOK)
		c.Header("Content-Type", "text/event-stream")

		stream := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"a\"}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"b\"}\n\n" +
			"data: {\"id\":\"chatcmpl_1\",\"model\":\"upstream-a\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n" +
			"data: {\"id\":\"chatcmpl_2\",\"model\":\"client-model\",\"choices\":[{\"delta\":{\"content\":\"same\"}}]}\n\n" +
			"event: error\ndata: {\"type\":\"error\",\"model\":\"upstream-a\",\"error\":{\"message\":\"keep\"}}\n\n" +
			"data: " + strings.Repeat("x", requestedModelPendingLimit+16) + "\r\n\r\n" +
			"data: {\"id\":\"chatcmpl_3\",\"mod\\u0065l\":\"upstream-a\"}\n\n"

		// Feed via Write([]byte) in awkward chunk sizes so pending, coalescing,
		// scratch rewrite, and oversized bridge paths all run.
		raw := []byte(stream)
		for _, chunkSize := range []int{257, 4096} {
			rec := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(rec)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			fin := InstallRequestedModelResponse(ctx, "openai", "client-model", func() bool { return true })
			ctx.Status(http.StatusOK)
			ctx.Header("Content-Type", "text/event-stream")
			for off := 0; off < len(raw); off += chunkSize {
				part := raw[off:min(off+chunkSize, len(raw))]
				n, err := ctx.Writer.Write(part)
				require.NoError(t, err)
				require.Equal(t, len(part), n)
			}
			fin()
			// Calling finish twice must be a safe no-op (no double-put).
			fin()

			got := rec.Body.String()
			require.Contains(t, got, `"id":"chatcmpl_1","model":"client-model"`)
			require.Contains(t, got, `"id":"chatcmpl_2","model":"client-model"`)
			require.Contains(t, got, `event: error`+"\n"+`data: {"type":"error","model":"upstream-a"`)
			require.Contains(t, got, "data: "+strings.Repeat("x", requestedModelPendingLimit+16)+"\r\n\r\n")
			wantEsc := string(refRewriteSSEFrame([]byte("data: {\"id\":\"chatcmpl_3\",\"mod\\u0065l\":\"upstream-a\"}\n\n"), "openai", "client-model"))
			require.Contains(t, got, wantEsc)
		}

		// Also exercise 1-byte CRLF boundary writes across an oversized frame.
		recEdge := httptest.NewRecorder()
		ctxEdge, _ := gin.CreateTestContext(recEdge)
		ctxEdge.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		finEdge := InstallRequestedModelResponse(ctxEdge, "openai", "client-model", func() bool { return true })
		ctxEdge.Status(http.StatusOK)
		ctxEdge.Header("Content-Type", "text/event-stream")
		oversizedPrefix := []byte("data: " + strings.Repeat("x", requestedModelPendingLimit+4))
		for _, part := range [][]byte{oversizedPrefix, []byte("\r"), []byte("\n"), []byte("\r"), []byte("\n"), []byte("data: {\"model\":\"upstream-a\"}\n\n")} {
			n, err := ctxEdge.Writer.Write(part)
			require.NoError(t, err)
			require.Equal(t, len(part), n)
		}
		finEdge()
		require.True(t, strings.HasSuffix(recEdge.Body.String(), "\r\n\r\ndata: {\"model\":\"client-model\"}\n\n"))

		// Writing after finish() must remain memory-safe.
		_, err := c.Writer.Write([]byte("data: {\"model\":\"upstream-a\"}\n\n"))
		require.NoError(t, err)
		finish()
		finish()
		_, err = c.Writer.Write([]byte("data: {\"model\":\"upstream-a\"}\n\n"))
		require.NoError(t, err)
		require.Equal(t, 2, strings.Count(recorder.Body.String(), `"model":"client-model"`))
	})

	t.Run("oversized_pool_buf_is_capped", func(t *testing.T) {
		big := make([]byte, 0, requestedModelPendingRetainCap+4096)
		p := &big
		putRequestedModelBuf(p)
		require.LessOrEqual(t, cap(*p), requestedModelPendingRetainCap)
		require.Equal(t, 0, len(*p))
	})

	t.Run("concurrent_writers_race_safe", func(t *testing.T) {
		payload := []byte("data: {\"model\":\"upstream-x\",\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"plain\"}\n\n")
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 60; i++ {
					rec := httptest.NewRecorder()
					ctx, _ := gin.CreateTestContext(rec)
					ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
					fin := InstallRequestedModelResponse(ctx, "openai", "client-model", func() bool { return true })
					ctx.Status(http.StatusOK)
					ctx.Header("Content-Type", "text/event-stream")
					_, err := ctx.Writer.Write(payload[:17])
					if err != nil {
						t.Errorf("write part 1: %v", err)
						return
					}
					_, err = ctx.Writer.Write(payload[17:])
					if err != nil {
						t.Errorf("write part 2: %v", err)
						return
					}
					fin()
					if !strings.Contains(rec.Body.String(), `"model":"client-model"`) {
						t.Errorf("missing rewritten model")
						return
					}
				}
			}()
		}
		wg.Wait()
	})
}

func TestPprofHotspot3_LineRingWrapOverflowFailoverDetachedAndRace(t *testing.T) {
	t.Run("ring_pool_cap_drops_oversized_large_buf", func(t *testing.T) {
		r := &streamengine.LineRing{
			LargeBuf: make([]byte, 0, streamengine.LargeLinePoolCap+8192),
		}
		streamengine.PutLineRing(r)
		require.Nil(t, r.LargeBuf)

		rSmall := &streamengine.LineRing{
			LargeBuf: make([]byte, 128, 16*1024),
		}
		streamengine.PutLineRing(rSmall)
		require.Equal(t, 0, len(rSmall.LargeBuf))
		require.Equal(t, 16*1024, cap(rSmall.LargeBuf))
	})

	t.Run("ring_wrap_reasoning_image_search_and_slow_consumer", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		// Build a stream > 3x openAISSELineRingSize so the ring wraps repeatedly,
		// mixing reasoning deltas, text deltas, large >4KB lines, image & search items.
		var sb strings.Builder
		bigInstr := strings.Repeat("instruction ", 500) // ~6 KB (> 4 KB ack line)
		_, _ = fmt.Fprintf(&sb, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_ring_1\",\"model\":\"gpt-5.4\",\"instructions\":\"%s\",\"output\":[]}}\n\n", bigInstr)
		_, _ = sb.WriteString("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"rs_ring\",\"type\":\"reasoning\",\"summary\":[]}}\n\n")
		for i := 0; i < 180; i++ {
			_, _ = fmt.Fprintf(&sb, "event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"item_id\":\"rs_ring\",\"output_index\":0,\"summary_index\":0,\"delta\":\"reason_%03d_%s\"}\n\n", i, strings.Repeat("r", 140))
		}
		for i := 0; i < 240; i++ {
			_, _ = fmt.Fprintf(&sb, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_ring\",\"output_index\":1,\"content_index\":0,\"delta\":\"tok_%03d_%s\"}\n\n", i, strings.Repeat("t", 140))
		}
		_, _ = sb.WriteString("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":2,\"item\":{\"id\":\"img_1\",\"type\":\"image_generation_call\",\"size\":\"1024x1024\",\"result\":\"base64data\"}}\n\n")
		_, _ = sb.WriteString("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":3,\"item\":{\"id\":\"ws_1\",\"call_id\":\"call_ws_1\",\"type\":\"web_search_call\",\"status\":\"completed\"}}\n\n")
		_, _ = fmt.Fprintf(&sb, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ring_1\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[{\"id\":\"img_1\",\"type\":\"image_generation_call\",\"size\":\"1024x1024\",\"result\":\"base64data\"},{\"id\":\"ws_1\",\"call_id\":\"call_ws_1\",\"type\":\"web_search_call\",\"status\":\"completed\"}],\"usage\":{\"input_tokens\":50,\"output_tokens\":240,\"total_tokens\":290}}}\n\n")
		payload := []byte(sb.String())

		svc := &OpenAIGatewayService{
			cfg:           &config.Config{},
			toolCorrector: NewCodexToolCorrector(),
		}
		account := &Account{ID: 88, Name: "ring-test", Platform: PlatformOpenAI, Type: AccountTypeOAuth}

		var wg sync.WaitGroup
		for g := 0; g < 6; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for iter := 0; iter < 5; iter++ {
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
					resp := &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"text/event-stream"}},
						Body:       io.NopCloser(bytes.NewReader(payload)),
					}
					res, err := svc.handleStreamingResponseWithReasoning(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4", "high")
					if err != nil {
						t.Errorf("streaming failed: %v", err)
						return
					}
					if res.responseID != "resp_ring_1" || res.usage.OutputTokens != 240 || res.imageCount != 1 || res.searchCount != 1 {
						t.Errorf("unexpected result: id=%q out=%d img=%d search=%d", res.responseID, res.usage.OutputTokens, res.imageCount, res.searchCount)
						return
					}
					if len(res.imageOutputSizes) != 1 || res.imageOutputSizes[0] != "1024x1024" {
						t.Errorf("unexpected image sizes: %v", res.imageOutputSizes)
						return
					}
					if !strings.Contains(rec.Body.String(), "tok_239_") {
						t.Errorf("missing final text delta in output")
						return
					}
				}
			}()
		}
		wg.Wait()
	})

	t.Run("failover_error_body_detached_from_pooled_line_ring", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		svc := &OpenAIGatewayService{
			cfg:           &config.Config{},
			toolCorrector: NewCodexToolCorrector(),
		}
		account := &Account{ID: 89, Name: "failover-test", Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		failBody := `{"type":"response.failed","response":{"id":"resp_fail","status":"failed","error":{"code":"server_is_overloaded","message":"overloaded right now"}}}`
		failStream := "event: response.failed\ndata: " + failBody + "\n\n"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(failStream)),
		}
		_, err := svc.handleStreamingResponseWithReasoning(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4", "")
		var failoverErr *UpstreamFailoverError
		require.True(t, errors.As(err, &failoverErr), "expected UpstreamFailoverError, got %v", err)
		bodyBefore := append([]byte(nil), failoverErr.ResponseBody...)

		// Run another stream that reuses pooled line rings and overwrites largeBuf.
		otherStream := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_other\",\"model\":\"gpt-5.4\",\"status\":\"in_progress\",\"output\":[]}}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_other\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"
		for i := 0; i < 8; i++ {
			rec2 := httptest.NewRecorder()
			c2, _ := gin.CreateTestContext(rec2)
			c2.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			resp2 := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(otherStream)),
			}
			_, err2 := svc.handleStreamingResponseWithReasoning(context.Background(), resp2, c2, account, time.Now(), "gpt-5.4", "gpt-5.4", "")
			require.NoError(t, err2)
		}

		require.Equal(t, bodyBefore, failoverErr.ResponseBody, "failoverErr.ResponseBody must never alias pooled lineRing")
	})

	t.Run("slow_consumer_ring_overflow_fallback_preserves_all_deltas", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		// 120 deltas of ~3 KiB each (~360 KiB total, each <= 4 KiB async threshold)
		// with a slowed ResponseWriter forces the 32 KiB ring to fill and exercise
		// the overflow copy fallback cleanly under -race.
		var sb strings.Builder
		pad := strings.Repeat("x", 2900)
		for i := 0; i < 60; i++ {
			_, _ = fmt.Fprintf(&sb, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"chunk_%03d_%s\"}\n\n", i, pad)
		}
		_, _ = sb.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_slow\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":60}}}\n\n")
		payload := []byte(sb.String())

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Writer = &slowStepGinWriter{ResponseWriter: c.Writer, delay: 200 * time.Microsecond}

		svc := &OpenAIGatewayService{
			cfg:           &config.Config{},
			toolCorrector: NewCodexToolCorrector(),
		}
		account := &Account{ID: 90, Name: "slow-consumer", Platform: PlatformOpenAI, Type: AccountTypeOAuth}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(bytes.NewReader(payload)),
		}
		res, err := svc.handleStreamingResponseWithReasoning(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4", "")
		require.NoError(t, err)
		require.Equal(t, 60, res.usage.OutputTokens)
		body := rec.Body.String()
		for i := 0; i < 60; i++ {
			require.Contains(t, body, fmt.Sprintf("chunk_%03d_", i))
		}
	})
}

type slowStepGinWriter struct {
	gin.ResponseWriter
	delay time.Duration
	count int
}

func (w *slowStepGinWriter) Write(p []byte) (int, error) {
	w.count++
	if w.count%4 == 0 {
		time.Sleep(w.delay)
	}
	return w.ResponseWriter.Write(p)
}

func TestPprofHotspotAdversarial_LifetimeAndPoolSafety(t *testing.T) {
	t.Run("hotspot3_cyber_policy_and_ops_error_detached_from_pooled_ring", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		svc := &OpenAIGatewayService{
			cfg:           &config.Config{},
			toolCorrector: NewCodexToolCorrector(),
		}
		account := &Account{ID: 91, Name: "cyber-test", Platform: PlatformOpenAI, Type: AccountTypeOAuth}

		// Trigger cyber_policy response.failed (non-failover) where error.message has no escapes/redaction.
		wantMsg := "Request blocked by safety policy alpha_unique_marker"
		failStream := fmt.Sprintf("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_cyber\",\"status\":\"failed\",\"error\":{\"code\":\"cyber_policy\",\"message\":%q}}}\n\n", wantMsg)

		recA := httptest.NewRecorder()
		cA, _ := gin.CreateTestContext(recA)
		cA.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		respA := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(failStream)),
		}
		_, errA := svc.handleStreamingResponseWithReasoning(context.Background(), respA, cA, account, time.Now(), "gpt-5.4", "gpt-5.4", "")
		require.Error(t, errA)
		mark := GetOpsCyberPolicy(cA)
		require.NotNil(t, mark)

		// Also trigger a non-cyber non-failover error so OpsUpstreamErrorMessageKey is populated.
		wantErrMsg := "Invalid request schema beta_unique_marker"
		errStream := fmt.Sprintf("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_err\",\"status\":\"failed\",\"error\":{\"code\":\"invalid_request_error\",\"message\":%q}}}\n\n", wantErrMsg)
		recE := httptest.NewRecorder()
		cE, _ := gin.CreateTestContext(recE)
		cE.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		respE := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(errStream)),
		}
		_, errE := svc.handleStreamingResponseWithReasoning(context.Background(), respE, cE, account, time.Now(), "gpt-5.4", "gpt-5.4", "")
		require.Error(t, errE)

		// Now run other streams to reuse pooled openAISSELineRing and overwrite both largeBuf and ring.
		overwriteStream := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_over\",\"model\":\"gpt-5.4\",\"status\":\"in_progress\",\"padding\":\"" + strings.Repeat("Z", 500) + "\",\"output\":[]}}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"" + strings.Repeat("Q", 400) + "\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_over\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"
		for i := 0; i < 16; i++ {
			recB := httptest.NewRecorder()
			cB, _ := gin.CreateTestContext(recB)
			cB.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			respB := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(overwriteStream)),
			}
			_, errB := svc.handleStreamingResponseWithReasoning(context.Background(), respB, cB, account, time.Now(), "gpt-5.4", "gpt-5.4", "")
			require.NoError(t, errB)
		}

		require.Equal(t, wantMsg, mark.Message, "CyberPolicyMark.Message must not alias pooled lineRing")
		require.Equal(t, wantErrMsg, cE.GetString(OpsUpstreamErrorMessageKey), "OpsUpstreamErrorMessageKey must not alias pooled lineRing")
	})

	t.Run("hotspot3_image_delayed_size_key_detached_from_ring", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		svc := &OpenAIGatewayService{
			cfg:           &config.Config{},
			toolCorrector: NewCodexToolCorrector(),
		}
		account := &Account{ID: 92, Name: "img-size-test", Platform: PlatformOpenAI, Type: AccountTypeOAuth}

		var sb strings.Builder
		_, _ = sb.WriteString("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"start\"}\n\n")
		// First done event records id without size (c.seen populated, c.seenSizes absent).
		_, _ = sb.WriteString("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"img_delayed_1\",\"type\":\"image_generation_call\",\"result\":\"base64img\"}}\n\n")
		// Second event provides size for existing id -> inserts into c.seenSizes.
		_, _ = sb.WriteString("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"img_delayed_1\",\"type\":\"image_generation_call\",\"result\":\"base64img\",\"size\":\"1024x1536\"}}\n\n")
		// Flood > 2x ring size (64 KiB) of deltas to wrap and overwrite ring.ring completely.
		pad := strings.Repeat("W", 220)
		for i := 0; i < 300; i++ {
			_, _ = fmt.Fprintf(&sb, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"%s_%03d\"}\n\n", pad, i)
		}
		_, _ = sb.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_img\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":5,\"output_tokens\":5}}}\n\n")

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sb.String())),
		}
		res, err := svc.handleStreamingResponseWithReasoning(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4", "")
		require.NoError(t, err)
		require.Equal(t, 1, res.imageCount)
		require.Equal(t, []string{"1024x1536"}, res.imageOutputSizes, "c.seenSizes key must not alias ring buffer")
	})

	t.Run("hotspot3_fallback_payload_event_type_detached_from_backing_bytes", func(t *testing.T) {
		for _, tc := range []struct {
			raw  string
			want string
		}{
			{`{"k\n":1,"type":"response.completed"}`, "response.completed"},
			{`{"k\n":1,"type":"custom.vendor.event"}`, "custom.vendor.event"},
		} {
			buf := []byte(tc.raw)
			frame := parseOpenAISSEDataFrame(buf, "")
			for i := range buf {
				buf[i] = 'X'
			}
			require.Equal(t, tc.want, frame.payloadEventType, "payloadEventType must not alias backing bytes")
			require.Equal(t, tc.want, frame.eventType, "eventType must not alias backing bytes")
		}
	})

	t.Run("hotspot3_deepseek_inline_filter_and_calls_detached_from_backing_bytes", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		var st deepSeekPassthrough

		// Partial <think> tag arrives in a mutable buffer (simulating ring reuse).
		buf1 := []byte(`{"type":"response.output_text.delta","delta":"<thi"}`)
		_, _, _, drop := st.rewrite(c, "response.output_text.delta", buf1)
		require.True(t, drop)
		// Overwrite buf1 before next delta arrives.
		for i := range buf1 {
			buf1[i] = 'X'
		}
		buf2 := []byte(`{"type":"response.output_text.delta","delta":"nk>secret</think>visible"}`)
		before, _, next, drop2 := st.rewrite(c, "response.output_text.delta", buf2)
		require.False(t, drop2)
		require.NotEmpty(t, before, "reasoning events must be emitted even after prior buffer was overwritten")
		require.Contains(t, string(next), `"delta":"visible"`)

		// DSML tool call remembered in st.calls must survive buffer overwrite.
		var st2 deepSeekPassthrough
		dsmlBuf := []byte("{\"type\":\"response.output_text.done\",\"text\":\"<｜DSML｜function_calls><｜DSML｜invoke name=\\\"read_file\\\"><｜DSML｜parameter name=\\\"path\\\">main.go</｜DSML｜parameter></｜DSML｜invoke></｜DSML｜function_calls>\"}")
		_, _, _, _ = st2.rewrite(c, "response.output_text.done", dsmlBuf)
		require.Len(t, st2.calls, 1)
		for i := range dsmlBuf {
			dsmlBuf[i] = 'Y'
		}
		require.Equal(t, "read_file", st2.calls[0].Name)
		require.Contains(t, st2.calls[0].Arguments, "main.go")
	})

	t.Run("hotspot2_oversized_reset_does_not_poison_pool_with_zero_cap_slice", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		w := &requestedModelResponseWriter{
			ResponseWriter: c.Writer,
			protocol:       "openai",
			model:          "client-model",
			enabled:        func() bool { return true },
		}
		w.ensurePending(requestedModelPendingRetainCap + 4096)
		p := w.pendingPoolBuf
		require.NotNil(t, p)
		w.resetPending()
		// A nil/zero-cap slice must never be placed into requestedModelBufPool.
		got := getRequestedModelBuf()
		defer putRequestedModelBuf(got)
		require.GreaterOrEqual(t, cap(*got), requestedModelBufPoolInitCap, "pool must never return a zero-cap nil slice")

		// Same check for oversized scratch reset.
		_ = w.ensureScratch(requestedModelPendingRetainCap + 4096)
		w.resetScratch()
		got2 := getRequestedModelBuf()
		defer putRequestedModelBuf(got2)
		require.GreaterOrEqual(t, cap(*got2), requestedModelBufPoolInitCap, "pool must never return a zero-cap nil slice after scratch reset")
	})

	t.Run("hotspot1_memo_putbytes_empty_slice_is_safe_noop", func(t *testing.T) {
		memo := newCompatSeedMemo(4, 16<<10)
		memo.putBytes([]byte("abc"), nil)
		memo.putBytes(nil, []byte("abc"))
		_, ok := memo.get([]byte("abc"))
		require.False(t, ok)
	})

	t.Run("hotspot2_write_string_pending_oversized_reports_short_write", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		sw := &shortWriteGinWriter{ResponseWriter: c.Writer, maxBytes: 16}
		w := &requestedModelResponseWriter{
			ResponseWriter: sw,
			protocol:       "openai",
			model:          "client-model",
			enabled:        func() bool { return true },
		}
		c.Status(http.StatusOK)
		c.Header("Content-Type", "text/event-stream")
		_, err := w.WriteString("data: partial")
		require.NoError(t, err)
		_, err = w.WriteString(strings.Repeat("x", requestedModelPendingLimit+10))
		require.ErrorIs(t, err, io.ErrShortWrite)
		w.finish()
	})
}

type shortWriteGinWriter struct {
	gin.ResponseWriter
	maxBytes int
}

func (w *shortWriteGinWriter) Write(p []byte) (int, error) {
	if len(p) > w.maxBytes {
		return w.maxBytes, nil
	}
	return len(p), nil
}
