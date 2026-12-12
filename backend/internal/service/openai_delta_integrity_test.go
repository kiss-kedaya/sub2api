package service

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type deltaIntegrityUpstreamStub struct {
	resp *http.Response
}

func (u *deltaIntegrityUpstreamStub) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.resp, nil
}

func (u *deltaIntegrityUpstreamStub) DoWithTLS(_ *http.Request, _ string, _ int64, _ int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.resp, nil
}

func TestOpenAIDeltaIntegrity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const good = `data: {"type":"response.output_text.delta","delta":"ok"}` + "\n\n"
	const bad = `data: {"type":"response.output_text.delta","delta":"private` + "\n\n"
	const end = `data: {"type":"response.completed","response":{"id":"resp_local","usage":{"input_tokens":8,"output_tokens":3}}}` + "\n\n"
	multi := strings.Replace(end, `"usage"`, "\n: meta\ndata: \"usage\"", 1)
	for _, tc := range []struct {
		name, body      string
		invalid, billed bool
	}{
		{"before_output", bad + good + end, true, true},
		{"duplicate_terminal", good + bad + end + end, true, true},
		{"missing", bad, true, false},
		{"unterminated", good + strings.TrimSpace(bad), true, false},
		{"incomplete_terminal", bad + strings.TrimSpace(end), true, false},
		{"no_usage", bad + "data: [DONE]\n\n", true, false},
		{"event_header", good + "event: response.function_call_arguments.delta\ndata: {\"delta\":\"private\n\n" + end, true, true},
		{"bare_data", good + "event: response.output_text.delta\ndata\n\n" + end, true, true},
		{"cut_type", good + "data: {\"type\":\"response.output_text.del\n\n" + end, true, true},
		{"multiline_bad", good + "data: {\"type\":\"response.output_text.delta\",\n: ping\ndata: \"delta\":\"private\n\n" + multi, true, true},
		{"multiline", ": ping\nevent: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\n: meta\ndata: \"delta\":\"ok\"}\n\n" + multi, false, true},
		{"inner_fragment", `data: {"type":"response.function_call_arguments.delta","delta":"{\"x\":"}` + "\n\n" + end, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, interval := range []int{0, 1} {
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header: http.Header{
						"Content-Type": []string{"text/event-stream"},
						"x-request-id": []string{"req_delta_integrity"},
					},
					Body: io.NopCloser(strings.NewReader(tc.body)),
				}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				body := []byte(`{"model":"gpt-5.4","stream":true,"input":"hello"}`)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				svc := &OpenAIGatewayService{
					cfg: &config.Config{
						Gateway: config.GatewayConfig{
							StreamKeepaliveInterval: interval,
							MaxLineSize:             defaultMaxLineSize,
						},
					},
					httpUpstream:  &deltaIntegrityUpstreamStub{resp: resp},
					toolCorrector: NewCodexToolCorrector(),
				}
				account := &Account{
					ID:       101,
					Platform: PlatformOpenAI,
					Type:     AccountTypeAPIKey,
					Credentials: map[string]any{
						"api_key":  "test-key-must-not-leak",
						"base_url": "https://api.openai.com/v1",
					},
				}
				result, err := svc.Forward(c.Request.Context(), c, account, body)
				got := rec.Body.String()
				if tc.invalid {
					require.ErrorIs(t, err, errInvalidResponsesDelta)
					require.True(t, IsOpenAIInvalidResponsesDeltaError(err))
					require.True(t, IsResponseCommitted(c))
					require.NotContains(t, got, "private")
					require.NotContains(t, got, "response.completed")
					require.Equal(t, 1, strings.Count(got, "event: error\n"))
					if tc.name == "before_output" {
						require.NotContains(t, got, "ok")
					}
				} else {
					require.NoError(t, err)
					require.Contains(t, got, "response.completed")
					require.Contains(t, got, "delta")
					if tc.name == "multiline" {
						require.Contains(t, got, ": meta")
					}
				}
				if tc.billed {
					require.NotNil(t, result)
					require.EqualValues(t, 3, result.Usage.OutputTokens)
				} else {
					require.Nil(t, result)
				}
			}
		})
	}
}

type trackingCloseReader struct {
	r      io.Reader
	closed atomic.Bool
}

func (t *trackingCloseReader) Read(p []byte) (int, error) {
	return t.r.Read(p)
}

func (t *trackingCloseReader) Close() error {
	t.closed.Store(true)
	return nil
}

