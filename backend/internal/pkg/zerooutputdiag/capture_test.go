//go:build unit

package zerooutputdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestCaptureHeadTailBoundingAndUTF8Sanitization(t *testing.T) {
	cap := NewCapture()
	req, err := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/responses", nil)
	require.NoError(t, err)
	_, attempt := StartAttempt(req)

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

func TestCaptureThreeTierUpstreamProgress(t *testing.T) {
	runSSE := func(t *testing.T, status int, headers http.Header, body string, ctxKeepalives []string) *Snapshot {
		t.Helper()
		cap := NewCapture()
		ctx := WithCapture(context.Background(), cap)
		if len(ctxKeepalives) > 0 {
			ctx = WithRelayKeepaliveEvents(ctx, ctxKeepalives)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.example/v1/responses", nil)
		require.NoError(t, err)
		_, attempt := StartAttempt(req)
		if headers == nil {
			headers = http.Header{"Content-Type": {"text/event-stream"}}
		}
		resp := &http.Response{
			StatusCode: status,
			Header:     headers,
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err = io.ReadAll(resp.Body)
		require.NoError(t, err)
		return cap.Snapshot(0, true)
	}

	noneCases := []struct {
		name      string
		status    int
		body      string
		keepalive []string
	}{
		{"sse_comments_only", 200, ":\n\n: PING\n\n: keepalive\n\n", nil},
		{"codex_client_keepalive", 200, "event: codex.client.keepalive\ndata: {\"type\":\"codex.client.keepalive\"}\n\n", nil},
		{"response_relay_ready", 200, "event: response.relay_ready\ndata: {\"type\":\"response.relay_ready\"}\n\n", nil},
		{"anthropic_ping", 200, "event: ping\ndata: {\"type\":\"ping\"}\n\n", nil},
		{"keepalive_without_sequence_number", 200, "event: keepalive\ndata: {\"type\":\"keepalive\"}\n\n", nil},
		{"custom_relay_keepalive_event", 200, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n", []string{"response.created"}},
		{"http_400_with_body", 400, `{"error":{"message":"bad request"}}`, nil},
		{"http_504_with_sse", 504, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n", nil},
	}
	for _, tc := range noneCases {
		t.Run("none/"+tc.name, func(t *testing.T) {
			snap := runSSE(t, tc.status, nil, tc.body, tc.keepalive)
			require.Equal(t, UpstreamProgressNone, snap.UpstreamProgress)
			require.Zero(t, snap.DeliveredContentBytes)
		})
	}

	acceptedCases := []struct {
		name string
		body string
	}{
		{"response_created", "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\"}}\n\n"},
		{"response_in_progress", "event: response.in_progress\ndata: {\"type\":\"response.in_progress\"}\n\n"},
		{"response_queued", "event: response.queued\ndata: {\"type\":\"response.queued\"}\n\n"},
		{"response_output_item_added", "event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\"}\n\n"},
		{"response_reasoning_summary_part_added", "event: response.reasoning_summary_part.added\ndata: {\"type\":\"response.reasoning_summary_part.added\"}\n\n"},
		{"whitespace_only_reasoning_summary_delta", "event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"   \"}\n\n"},
		{"keepalive_with_sequence_number", "event: keepalive\ndata: {\"type\":\"keepalive\",\"sequence_number\":3}\n\n"},
		{"response_audio_done", "event: response.audio.done\ndata: {\"type\":\"response.audio.done\"}\n\n"},
		{"anthropic_message_start", "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\"}}\n\n"},
		{"anthropic_content_block_start", "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"},
		{"chat_role_only_empty_chunk", "data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\"}}]}\n\n"},
		{"gemini_shell_chunk", "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[]}}]}\n\n"},
	}
	for _, tc := range acceptedCases {
		t.Run("accepted/"+tc.name, func(t *testing.T) {
			snap := runSSE(t, 200, nil, tc.body, nil)
			require.Equal(t, UpstreamProgressAccepted, snap.UpstreamProgress)
			require.Zero(t, snap.DeliveredContentBytes)
		})
	}

	t.Run("effective_progress_masks_custom_keepalives_at_billing_time", func(t *testing.T) {
		snap := runSSE(t, 200, nil, "event: response.created\ndata: {\"type\":\"response.created\"}\n\n", nil)
		require.Equal(t, UpstreamProgressAccepted, snap.UpstreamProgress)
		require.Equal(t, UpstreamProgressNone, snap.EffectiveUpstreamProgress([]string{"response.created"}))
		require.Equal(t, UpstreamProgressAccepted, snap.EffectiveUpstreamProgress([]string{"other.event"}))
	})

	deliveredCases := []struct {
		name      string
		body      string
		wantBytes int64
	}{
		{
			"responses_output_text_delta",
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello\"}\n\n",
			5,
		},
		{
			"responses_reasoning_text_delta",
			"event: response.reasoning_text.delta\ndata: {\"type\":\"response.reasoning_text.delta\",\"delta\":\" think \"}\n\n",
			5,
		},
		{
			"responses_function_call_args_delta",
			"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"delta\":\"{\\\"a\\\":1}\"}\n\n",
			7,
		},
		{
			"anthropic_thinking_delta",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"step1\"}}\n\n",
			5,
		},
		{
			"anthropic_tool_partial_json_delta",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"x\\\":2}\"}}\n\n",
			7,
		},
		{
			"chat_content_and_reasoning",
			"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"plan\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}\n\n",
			10,
		},
		{
			"gemini_text_chunk",
			"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]}}]}\n\n",
			5,
		},
		{
			"non_stream_anthropic_json_tool_use",
			`{"id":"msg_1","type":"message","content":[{"type":"tool_use","id":"tu_1","name":"search","input":{"q":"go"}}],"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":5}}`,
			16, // "search" (6) + `{"q":"go"}` (10)
		},
		{
			"non_stream_openai_chat_json",
			`{"id":"chatcmpl-1","choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`,
			4,
		},
	}
	for _, tc := range deliveredCases {
		t.Run("delivered/"+tc.name, func(t *testing.T) {
			snap := runSSE(t, 200, nil, tc.body, nil)
			require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
			require.Equal(t, tc.wantBytes, snap.DeliveredContentBytes)
		})
	}
}

func TestCaptureStopReasonRawUsageVendorFingerprintAndFailover(t *testing.T) {
	t.Run("vendor_fingerprints", func(t *testing.T) {
		require.Equal(t, VendorFingerprintNewAPI, DetectVendorFingerprint(http.Header{"X-New-Api-Version": {"0.5"}}))
		require.Equal(t, VendorFingerprintNewAPI, DetectVendorFingerprint(http.Header{"X-Oneapi-Request-Id": {"one-1"}}))
		require.Equal(t, VendorFingerprintSub2API, DetectVendorFingerprint(http.Header{"X-Client-Request-Id": {"c1"}, "X-Request-Id": {"r1"}}))
		require.Equal(t, VendorFingerprintOpenAIOfficial, DetectVendorFingerprint(http.Header{"Openai-Processing-Ms": {"120"}}))
		require.Equal(t, VendorFingerprintOpenAIOfficial, DetectVendorFingerprint(http.Header{"Openai-Organization": {"org-1"}}))
		require.Equal(t, VendorFingerprintAnthropicOfficial, DetectVendorFingerprint(http.Header{"Anthropic-Version": {"2023-06-01"}}))
		require.Equal(t, VendorFingerprintAnthropicOfficial, DetectVendorFingerprint(http.Header{"Request-Id": {"req_123"}}))
		require.Equal(t, "", DetectVendorFingerprint(http.Header{"Server": {"nginx"}}))
	})

	t.Run("stop_reasons_raw_usage_before_truncation_and_failover_count", func(t *testing.T) {
		cap := NewCapture()
		ctx := WithCapture(context.Background(), cap)

		// Attempt 1 fails -> failover count becomes 1 on attempt 2.
		req1, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.example/v1/responses", nil)
		require.NoError(t, err)
		_, a1 := StartAttempt(req1)
		a1.ObserveResponse(&http.Response{StatusCode: 502, Body: io.NopCloser(strings.NewReader("bad gw"))}, nil)

		req2, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.example/v1/responses", nil)
		require.NoError(t, err)
		_, a2 := StartAttempt(req2)

		// Large body > 16KB so truncation triggers, while RawUsageJSON captures the final usage object cleanly.
		pad := strings.Repeat("a", 18000)
		sse := "event: response.created\ndata: {\"type\":\"response.created\",\"pad\":\"" + pad + "\"}\n\n" +
			"event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"},\"usage\":{\"input_tokens\":500,\"output_tokens\":0,\"api_key\":\"secret-val\"}}}\n\n"
		resp := &http.Response{
			StatusCode: 200,
			Header: http.Header{
				"Content-Type":      {"text/event-stream"},
				"X-New-Api-Version": {"1.2.3"},
			},
			Body: io.NopCloser(strings.NewReader(sse)),
		}
		a2.ObserveResponse(resp, nil)
		_, err = io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(100, true)
		require.NotNil(t, snap)
		require.Equal(t, 1, snap.FailoverAttempts)
		require.Equal(t, VendorFingerprintNewAPI, snap.VendorFingerprint)
		require.Equal(t, UpstreamProgressAccepted, snap.UpstreamProgress)
		require.Equal(t, "response.incomplete", snap.StopReason)
		require.True(t, snap.BodyTruncated)
		require.NotEmpty(t, snap.RawUsageJSON)
		require.LessOrEqual(t, len(snap.RawUsageJSON), MaxRawUsageJSONBytes)
		require.True(t, json.Valid(snap.RawUsageJSON))
		require.NotContains(t, string(snap.RawUsageJSON), "secret-val")
		require.Contains(t, string(snap.RawUsageJSON), `"input_tokens":500`)
	})

	t.Run("stop_reason_variants", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			sse  string
			want string
		}{
			{"pause_turn", "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"pause_turn\"}}\n\n", "pause_turn"},
			{"refusal", "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"refusal\"}}\n\n", "refusal"},
			{"sensitive", "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"sensitive\"}]}\n\n", "sensitive"},
			{"content_filter", "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n", "content_filter"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cap := NewCapture()
				req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/chat/completions", nil)
				_, attempt := StartAttempt(req)
				resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.sse))}
				attempt.ObserveResponse(resp, nil)
				_, _ = io.ReadAll(resp.Body)
				snap := cap.Snapshot(0, true)
				require.Equal(t, tc.want, snap.StopReason)
			})
		}
	})

	t.Run("content_block_start tool_use marks delivered while empty text stays accepted", func(t *testing.T) {
		sseTool := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu1\",\"name\":\"ping\",\"input\":{}}}\n\n"
		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/messages", nil)
		_, attempt := StartAttempt(req)
		resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sseTool))}
		attempt.ObserveResponse(resp, nil)
		_, _ = io.ReadAll(resp.Body)
		snap := cap.Snapshot(0, true)
		require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
		require.Greater(t, snap.DeliveredContentBytes, int64(0))

		sseEmptyText := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"
		cap2 := NewCapture()
		req2, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap2), http.MethodPost, "https://upstream.example/v1/messages", nil)
		_, attempt2 := StartAttempt(req2)
		resp2 := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sseEmptyText))}
		attempt2.ObserveResponse(resp2, nil)
		_, _ = io.ReadAll(resp2.Body)
		snap2 := cap2.Snapshot(0, true)
		require.Equal(t, UpstreamProgressAccepted, snap2.UpstreamProgress)
		require.Zero(t, snap2.DeliveredContentBytes)
	})

	t.Run("SSE line exceeding 32KiB spanning multiple reads still detects delivered content", func(t *testing.T) {
		padding := strings.Repeat(" ", MaxSSELineScanBytes+1024)
		line := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"content_block\":{\"type\":\"text\"," + padding + "\"text\":\"Hello world\"}}\n\n"
		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/messages", nil)
		_, attempt := StartAttempt(req)
		pr, pw := io.Pipe()
		resp := &http.Response{StatusCode: 200, Body: pr}
		attempt.ObserveResponse(resp, nil)
		go func() {
			const chunkSz = 4096
			for i := 0; i < len(line); i += chunkSz {
				end := i + chunkSz
				if end > len(line) {
					end = len(line)
				}
				_, _ = pw.Write([]byte(line[i:end]))
			}
			_ = pw.Close()
		}()
		_, _ = io.ReadAll(resp.Body)
		snap := cap.Snapshot(0, true)
		require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
		require.Greater(t, snap.DeliveredContentBytes, int64(0))
	})

	t.Run("padded keepalive, metadata text, and split whitespace escape never falsely mark delivered", func(t *testing.T) {
		padding := strings.Repeat(" ", 40000)
		runChunked := func(sse string, splitAt int) *Snapshot {
			cap := NewCapture()
			req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1/messages", nil)
			_, attempt := StartAttempt(req)
			pr, pw := io.Pipe()
			resp := &http.Response{StatusCode: 200, Body: pr}
			attempt.ObserveResponse(resp, nil)
			go func() {
				if splitAt > 0 && splitAt < len(sse) {
					_, _ = pw.Write([]byte(sse[:splitAt]))
					_, _ = pw.Write([]byte(sse[splitAt:]))
				} else {
					for i := 0; i < len(sse); i += 4096 {
						end := min(i+4096, len(sse))
						_, _ = pw.Write([]byte(sse[i:end]))
					}
				}
				_ = pw.Close()
			}()
			_, _ = io.ReadAll(resp.Body)
			return cap.Snapshot(0, true)
		}

		// 1. Padded event: ping with "text":"metadata" stays none.
		snapPing := runChunked("event: ping\ndata: {"+padding+"\"text\":\"metadata\"}\n\n", 0)
		require.Equal(t, UpstreamProgressNone, snapPing.UpstreamProgress)
		require.Zero(t, snapPing.DeliveredContentBytes)

		// 2. Padded response.created with response.metadata.text stays accepted.
		snapMeta := runChunked("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"metadata\":{"+padding+"\"text\":\"not output\"}}}\n\n", 0)
		require.Equal(t, UpstreamProgressAccepted, snapMeta.UpstreamProgress)
		require.Zero(t, snapMeta.DeliveredContentBytes)

		// 3. Padded content_block_start with \u0020 split mid-escape stays accepted (0 delivered bytes).
		escSSE := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"content_block\":{\"type\":\"text\"," + padding + "\"text\":\"\\u0020\"}}\n\n"
		splitPos := strings.Index(escSSE, `\u0020`) + 4 // split right after \u00
		snapEsc := runChunked(escSSE, splitPos)
		require.Equal(t, UpstreamProgressAccepted, snapEsc.UpstreamProgress)
		require.Zero(t, snapEsc.DeliveredContentBytes)
	})
}

