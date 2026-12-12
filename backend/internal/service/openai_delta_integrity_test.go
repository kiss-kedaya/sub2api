package service

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
