package zerooutputdiag

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZeroOutputDiag_FastScanInvariantsAndEscapes(t *testing.T) {
	t.Run("finish_reason_whitespace_and_null_vs_non_null", func(t *testing.T) {
		require.False(t, scanNonNullFinishReason([]byte(`{"choices":[{"delta":{"content":"hi"},"finish_reason":null}]}`)))
		require.False(t, scanNonNullFinishReason([]byte(`{"choices":[{"delta":{"content":"hi"},"finish_reason" : null}]}`)))
		require.False(t, scanNonNullFinishReason([]byte(`{"choices":[{"delta":{"content":"hi"},"finish_reason":""}]}`)))
		require.False(t, scanNonNullFinishReason([]byte(`{"choices":[{"delta":{"content":"\"finish_reason\":\"stop\""},"finish_reason":null}]}`)))
		require.True(t, scanNonNullFinishReason([]byte(`{"choices":[{"delta":{},"finish_reason" : "stop"}]}`)))
		require.True(t, scanNonNullFinishReason([]byte(`{"candidates":[{"finishReason" : "STOP"}]}`)))
	})

	t.Run("anthropic_content_block_start_tool_use_and_escaped_deltas", func(t *testing.T) {
		body := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":10}}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"search","input":{}}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"q\":\"go\"}"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"  \n\t  "}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"\u0048ello\n"}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","index":2,"delta":{"\u0074hinking":"deep thought"}}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":15}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
		}, "\n")

		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "http://example.test/v1/messages", nil)
		_, attempt := StartAttempt(req)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(int64(len(body)), true)
		require.NotNil(t, snap)
		require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
		require.Equal(t, "tool_use", snap.StopReason)
		require.True(t, snap.SawTerminalEvent)
		require.True(t, snap.HasRawUsage)
		// "search"(6) + `{"q":"go"}`(10) + whitespace-only(0) + "Hello"(5) + "deep thought"(12) = 33
		require.Equal(t, int64(33), snap.DeliveredContentBytes)
	})

	t.Run("chat_completions_cross_chunk_split_tail_and_refusal", func(t *testing.T) {
		var buf bytes.Buffer
		for i := 0; i < 600; i++ {
			_, _ = buf.WriteString(`data: {"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"tok"},"finish_reason":null}]}` + "\n\n")
		}
		// Add whitespace-padded final chunk split across TCP reads.
		_, _ = buf.WriteString(`data: {   "id": "chatcmpl-1",   "choices": [ { "index": 0, "delta": { "refusal": "nope" }, "finish_reason" : "content_filter" } ], "usage": {"prompt_tokens":10,"completion_tokens":600} }` + "\n\n")
		_, _ = buf.WriteString("data: [DONE]\n\n")
		raw := buf.Bytes()

		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "http://example.test/v1/chat/completions", nil)
		_, attempt := StartAttempt(req)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(&fixedChunkReader{data: raw, chunkSize: 37}),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(int64(len(raw)), true)
		require.NotNil(t, snap)
		require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
		require.Equal(t, int64(600*3+4), snap.DeliveredContentBytes)
		require.Equal(t, "content_filter", snap.StopReason)
		require.True(t, snap.SawTerminalEvent)
		require.True(t, snap.HasRawUsage)
		require.True(t, snap.BodyTruncated)
		require.Contains(t, snap.UpstreamBody, "data: [DONE]")
	})

	t.Run("openai_responses_whitespace_delta_stays_accepted", func(t *testing.T) {
		body := strings.Join([]string{
			`event: response.created`,
			`data: {"type":"response.created","response":{"id":"resp_1"}}`,
			``,
			`event: response.reasoning_summary_text.delta`,
			`data: {"type":"response.reasoning_summary_text.delta","delta":" \n\t "}`,
			``,
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"ok"}`,
			``,
			`event: response.completed`,
			`data: {"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":5,"output_tokens":1}}}`,
			``,
		}, "\n")
		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "http://example.test/v1/responses", nil)
		_, attempt := StartAttempt(req)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(int64(len(body)), true)
		require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
		require.Equal(t, int64(2), snap.DeliveredContentBytes)
		require.True(t, snap.SawTerminalEvent)
		require.True(t, snap.HasRawUsage)
	})
}

type fixedChunkReader struct {
	data      []byte
	pos       int
	chunkSize int
}

func (r *fixedChunkReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := min(len(p), r.chunkSize)
	if rem := len(r.data) - r.pos; n > rem {
		n = rem
	}
	copy(p[:n], r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

func buildBenchAnthropicSSE(events int) []byte {
	var buf bytes.Buffer
	_, _ = buf.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":100}}}\n\n")
	for i := 0; i < events; i++ {
		_, _ = buf.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"token_" + strconv.Itoa(i) + " \"}}\n\n")
	}
	_, _ = buf.WriteString("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1000}}\n\n")
	_, _ = buf.WriteString("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	return buf.Bytes()
}

func buildBenchChatSSE(events int) []byte {
	var buf bytes.Buffer
	for i := 0; i < events; i++ {
		_, _ = buf.WriteString("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"token_" + strconv.Itoa(i) + " \"},\"finish_reason\":null}]}\n\n")
	}
	_, _ = buf.WriteString("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":1000}}\n\n")
	_, _ = buf.WriteString("data: [DONE]\n\n")
	return buf.Bytes()
}

func buildBenchResponsesSSE(events int) []byte {
	var buf bytes.Buffer
	_, _ = buf.WriteString("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\"}}\n\n")
	for i := 0; i < events; i++ {
		_, _ = buf.WriteString("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":" + strconv.Itoa(i+1) + ",\"delta\":\"token_" + strconv.Itoa(i) + " \"}\n\n")
	}
	_, _ = buf.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"usage\":{\"input_tokens\":100,\"output_tokens\":1000}}}\n\n")
	return buf.Bytes()
}

func buildBenchChatSSEWithNullUsage(events int) []byte {
	var buf bytes.Buffer
	for i := 0; i < events; i++ {
		_, _ = buf.WriteString("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"token_" + strconv.Itoa(i) + " \"},\"finish_reason\":null}],\"usage\":null}\n\n")
	}
	_, _ = buf.WriteString("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":1000}}\n\n")
	_, _ = buf.WriteString("data: [DONE]\n\n")
	return buf.Bytes()
}

func TestZeroOutputDiag_LazyUsageScrubAndNullUsageFastSkip(t *testing.T) {
	cap := NewCapture()
	ctx := WithCapture(context.Background(), cap)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.test/v1/chat/completions", nil)
	_, attempt := StartAttempt(req)

	raw := strings.Join([]string{
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}],"usage":null}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage": { "prompt_tokens": 12, "completion_tokens": 3, "api_key": "secret-tok-123" } }`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(raw)),
	}
	attempt.ObserveResponse(resp, nil)
	_, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	// Before Snapshot/RawUsageJSON, usage candidate is deferred and not yet regex-scrubbed.
	attempt.mu.Lock()
	require.False(t, attempt.rawUsageResolved)
	require.NotEmpty(t, attempt.rawUsagePending)
	require.Empty(t, attempt.rawUsageJSON)
	attempt.mu.Unlock()

	gotRaw := attempt.RawUsageJSON()
	require.Contains(t, string(gotRaw), `"prompt_tokens":12`)
	require.NotContains(t, string(gotRaw), "secret-tok-123")
	require.Contains(t, string(gotRaw), `"api_key":"[redacted]"`)

	// Second call hits cached result and Snapshot matches.
	snap := cap.Snapshot(int64(len(raw)), true)
	require.NotNil(t, snap)
	require.True(t, snap.HasRawUsage)
	require.Equal(t, string(gotRaw), string(snap.RawUsageJSON))
}