func TestOpenAIResponsesPostOutputEventBounds(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const firstDelta = `data: {"type":"response.output_text.delta","delta":"hello"}` + "\n\n"

	t.Run("oversized_bytes_after_first_output_aborts_without_oom", func(t *testing.T) {
		var sb strings.Builder
		_, _ = sb.WriteString(firstDelta)
		// Several moderate lines without blank line delimiter exceed configured MaxLineSize (4096).
		chunk := "data: " + strings.Repeat("a", 500) + "\n"
		for i := 0; i < 20; i++ {
			_, _ = sb.WriteString(chunk)
		}
		bodyReader := &trackingCloseReader{r: strings.NewReader(sb.String())}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"x-request-id": []string{"req_post_output_bytes"},
			},
			Body: bodyReader,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		reqBody := []byte(`{"model":"gpt-5.4","stream":true,"input":"hello"}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
		c.Request.Header.Set("Content-Type", "application/json")
		svc := &OpenAIGatewayService{
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					MaxLineSize: 4096,
				},
			},
			httpUpstream:  &deltaIntegrityUpstreamStub{resp: resp},
			toolCorrector: NewCodexToolCorrector(),
		}
		account := &Account{
			ID:       102,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-must-not-leak",
				"base_url": "https://api.openai.com/v1",
			},
		}

		result, err := svc.Forward(c.Request.Context(), c, account, reqBody)
		require.ErrorIs(t, err, bufio.ErrTooLong)
		require.True(t, bodyReader.closed.Load(), "upstream body must be closed on post-output event byte overflow")
		require.True(t, IsResponseCommitted(c))
		require.NotNil(t, result)
		got := rec.Body.String()
		require.Contains(t, got, `"delta":"hello"`)
		require.Contains(t, got, `"code":"response_too_large"`)
		require.Equal(t, 1, strings.Count(got, "event: error\n"))
	})

	t.Run("excessive_lines_after_first_output_aborts_without_oom", func(t *testing.T) {
		var sb strings.Builder
		_, _ = sb.WriteString(firstDelta)
		// Exceed openAIResponsesEventMaxLines (4096) with tiny comment lines and no blank delimiter.
		for i := 0; i < openAIResponsesEventMaxLines+32; i++ {
			_, _ = sb.WriteString(": p\n")
		}
		bodyReader := &trackingCloseReader{r: strings.NewReader(sb.String())}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"x-request-id": []string{"req_post_output_lines"},
			},
			Body: bodyReader,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		reqBody := []byte(`{"model":"gpt-5.4","stream":true,"input":"hello"}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
		c.Request.Header.Set("Content-Type", "application/json")
		svc := &OpenAIGatewayService{
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					MaxLineSize: defaultMaxLineSize,
				},
			},
			httpUpstream:  &deltaIntegrityUpstreamStub{resp: resp},
			toolCorrector: NewCodexToolCorrector(),
		}
		account := &Account{
			ID:       103,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-must-not-leak",
				"base_url": "https://api.openai.com/v1",
			},
		}

		result, err := svc.Forward(c.Request.Context(), c, account, reqBody)
		require.ErrorIs(t, err, bufio.ErrTooLong)
		require.True(t, bodyReader.closed.Load(), "upstream body must be closed on post-output event line overflow")
		require.True(t, IsResponseCommitted(c))
		require.NotNil(t, result)
		got := rec.Body.String()
		require.Contains(t, got, `"delta":"hello"`)
		require.Contains(t, got, `"code":"response_too_large"`)
		require.Equal(t, 1, strings.Count(got, "event: error\n"))
	})

	t.Run("excessive_lines_after_invalid_delta_keeps_invalid_delta_error", func(t *testing.T) {
		var sb strings.Builder
		_, _ = sb.WriteString(firstDelta)
		_, _ = sb.WriteString(`data: {"type":"response.output_text.delta","delta":"private` + "\n\n")
		for i := 0; i < openAIResponsesEventMaxLines+32; i++ {
			_, _ = sb.WriteString(": p\n")
		}
		bodyReader := &trackingCloseReader{r: strings.NewReader(sb.String())}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header: http.Header{
				"Content-Type": []string{"text/event-stream"},
				"x-request-id": []string{"req_post_invalid_delta_lines"},
			},
			Body: bodyReader,
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		reqBody := []byte(`{"model":"gpt-5.4","stream":true,"input":"hello"}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody))
		c.Request.Header.Set("Content-Type", "application/json")
		svc := &OpenAIGatewayService{
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					MaxLineSize: defaultMaxLineSize,
				},
			},
			httpUpstream:  &deltaIntegrityUpstreamStub{resp: resp},
			toolCorrector: NewCodexToolCorrector(),
		}
		account := &Account{
			ID:       104,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key-must-not-leak",
				"base_url": "https://api.openai.com/v1",
			},
		}

		_, err := svc.Forward(c.Request.Context(), c, account, reqBody)
		require.ErrorIs(t, err, errInvalidResponsesDelta)
		require.True(t, IsOpenAIInvalidResponsesDeltaError(err))
		require.True(t, bodyReader.closed.Load())
		got := rec.Body.String()
		require.NotContains(t, got, "private")
		require.Equal(t, 1, strings.Count(got, "event: error\n"))
	})
}
