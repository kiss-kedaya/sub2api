//go:build unit

package zerooutputdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestCaptureHeadTailBoundingAndUTF8Sanitization(t *testing.T) {
	cap := NewCapture()
	req, err := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/responses", nil)
	require.NoError(t, err)
	req, attempt := StartAttempt(req)

	// Build a 24KB body containing NUL bytes, invalid UTF-8, and sensitive tokens.
	skToken := "sk-" + strings.Repeat("a", 24)
	uakToken := "uak_" + strings.Repeat("b", 16)
	aizaToken := "AIza" + strings.Repeat("C", 24)
	bearerToken := "Bearer " + strings.Repeat("d", 20)

	headPart := "event: response.created\ndata: {\"type\":\"response.created\",\"tok\":\"" + skToken + "\"}\n\x00\xff\xfe" + strings.Repeat("H", 13000)
	midPart := strings.Repeat("M", 5000)
	tailPart := "\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"u\":\"" + uakToken + "\",\"g\":\"" + aizaToken + "\",\"auth\":\"" + bearerToken + "\"}\n"
	fullBody := headPart + midPart + tailPart

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"X-Request-Id":       {"up-req-123"},
			"Content-Type":       {"text/event-stream"},
			"Authorization":      {"Bearer " + strings.Repeat("z", 24)},
			"Set-Cookie":         {"sid=secret-cookie"},
			"Proxy-Authenticate": {"Basic realm=secret"},
			"X-Api-Key":          {"api-key-value"},
			"X-Goog-Api-Key":     {"goog-key-value"},
			"Cf-Access-Jwt":      {"cf-secret"},
		},
		Body: io.NopCloser(strings.NewReader(fullBody)),
	}
	attempt.ObserveResponse(resp, nil)
	_, err = io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	snap := cap.Snapshot(39, true)
	require.NotNil(t, snap)
	require.True(t, snap.RequestWritten)
	require.Equal(t, http.StatusOK, snap.UpstreamStatus)
	require.Equal(t, "up-req-123", snap.UpstreamRequestID)
	require.Equal(t, int64(len(fullBody)), snap.BodyBytesTotal)
	require.Equal(t, int64(len(fullBody)), snap.ResponseBytes)
	require.Equal(t, int64(39), snap.DownstreamBytes)
	require.True(t, snap.BodyTruncated)
	require.True(t, snap.BodyEOF)
	require.Equal(t, 2, snap.SSEEventCount)
	require.Equal(t, "response.completed", snap.LastSSEEventType)
	require.LessOrEqual(t, len(snap.UpstreamBody), MaxBodySnippetBytes)
	require.True(t, utf8.ValidString(snap.UpstreamBody))
	require.NotContains(t, snap.UpstreamBody, "\x00")
	require.NotContains(t, snap.UpstreamBody, skToken)
	require.NotContains(t, snap.UpstreamBody, uakToken)
	require.NotContains(t, snap.UpstreamBody, aizaToken)
	require.NotContains(t, snap.UpstreamBody, bearerToken)
	require.Contains(t, snap.UpstreamBody, "sk-[redacted]")
	require.Contains(t, snap.UpstreamBody, "uak_[redacted]")
	require.Contains(t, snap.UpstreamBody, "AIza[redacted]")
	require.Contains(t, snap.UpstreamBody, "Bearer [redacted]")
	require.Contains(t, snap.UpstreamBody, "...[truncated ")

	require.LessOrEqual(t, len(snap.UpstreamHeaders), MaxHeadersJSONBytes)
	var hdr map[string]string
	require.NoError(t, json.Unmarshal(snap.UpstreamHeaders, &hdr))
	require.Equal(t, "up-req-123", hdr["X-Request-Id"])
	require.Equal(t, "text/event-stream", hdr["Content-Type"])
	require.Equal(t, "[redacted]", hdr["Authorization"])
	require.Equal(t, "[redacted]", hdr["Set-Cookie"])
	require.Equal(t, "[redacted]", hdr["Proxy-Authenticate"])
	require.Equal(t, "[redacted]", hdr["X-Api-Key"])
	require.Equal(t, "[redacted]", hdr["X-Goog-Api-Key"])
	require.Equal(t, "[redacted]", hdr["Cf-Access-Jwt"])
}

func TestCapturePreHeaderClientCancelSnapshot(t *testing.T) {
	cap := NewCapture()
	req, err := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/responses", nil)
	require.NoError(t, err)
	_, attempt := StartAttempt(req)
	attempt.ObserveResponse(nil, context.Canceled)

	snap := cap.Snapshot(26, true)
	require.NotNil(t, snap)
	require.True(t, snap.RequestWritten)
	require.Equal(t, 0, snap.UpstreamStatus)
	require.Equal(t, int64(0), snap.ResponseBytes)
	require.Equal(t, int64(26), snap.DownstreamBytes)
	require.Equal(t, "context canceled", snap.ErrorSummary)
	require.Empty(t, snap.UpstreamBody)
	require.Nil(t, snap.UpstreamHeaders)
}

func TestCaptureDiscardReleasesAndSuppressesSnapshot(t *testing.T) {
	cap := NewCapture()
	ctx := WithCapture(context.Background(), cap)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.example/v1/messages", nil)
	require.NoError(t, err)
	_, attempt := StartAttempt(req)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewBufferString(`{"id":"msg_1"}`)),
	}
	attempt.ObserveResponse(resp, nil)
	_, _ = io.ReadAll(resp.Body)

	Discard(ctx)
	require.True(t, cap.IsDiscarded())
	require.Nil(t, cap.Snapshot(0, true))
}

func TestRedactHeadersRespects4KBCapAndPriority(t *testing.T) {
	h := http.Header{
		"X-Request-Id": {"keep-me-first"},
		"Content-Type": {"application/json"},
	}
	for i := 0; i < 40; i++ {
		h.Set("X-Extra-Header-"+strings.Repeat("x", i+1), strings.Repeat("v", 200))
	}
	raw := RedactHeaders(h)
	require.NotNil(t, raw)
	require.LessOrEqual(t, len(raw), MaxHeadersJSONBytes)
	var decoded map[string]string
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, "keep-me-first", decoded["X-Request-Id"])
	require.Equal(t, "application/json", decoded["Content-Type"])
}