func TestZeroOutputDiag_OversizedLaterUsageDoesNotClobberPriorValidPending(t *testing.T) {
	cap := NewCapture()
	ctx := WithCapture(context.Background(), cap)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://example.test/v1/chat/completions", nil)
	_, attempt := StartAttempt(req)

	// First frame carries a valid small usage object (deferred into rawUsagePending);
	// second frame carries an oversized >2KB usage object (2500B <= 4096B) that
	// fails MaxRawUsageJSONBytes compaction and must NOT clobber the earlier valid usage.
	oversizedPad := strings.Repeat("x", 2400)
	raw := strings.Join([]string{
		`data: {"id":"c1","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`,
		``,
		`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":99,"completion_tokens":99,"blob":"` + oversizedPad + `"}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(raw)),
	}
	attempt.ObserveResponse(resp, nil)
	_, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	snap := cap.Snapshot(int64(len(raw)), true)
	require.NotNil(t, snap)
	require.True(t, snap.HasRawUsage, "oversized later usage frame must not clobber earlier valid pending usage")
	require.Contains(t, string(snap.RawUsageJSON), `"prompt_tokens":10`)
	require.Contains(t, string(snap.RawUsageJSON), `"completion_tokens":5`)
}

func BenchmarkZeroOutputDiag_SSE1000(b *testing.B) {
	streams := []struct {
		name string
		data []byte
	}{
		{"anthropic_1000", buildBenchAnthropicSSE(1000)},
		{"chat_1000", buildBenchChatSSE(1000)},
		{"chat_1000_usage_null", buildBenchChatSSEWithNullUsage(1000)},
		{"responses_1000", buildBenchResponsesSSE(1000)},
	}
	for _, tc := range streams {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.data)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				a := &Attempt{upstreamStatus: http.StatusOK, upstreamProgress: UpstreamProgressNone}
				for off := 0; off < len(tc.data); off += 4096 {
					end := min(off+4096, len(tc.data))
					a.appendBody(tc.data[off:end])
				}
			}
		})
	}
}
