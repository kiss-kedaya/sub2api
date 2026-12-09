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

func TestCaptureContiguousHeadTailScrubsBoundarySplitAndExtendedCredentials(t *testing.T) {
	cap := NewCapture()
	req, err := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/responses", nil)
	require.NoError(t, err)
	_, attempt := StartAttempt(req)

	// Place a secret right across the 12KB head/tail boundary while total body <= 16KB (omitted == 0).
	boundarySecret := "Bearer " + strings.Repeat("S", 28)
	basicCred := "Basic dXNlcjpzZWNyZXRwYXNz"
	authTokenVal := "tok-auth-secret-999"
	apiKeyVal := "api-key-secret-888"
	accessTokenVal := "acc-tok-secret-777"

	prefix := strings.Repeat("x", MaxBodyHeadBytes-11) + " "
	suffix := ` ` + basicCred + ` {"authToken":"` + authTokenVal + `","Authorization":"` + basicCred + `","api_key":"` + apiKeyVal + `","apiKey":"` + apiKeyVal + `","access_token":"` + accessTokenVal + `"}`
	body := prefix + boundarySecret + suffix
	require.Greater(t, len(body), MaxBodyHeadBytes)
	require.Less(t, len(body), MaxBodySnippetBytes)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	attempt.ObserveResponse(resp, nil)
	_, err = io.ReadAll(resp.Body)
	require.NoError(t, err)

	snap := cap.Snapshot(0, true)
	require.NotNil(t, snap)
	require.False(t, snap.BodyTruncated, "contiguous head+tail with omitted==0 must not insert truncation marker")
	require.NotContains(t, snap.UpstreamBody, "...[truncated")
	require.NotContains(t, snap.UpstreamBody, boundarySecret)
	require.NotContains(t, snap.UpstreamBody, strings.Repeat("S", 10))
	require.NotContains(t, snap.UpstreamBody, basicCred)
	require.NotContains(t, snap.UpstreamBody, authTokenVal)
	require.NotContains(t, snap.UpstreamBody, apiKeyVal)
	require.NotContains(t, snap.UpstreamBody, accessTokenVal)
	require.Contains(t, snap.UpstreamBody, "Bearer [redacted]")
	require.Contains(t, snap.UpstreamBody, "Basic [redacted]")
	require.Contains(t, snap.UpstreamBody, `"authToken":"[redacted]"`)
	require.Contains(t, snap.UpstreamBody, `"Authorization":"[redacted]"`)
	require.Contains(t, snap.UpstreamBody, `"api_key":"[redacted]"`)
	require.Contains(t, snap.UpstreamBody, `"apiKey":"[redacted]"`)
	require.Contains(t, snap.UpstreamBody, `"access_token":"[redacted]"`)
}

func TestCaptureTruncatedHeadTailRedactsPartialBoundarySecrets(t *testing.T) {
	cap := NewCapture()
	req, err := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/responses", nil)
	require.NoError(t, err)
	_, attempt := StartAttempt(req)

	// Force omitted > 0 with partial secrets right at the end of head and start of tail.
	// Note: head gets trimmed by len(marker) (~27 bytes), so place partial authToken near MaxBodyHeadBytes-45.
	headLead := strings.Repeat("a", MaxBodyHeadBytes-60) + `{"authToken":"partial_head_secret_value_should_redact`
	mid := strings.Repeat("m", 6000)
	tailSecretSuffix := `tail_secret_suffix_123456","status":"ok"}` + strings.Repeat(" ", MaxBodyTailBytes-45)
	body := headLead + mid + tailSecretSuffix

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	attempt.ObserveResponse(resp, nil)
	_, err = io.ReadAll(resp.Body)
	require.NoError(t, err)

	snap := cap.Snapshot(0, true)
	require.NotNil(t, snap)
	require.True(t, snap.BodyTruncated)
	require.LessOrEqual(t, len(snap.UpstreamBody), MaxBodySnippetBytes)
	require.NotContains(t, snap.UpstreamBody, "partial_head_secret")
	require.NotContains(t, snap.UpstreamBody, "tail_secret_suffix")
	require.Contains(t, snap.UpstreamBody, "...[truncated ")
}

func TestCaptureDetectsTerminalEventsWithoutEOF(t *testing.T) {
	cap := NewCapture()
	req, err := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/responses", nil)
	require.NoError(t, err)
	_, attempt := StartAttempt(req)

	// Simulate Responses parser closing body right after response.completed (no io.EOF).
	pr, pw := io.Pipe()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       pr,
	}
	attempt.ObserveResponse(resp, nil)
	go func() {
		_, _ = pw.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"output_tokens\":0}}}\n\n"))
	}()
	buf := make([]byte, 512)
	_, err = resp.Body.Read(buf)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	_ = pw.Close()

	snap := cap.Snapshot(0, true)
	require.NotNil(t, snap)
	require.False(t, snap.BodyEOF)
	require.True(t, snap.SawTerminalEvent)
	require.Equal(t, "response.completed", snap.LastSSEEventType)
}

func TestScrubSensitiveTokensHandlesJSONEscapedQuotedSecrets(t *testing.T) {
	raw := `{"authToken":"sec\"ret\\part1","api_key":"val\\with\"quote","nested":"{\"access_token\":\"inner-secret-99\"}","ok":true}`
	got := ScrubSensitiveTokens(raw)
	require.NotContains(t, got, "sec")
	require.NotContains(t, got, "part1")
	require.NotContains(t, got, "val")
	require.NotContains(t, got, "quote")
	require.NotContains(t, got, "inner-secret-99")
	require.Contains(t, got, `"authToken":"[redacted]"`)
	require.Contains(t, got, `"api_key":"[redacted]"`)
	require.Contains(t, got, `\"access_token\":\"[redacted]\"`)
	require.Contains(t, got, `"ok":true`)
}

func TestCaptureScrubsUpstreamRequestIDAndSubscriptionKeyHeaders(t *testing.T) {
	cap := NewCapture()
	req, err := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/responses", nil)
	require.NoError(t, err)
	_, attempt := StartAttempt(req)

	leakedBearer := "Bearer " + strings.Repeat("q", 20)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"X-Request-Id":                 {"prefix-" + leakedBearer},
			"Ocp-Apim-Subscription-Key":    {"azure-sub-secret-key"},
			"X-Amz-Security-Token":         {"aws-sec-tok"},
			"X-Xai-Token-Auth":             {"xai-auth-tok"},
			"X-Ratelimit-Remaining-Tokens": {"1000"},
		},
		Body: io.NopCloser(strings.NewReader(`{}`)),
	}
	attempt.ObserveResponse(resp, nil)
	_, _ = io.ReadAll(resp.Body)

	snap := cap.Snapshot(0, true)
	require.NotNil(t, snap)
	require.NotContains(t, snap.UpstreamRequestID, leakedBearer)
	require.Contains(t, snap.UpstreamRequestID, "Bearer [redacted]")

	var hdr map[string]string
	require.NoError(t, json.Unmarshal(snap.UpstreamHeaders, &hdr))
	require.Equal(t, "[redacted]", hdr["Ocp-Apim-Subscription-Key"])
	require.Equal(t, "[redacted]", hdr["X-Amz-Security-Token"])
	require.Equal(t, "[redacted]", hdr["X-Xai-Token-Auth"])
	require.Equal(t, "1000", hdr["X-Ratelimit-Remaining-Tokens"])
}
