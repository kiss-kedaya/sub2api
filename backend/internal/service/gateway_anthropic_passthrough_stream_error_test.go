package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// A transmitted terminal error must remain a failed Forward result while
// retaining observed usage and the original upstream event.
func TestGatewayService_AnthropicAPIKeyPassthrough_StreamErrorEventIsTerminal(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	svc := &GatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
		},
		rateLimitService: &RateLimitService{},
	}

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body: io.NopCloser(strings.NewReader(strings.Join([]string{
			`data: {"type":"message_start","message":{"usage":{"input_tokens":11}}}`, "",
			`event: error`,
			`data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, "",
		}, "\n"))),
	}

	result, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(
		context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-3-7-sonnet-20250219",
	)
	var streamFailure *AnthropicPassthroughStreamError
	require.ErrorAs(t, err, &streamFailure)
	require.Equal(t, 529, streamFailure.StatusCode)
	require.True(t, streamFailure.ResponseWritten)
	require.NotNil(t, result)
	require.Equal(t, 11, result.usage.InputTokens)
	require.Contains(t, rec.Body.String(), "overloaded_error")
	require.NotContains(t, rec.Body.String(), "Upstream request failed")

	streamErr, ok := GetOpsStreamError(c)
	require.True(t, ok)
	require.Equal(t, 529, streamErr.IntendedStatus)
	require.Equal(t, "overloaded_error", streamErr.ErrType)
	require.True(t, streamErr.CountTowardsSLA)
}

func TestAnthropicPassthroughForwardStreamErrorsPreserveFailureAndUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const relayPayload = `{"error":{"message":"stream relay failure: scanner_error: unexpected EOF","type":"relay_stream_error"},"type":"error"}`
	const explicitPayload = `{"type":"error","error":{"type":"relay_stream_error","message":"upstream interrupted","status_code":500}}`
	const noTypePayload = `{"error":{"type":"relay_stream_error","message":"upstream interrupted"},"status_code":500}`
	const multilinePayload = "{\n\"error\":{\"type\":\"relay_stream_error\",\"message\":\"upstream interrupted\",\"status_code\":500},\n\"type\":\"error\"}"
	const usagePrefix = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":11,\"cache_read_input_tokens\":7}}}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":3}}\n\n"

	for _, tc := range []struct {
		name       string
		payload    string
		frame      string
		status     int
		withUsage  bool
		trailing   string
		readErr    error
		failClient bool
	}{
		{name: "explicit 500", payload: explicitPayload, frame: "event: error\ndata: " + explicitPayload + "\n\n", status: 500, withUsage: true},
		{name: "relay without status remains 502", payload: relayPayload, frame: "event: error\ndata: " + relayPayload + "\n\n", status: 502, withUsage: true},
		{name: "later message stop cannot erase failure", payload: explicitPayload, frame: "event: error\ndata: " + explicitPayload + "\n\n", status: 500, withUsage: true,
			trailing: "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":999}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"},
		{name: "error followed by unexpected EOF", payload: explicitPayload, frame: "event: error\ndata: " + explicitPayload + "\n\n", status: 500, withUsage: true, readErr: io.ErrUnexpectedEOF},
		{name: "no trailing blank line", payload: explicitPayload, frame: "event: error\ndata: " + explicitPayload, status: 500, withUsage: true},
		{name: "no trailing blank line and unexpected EOF", payload: explicitPayload, frame: "event: error\ndata: " + explicitPayload, status: 500, withUsage: true, readErr: io.ErrUnexpectedEOF},
		{name: "named error without root type", payload: noTypePayload, frame: "event:error\ndata: " + noTypePayload + "\n\n", status: 500, withUsage: true},
		{name: "multiline named error", payload: multilinePayload, frame: "event: error\ndata: {\ndata: \"error\":{\"type\":\"relay_stream_error\",\"message\":\"upstream interrupted\",\"status_code\":500},\ndata: \"type\":\"error\"}\n\n", status: 500, withUsage: true},
		{name: "data only error", payload: relayPayload, frame: "data: " + relayPayload + "\n\n", status: 502, withUsage: true},
		{name: "bare JSON error", payload: relayPayload, frame: relayPayload + "\n\n", status: 502, withUsage: true},
		{name: "no usage is not fabricated", payload: relayPayload, frame: "event: error\ndata: " + relayPayload + "\n\n", status: 502},
		{name: "client write failure retains observed usage", payload: explicitPayload, frame: "event: error\ndata: " + explicitPayload + "\n\n", status: 500, withUsage: true, failClient: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			if tc.failClient {
				c.Writer = &failWriteResponseWriter{ResponseWriter: c.Writer}
			}
			prefix := ""
			if tc.withUsage {
				prefix = usagePrefix
			}
			upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_passthrough_error"}},
				Body:       &streamReadCloser{payload: []byte(prefix + tc.frame + tc.trailing), err: tc.readErr},
			}}
			svc := newForwardPartialUsageServiceForTest(upstream)
			body := []byte(`{"model":"claude-3-7-sonnet-20250219","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
			result, err := svc.Forward(context.Background(), c, newAnthropicAPIKeyAccountForTest(), &ParsedRequest{
				Body: NewRequestBodyRef(body), Model: "claude-3-7-sonnet-20250219", Stream: true,
			})

			var streamFailure *AnthropicPassthroughStreamError
			require.ErrorAs(t, err, &streamFailure)
			require.Equal(t, tc.status, streamFailure.StatusCode)
			require.Equal(t, tc.payload, streamFailure.RawData)
			require.Equal(t, !tc.failClient, streamFailure.ResponseWritten)
			var failover *UpstreamFailoverError
			require.False(t, errors.As(err, &failover), "an already accepted failed stream must not replay")
			if tc.withUsage {
				require.NotNil(t, result)
				require.True(t, result.NonBillableUpstreamError, "explicit upstream errors retain usage but do not charge")
				require.Equal(t, 11, result.Usage.InputTokens)
				require.Equal(t, 7, result.Usage.CacheReadInputTokens)
				require.Equal(t, 3, result.Usage.OutputTokens, "usage after the first terminal error must be ignored")
				require.Equal(t, tc.failClient, result.ClientDisconnect)
			} else {
				require.Nil(t, result, "a stream with no observed usage cannot invent billable tokens")
			}
			marker, ok := GetOpsStreamError(c)
			require.True(t, ok)
			require.Equal(t, tc.status, marker.IntendedStatus)
			require.True(t, marker.CountTowardsSLA)
			if !tc.failClient {
				expectedFrame := strings.TrimRight(tc.frame, "\n") + "\n\n"
				require.Equal(t, prefix+expectedFrame, rec.Body.String(), "preserve the original error and finish only that event")
				require.NotContains(t, rec.Body.String(), "Upstream request failed")
				require.NotContains(t, rec.Body.String(), "message_stop")
			}
		})
	}
}

func TestAnthropicStreamErrorPayload_DetectsBareJSONAndSSE(t *testing.T) {
	payload, ok := anthropicStreamErrorPayload(`data: {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
	require.True(t, ok)
	require.Contains(t, payload, "overloaded_error")

	_, ok = anthropicStreamErrorPayload(`{"error":{"type":"overloaded_error","message":"Overloaded"},"type":"error"}`)
	require.True(t, ok)

	_, ok = anthropicStreamErrorPayload(`data: {"type":"content_block_delta","delta":{"text":"hi"}}`)
	require.False(t, ok)
	_, ok = anthropicStreamErrorPayload(`event: message_stop`)
	require.False(t, ok)
}

func TestAnthropicPassthroughOversizedErrorRemainsFailedAndRetainsUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const usagePrefix = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":11}}}\n\n"
	for _, named := range []bool{true, false} {
		t.Run(fmt.Sprintf("named=%t", named), func(t *testing.T) {
			var source io.Reader
			var flood *repeatingErrorDataReader
			if named {
				flood = &repeatingErrorDataReader{line: "data: \"synthetic-private-provider-diagnostic\",\n"}
				source = io.MultiReader(strings.NewReader(usagePrefix+"event: error\n"), flood)
			} else {
				payload := `data: {"type":"error","error":{"message":"synthetic-private-provider-diagnostic` + strings.Repeat("x", anthropicPassthroughMaxErrorEventBytes) + `"}}` + "\n\n"
				source = strings.NewReader(usagePrefix + payload)
			}
			upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(source),
			}}
			svc := newForwardPartialUsageServiceForTest(upstream)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			result, err := svc.Forward(context.Background(), c, newAnthropicAPIKeyAccountForTest(), &ParsedRequest{
				Body:  NewRequestBodyRef([]byte(`{"model":"claude-3-7-sonnet-20250219","stream":true,"messages":[{"role":"user","content":"hello"}]}`)),
				Model: "claude-3-7-sonnet-20250219", Stream: true,
			})
			var failure *AnthropicPassthroughStreamError
			require.ErrorAs(t, err, &failure)
			require.Equal(t, http.StatusBadGateway, failure.StatusCode)
			require.False(t, failure.ResponseWritten, "the handler owns the single fallback error frame")
			require.Empty(t, failure.RawData, "oversized diagnostics cannot leak into logs")
			var retry *UpstreamFailoverError
			require.False(t, errors.As(err, &retry), "oversized terminal errors cannot replay accepted work")
			require.NotNil(t, result)
			require.True(t, result.NonBillableUpstreamError)
			require.Equal(t, 11, result.Usage.InputTokens)
			require.Equal(t, usagePrefix, recorder.Body.String())
			require.NotContains(t, recorder.Body.String(), "synthetic-private-provider-diagnostic")
			marker, ok := GetOpsStreamError(c)
			require.True(t, ok)
			require.Equal(t, http.StatusBadGateway, marker.IntendedStatus)
			require.True(t, marker.CountTowardsSLA)
			if flood != nil {
				require.LessOrEqual(t, flood.read, anthropicPassthroughMaxErrorEventBytes+8192)
			}
		})
	}
}

func TestAnthropicPassthroughErrorLimitDoesNotCapNormalModelOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	largeText := strings.Repeat("x", anthropicPassthroughMaxErrorEventBytes+128)
	wire := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"" + largeText + "\"}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	upstream := &anthropicHTTPUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire)),
	}}
	svc := newForwardPartialUsageServiceForTest(upstream)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	result, err := svc.Forward(context.Background(), c, newAnthropicAPIKeyAccountForTest(), &ParsedRequest{
		Body:  NewRequestBodyRef([]byte(`{"model":"claude-3-7-sonnet-20250219","stream":true,"messages":[{"role":"user","content":"hello"}]}`)),
		Model: "claude-3-7-sonnet-20250219", Stream: true,
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, wire, recorder.Body.String())
}

func TestDetectGluedAnthropicSSEErrorHeader(t *testing.T) {
	t.Run("detects truncated delta with glued event: error", func(t *testing.T) {
		hdr, ok := detectGluedAnthropicSSEErrorHeader(`{"type":"content_block_delta","index":1,"deevent: error`)
		require.True(t, ok)
		require.Equal(t, "event: error", hdr)
	})

	t.Run("detects glued event:error without space", func(t *testing.T) {
		hdr, ok := detectGluedAnthropicSSEErrorHeader(`{"type":"content_block_delta","index":1,"deevent:error`)
		require.True(t, ok)
		require.Equal(t, "event: error", hdr)
	})

	t.Run("ignores legitimate JSON text mentioning event: error", func(t *testing.T) {
		_, ok := detectGluedAnthropicSSEErrorHeader(`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"event: error"}}`)
		require.False(t, ok)
	})

	t.Run("ignores normal truncated delta without glued error header", func(t *testing.T) {
		_, ok := detectGluedAnthropicSSEErrorHeader(`{"type":"content_block_delta","index":1,"de`)
		require.False(t, ok)
	})
}

func TestAnthropicPassthrough_GluedEventErrorAndPartialFrameProtection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const prefix = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":11}}}\n\n"

	t.Run("glued event: error followed by upstream error data drops corrupt delta", func(t *testing.T) {
		const errPayload = `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`
		wire := prefix +
			"event: content_block_delta\n" +
			`data: {"type":"content_block_delta","index":1,"deevent: error` + "\n" +
			"data: " + errPayload + "\n\n"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wire)),
		}

		res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-5")
		var streamFailure *AnthropicPassthroughStreamError
		require.ErrorAs(t, err, &streamFailure)
		require.Equal(t, 529, streamFailure.StatusCode)
		require.True(t, streamFailure.ResponseWritten)
		require.NotNil(t, res)
		require.Equal(t, 11, res.usage.InputTokens)
		got := rec.Body.String()
		require.NotContains(t, got, "deevent")
		require.NotContains(t, got, "content_block_delta")
		require.Equal(t, prefix+"event: error\ndata: "+errPayload+"\n\n", got)
	})

	t.Run("glued event: error followed by EOF synthesizes valid error JSON", func(t *testing.T) {
		wire := prefix +
			"event: content_block_delta\n" +
			`data: {"type":"content_block_delta","index":1,"deevent: error` + "\n\n"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wire)),
		}

		_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-5")
		var streamFailure *AnthropicPassthroughStreamError
		require.ErrorAs(t, err, &streamFailure)
		require.Equal(t, http.StatusBadGateway, streamFailure.StatusCode)
		require.True(t, streamFailure.ResponseWritten)
		got := rec.Body.String()
		require.NotContains(t, got, "deevent")
		require.NotContains(t, got, "content_block_delta")
		require.Equal(t, prefix+"event: error\ndata: "+anthropicSSEInterruptedErrorPayload+"\n\n", got)
	})

	t.Run("mid-event unexpected EOF drops unclosed partial event instead of leaking it", func(t *testing.T) {
		wire := prefix +
			"event: content_block_delta\n" +
			`data: {"type":"content_block_delta","index":1,"de`

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       &streamReadCloser{payload: []byte(wire), err: io.ErrUnexpectedEOF},
		}

		res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-5")
		require.ErrorContains(t, err, "stream read error")
		require.NotNil(t, res)
		require.Equal(t, prefix, rec.Body.String(), "truncated delta must never leak onto the client wire")
	})

	t.Run("mid-event clean EOF without terminal event drops unclosed partial event", func(t *testing.T) {
		wire := prefix +
			"event: content_block_delta\n" +
			`data: {"type":"content_block_delta","index":1,"de`

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wire)),
		}

		_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-5")
		require.ErrorContains(t, err, "missing terminal event")
		require.Equal(t, prefix, rec.Body.String())
	})

	t.Run("valid delta without blank line before unexpected EOF closes boundary cleanly", func(t *testing.T) {
		const delta = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n"
		wire := prefix + delta

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       &streamReadCloser{payload: []byte(wire), err: io.ErrUnexpectedEOF},
		}

		_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-5")
		require.ErrorContains(t, err, "stream read error")
		require.Equal(t, prefix+delta+"\n", rec.Body.String(), "valid delta must terminate with blank line before handler appends fallback error")
	})

	t.Run("terminal message_stop without trailing blank line still flushes cleanly", func(t *testing.T) {
		wire := prefix + "event: message_stop\ndata: {\"type\":\"message_stop\"}"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wire)),
		}

		res, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-5")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Equal(t, prefix+"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", rec.Body.String())
	})

	t.Run("error event with only comment metadata synthesizes valid error JSON", func(t *testing.T) {
		wire := prefix + "event: error\n: upstream heartbeat\n\n"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wire)),
		}

		_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-5")
		var streamErr *AnthropicPassthroughStreamError
		require.ErrorAs(t, err, &streamErr)
		require.Equal(t, anthropicSSEInterruptedErrorPayload, streamErr.RawData)
		require.Equal(t, prefix+"event: error\n: upstream heartbeat\ndata: "+anthropicSSEInterruptedErrorPayload+"\n\n", rec.Body.String())
	})

	t.Run("truncated message_stop data at EOF is discarded and treated as incomplete", func(t *testing.T) {
		wire := prefix + "event: message_stop\ndata: {\"type\":\"mes"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wire)),
		}

		_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-5")
		require.ErrorContains(t, err, "missing terminal event")
		require.Equal(t, prefix, rec.Body.String())
	})

	t.Run("message_stop header without data at EOF is discarded and treated as incomplete", func(t *testing.T) {
		wire := prefix + "event: message_stop\n"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		svc := &GatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wire)),
		}

		_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, &Account{ID: 1}, time.Now(), "claude-sonnet-4-5")
		require.ErrorContains(t, err, "missing terminal event")
		require.Equal(t, prefix, rec.Body.String())
	})
}