func TestCapture_DiscardBuffers_PreservesScalarsAndReleasesPayloads(t *testing.T) {
	t.Run("sse_stream_releases_buffers_keeps_scalars_and_has_raw_usage", func(t *testing.T) {
		cap := NewCapture()
		ctx := WithCapture(context.Background(), cap)

		// First attempt fails with 502 to test FailoverAttempts preservation.
		req1, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.example/v1/messages", nil)
		_, a1 := StartAttempt(req1)
		a1.SetAccountID(11)
		a1.ObserveResponse(&http.Response{StatusCode: 502, Body: io.NopCloser(strings.NewReader(`{"error":"bad gateway"}`))}, nil)

		// Second attempt succeeds with SSE payload + usage + stop_reason.
		req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.example/v1/messages", nil)
		_, a2 := StartAttempt(req2)
		a2.SetAccountID(22)
		sseBody := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":120,"output_tokens":1}}}`,
			``,
			`event: content_block_delta`,
			`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"Hello world"}}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":15}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
		}, "\n")
		resp2 := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"X-Request-Id":      []string{"req_upstream_ok"},
				"Anthropic-Version": []string{"2023-06-01"},
			},
			Body: io.NopCloser(strings.NewReader(sseBody)),
		}
		a2.ObserveResponse(resp2, nil)
		_, err := io.ReadAll(resp2.Body)
		require.NoError(t, err)

		DiscardBuffers(ctx)
		require.False(t, cap.IsDiscarded(), "DiscardBuffers must NOT mark capture discarded")

		snap := cap.Snapshot(256, true)
		require.NotNil(t, snap)
		require.Empty(t, snap.UpstreamBody, "body buffer must be released")
		require.Empty(t, snap.UpstreamHeaders, "headers buffer must be released")
		require.Empty(t, snap.RawUsageJSON, "raw usage JSON buffer must be released")
		require.Equal(t, int64(22), snap.AccountID)
		require.Equal(t, http.StatusOK, snap.UpstreamStatus)
		require.Equal(t, 1, snap.FailoverAttempts)
		require.Equal(t, "end_turn", snap.StopReason)
		require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
		require.True(t, snap.HasRawUsage)
		require.Equal(t, "req_upstream_ok", snap.UpstreamRequestID)
		require.Equal(t, VendorFingerprintAnthropicOfficial, snap.VendorFingerprint)
		require.True(t, snap.SawTerminalEvent)
	})

	t.Run("non_stream_json_extracts_scalars_before_releasing_buffers", func(t *testing.T) {
		cap := NewCapture()
		ctx := WithCapture(context.Background(), cap)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.example/v1/chat/completions", nil)
		_, attempt := StartAttempt(req)
		attempt.SetAccountID(33)
		jsonBody := `{"id":"chatcmpl-1","choices":[{"message":{"content":"Hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Openai-Organization": []string{"org-demo"}, "X-Request-Id": []string{"req_json_1"}},
			Body:       io.NopCloser(strings.NewReader(jsonBody)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		DiscardBuffers(ctx)
		require.False(t, cap.IsDiscarded())

		snap := cap.Snapshot(64, true)
		require.NotNil(t, snap)
		require.Empty(t, snap.UpstreamBody)
		require.Empty(t, snap.UpstreamHeaders)
		require.Empty(t, snap.RawUsageJSON)
		require.Equal(t, int64(33), snap.AccountID)
		require.Equal(t, http.StatusOK, snap.UpstreamStatus)
		require.Equal(t, "stop", snap.StopReason)
		require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
		require.True(t, snap.HasRawUsage)
		require.True(t, snap.SawTerminalEvent)
		require.Equal(t, VendorFingerprintOpenAIOfficial, snap.VendorFingerprint)
	})
}

func TestCapture_ResetNonHTTPAttempt_ClearsStaleHTTPStatusPreservesFailover(t *testing.T) {
	cap := NewCapture()
	ctx := WithCapture(context.Background(), cap)

	// Account 1 fails over HTTP with 502 + headers + body + request ID.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.example/v1/responses", nil)
	_, attempt := StartAttempt(req)
	attempt.SetAccountID(101)
	resp := &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{"X-Request-Id": []string{"req_http_502"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":"bad gateway"}`)),
	}
	attempt.ObserveResponse(resp, nil)
	_, _ = io.ReadAll(resp.Body)

	// Failover switches to Account 202 over OpenAI WebSocket V2.
	ResetNonHTTPAttempt(ctx, 202)
	snap := cap.Snapshot(128, true)
	require.NotNil(t, snap)
	require.Equal(t, int64(202), snap.AccountID)
	require.Zero(t, snap.UpstreamStatus, "stale HTTP 502 status must be cleared on WS V2 failover")
	require.Empty(t, snap.UpstreamHeaders)
	require.Empty(t, snap.UpstreamBody)
	require.Empty(t, snap.UpstreamRequestID)
	require.Equal(t, 1, snap.FailoverAttempts, "cumulative failoverAttempts must be preserved")
}

func TestCaptureGeminiPromptFeedbackBlockReasonAndPresetFiller(t *testing.T) {
	t.Run("sse promptFeedback.blockReason sets stopReason and terminal", func(t *testing.T) {
		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1beta/models/gemini:streamGenerateContent", nil)
		_, attempt := StartAttempt(req)
		sse := `data: {"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"},"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":0,"totalTokenCount":120}}` + "\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(int64(len(sse)), true)
		require.NotNil(t, snap)
		require.Equal(t, "PROHIBITED_CONTENT", snap.StopReason)
		require.True(t, snap.SawTerminalEvent)
		require.Equal(t, UpstreamProgressAccepted, snap.UpstreamProgress)
		require.Zero(t, snap.DeliveredContentBytes)
	})

	t.Run("sse BLOCKED_REASON_UNSPECIFIED does not set stopReason or terminal", func(t *testing.T) {
		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1beta/models/gemini:streamGenerateContent", nil)
		_, attempt := StartAttempt(req)
		sse := `data: {"promptFeedback":{"blockReason":"BLOCKED_REASON_UNSPECIFIED"},"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":0}}` + "\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(int64(len(sse)), true)
		require.NotNil(t, snap)
		require.Empty(t, snap.StopReason)
		require.False(t, snap.SawTerminalEvent)
		require.Equal(t, UpstreamProgressAccepted, snap.UpstreamProgress)
	})

	t.Run("non-stream wrapped response.promptFeedback.blockReason sets stopReason", func(t *testing.T) {
		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1beta/models/gemini:generateContent", nil)
		_, attempt := StartAttempt(req)
		body := `{"response":{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":42}}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(int64(len(body)), true)
		require.NotNil(t, snap)
		require.Equal(t, "SAFETY", snap.StopReason)
		require.True(t, snap.SawTerminalEvent)
		require.Equal(t, UpstreamProgressAccepted, snap.UpstreamProgress)
		require.Zero(t, snap.DeliveredContentBytes)
	})

	t.Run("synthetic origin=preset filler does not advance to delivered", func(t *testing.T) {
		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1beta/models/gemini:streamGenerateContent", nil)
		_, attempt := StartAttempt(req)
		presetSSE := `data: {"candidates":[{"content":{"parts":[{"text":"**Order and Understanding**\n\nAnalyzing request","thought":true}],"role":"model"},"index":0}],"modelVersion":"gemini-4-neon","origin":"preset","responseId":"interaction_1"}` + "\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(presetSSE)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(int64(len(presetSSE)), true)
		require.NotNil(t, snap)
		require.Equal(t, UpstreamProgressAccepted, snap.UpstreamProgress)
		require.Zero(t, snap.DeliveredContentBytes)
		require.Contains(t, snap.AcceptedEventTypes, "gemini.preset_filler")
	})

	t.Run("preset filler followed by real chunk counts only real delivered bytes", func(t *testing.T) {
		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1beta/models/gemini:streamGenerateContent", nil)
		_, attempt := StartAttempt(req)
		sse := strings.Join([]string{
			`data: {"response":{"candidates":[{"content":{"parts":[{"text":"synthetic filler thought","thought":true}],"role":"model"}}],"origin":"preset"}}`,
			``,
			`data: {"candidates":[{"content":{"parts":[{"text":"real answer"}],"role":"model"},"finishReason":"STOP"}]}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(int64(len(sse)), true)
		require.NotNil(t, snap)
		require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
		require.Equal(t, int64(len("real answer")), snap.DeliveredContentBytes)
		require.Equal(t, "STOP", snap.StopReason)
	})

	t.Run("non-stream preset filler stays accepted with zero delivered bytes", func(t *testing.T) {
		cap := NewCapture()
		req, _ := http.NewRequestWithContext(WithCapture(context.Background(), cap), http.MethodPost, "https://upstream.example/v1beta/models/gemini:generateContent", nil)
		_, attempt := StartAttempt(req)
		body := `{"candidates":[{"content":{"parts":[{"text":"filler","thought":true}],"role":"model"}}],"origin":"preset"}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		attempt.ObserveResponse(resp, nil)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		snap := cap.Snapshot(int64(len(body)), true)
		require.NotNil(t, snap)
		require.Equal(t, UpstreamProgressAccepted, snap.UpstreamProgress)
		require.Zero(t, snap.DeliveredContentBytes)
	})
}

func TestCapture_NonHTTPRequestWrittenAndFrames(t *testing.T) {
	t.Run("relay keepalives stay none while sequenced keepalive and response.created advance to accepted", func(t *testing.T) {
		cap := NewCapture()
		cap.SetRelayKeepaliveEvents([]string{"vendor.custom_ping"})
		ctx := WithCapture(context.Background(), cap)
		ResetNonHTTPAttempt(ctx, 501)

		// Before request write: RequestWritten=false, progress=none.
		snap := cap.Snapshot(0, false)
		require.False(t, snap.RequestWritten)
		require.Equal(t, UpstreamProgressNone, snap.UpstreamProgress)

		MarkNonHTTPRequestWritten(ctx)
		ObserveNonHTTPFrame(ctx, "response.relay_ready", false)
		ObserveNonHTTPFrame(ctx, "codex.client.keepalive", false)
		ObserveNonHTTPFrame(ctx, "ping", false)
		ObserveNonHTTPFrame(ctx, "keepalive", false)
		ObserveNonHTTPFrame(ctx, "vendor.custom_ping", false)
		ObserveNonHTTPPayload(ctx, "keepalive", []byte(`{"type":"keepalive"}`))

		snap = cap.Snapshot(0, false)
		require.True(t, snap.RequestWritten)
		require.Equal(t, UpstreamProgressNone, snap.UpstreamProgress)
		require.Zero(t, snap.DeliveredContentBytes)

		// Sequenced keepalive advances to accepted.
		ObserveNonHTTPPayload(ctx, "keepalive", []byte(`{"type":"keepalive","sequence_number":1}`))
		snap = cap.Snapshot(0, false)
		require.Equal(t, UpstreamProgressAccepted, snap.UpstreamProgress)
		require.Zero(t, snap.DeliveredContentBytes)

		// Direct ObserveNonHTTPFrame with response.created on a fresh capture also advances to accepted.
		cap2 := NewCapture()
		cap2.ResetNonHTTPAttempt(502)
		cap2.ObserveNonHTTPFrame("response.created", false)
		snap2 := cap2.Snapshot(0, false)
		require.True(t, snap2.RequestWritten)
		require.Equal(t, UpstreamProgressAccepted, snap2.UpstreamProgress)
		require.Zero(t, snap2.DeliveredContentBytes)

		// Whitespace-only reasoning summary delta stays accepted, not delivered.
		cap2.ObserveNonHTTPPayload("response.reasoning_summary_text.delta", []byte(`{"type":"response.reasoning_summary_text.delta","delta":"   "}`))
		snap2 = cap2.Snapshot(0, false)
		require.Equal(t, UpstreamProgressAccepted, snap2.UpstreamProgress)
		require.Zero(t, snap2.DeliveredContentBytes)

		// Delivered text advances to delivered.
		cap2.ObserveNonHTTPFrame("response.output_text.delta", true)
		snap2 = cap2.Snapshot(0, false)
		require.Equal(t, UpstreamProgressDelivered, snap2.UpstreamProgress)
		require.Positive(t, snap2.DeliveredContentBytes)
	})

	t.Run("concurrent mark and observe is race-free", func(t *testing.T) {
		cap := NewCapture()
		cap.ResetNonHTTPAttempt(777)
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cap.MarkNonHTTPRequestWritten()
				cap.ObserveNonHTTPFrame("response.in_progress", false)
				cap.ObserveNonHTTPPayload("response.output_text.delta", []byte(`{"type":"response.output_text.delta","delta":"ok"}`))
				_ = cap.Snapshot(0, false)
			}()
		}
		wg.Wait()
		snap := cap.Snapshot(0, false)
		require.True(t, snap.RequestWritten)
		require.Equal(t, UpstreamProgressDelivered, snap.UpstreamProgress)
		require.Positive(t, snap.DeliveredContentBytes)
	})
}
