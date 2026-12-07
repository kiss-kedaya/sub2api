//go:build unit

package service

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type panickingSSEReader struct{}

func (panickingSSEReader) Read([]byte) (int, error) {
	panic("test SSE reader panic")
}

type prefixThenPanickingReader struct {
	prefix *strings.Reader
}

func (r *prefixThenPanickingReader) Read(p []byte) (int, error) {
	if r.prefix != nil && r.prefix.Len() > 0 {
		return r.prefix.Read(p)
	}
	panic("test mid-stream SSE reader panic")
}

func TestOpenAIStreamReaderRecoversPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name        string
		firstOutput int
	}{
		{name: "default async path"},
		{name: "guarded first-output path", firstOutput: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
				MaxLineSize:                     defaultMaxLineSize,
				StreamDataIntervalTimeout:       1,
				OpenAIFirstOutputTimeoutSeconds: tc.firstOutput,
			}}}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(panickingSSEReader{})}
			account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			start := time.Now()
			_, err := svc.handleStreamingResponse(c.Request.Context(), resp, c, account, start, "model", "model")
			require.Error(t, err)
			require.ErrorIs(t, err, errOpenAISSEPanic)
			var failover *UpstreamFailoverError
			require.NotErrorAs(t, err, &failover, "a reader panic is not an upstream account failure")
			require.Empty(t, rec.Body.String())
		})
	}
}

func TestOpenAIRawChatCompletionsReaderRecoversPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
		MaxLineSize:               defaultMaxLineSize,
		StreamDataIntervalTimeout: 1,
	}}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(panickingSSEReader{}),
	}
	account := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	_, err := svc.streamRawChatCompletions(c, resp, account, "gpt-5", "gpt-5", "gpt-5", nil, nil, time.Now(), 0)
	require.Error(t, err)
	require.ErrorIs(t, err, errOpenAISSEPanic)
	var failover *UpstreamFailoverError
	require.NotErrorAs(t, err, &failover, "a reader panic must not trigger upstream failover")
	require.Empty(t, rec.Body.String())
}

func TestAnthropicNativeLinePumpRecoversPanic(t *testing.T) {
	scanner := bufio.NewScanner(panickingSSEReader{})
	pump := newAnthropicNativeLinePump(scanner, time.Second)
	defer pump.stop()

	_, err := pump.next()
	require.Error(t, err)
	require.ErrorIs(t, err, errOpenAISSEPanic)
}

func TestAnthropicNativeConversionsSurfaceReaderPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const partialAnthropicSSE = "event: message_start\n" +
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"MiniMax-M4","content":[],"usage":{"input_tokens":12,"output_tokens":0}}}` + "\n\n" +
		"event: content_block_start\n" +
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial reply"}}` + "\n\n"

	newResp := func() *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(&prefixThenPanickingReader{prefix: strings.NewReader(partialAnthropicSSE)}),
		}
	}
	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{
		MaxLineSize:               defaultMaxLineSize,
		StreamDataIntervalTimeout: 5,
	}}}

	t.Run("cc buffered", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		res, err := svc.handleCCBufferedFromNativeAnthropic(newResp(), c, "MiniMax-M4", "MiniMax-M4", "MiniMax-M4", nil, time.Now())
		require.ErrorIs(t, err, errOpenAISSEPanic)
		require.NotNil(t, res)
		require.False(t, c.Writer.Written(), "buffered panic must not write a fake 200 OK JSON body")
		require.Empty(t, rec.Body.String())
	})

	t.Run("cc stream", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		res, err := svc.handleCCStreamingFromNativeAnthropic(newResp(), c, "MiniMax-M4", "MiniMax-M4", "MiniMax-M4", nil, time.Now(), false)
		require.ErrorIs(t, err, errOpenAISSEPanic)
		require.NotNil(t, res)
		require.NotContains(t, rec.Body.String(), "data: [DONE]", "streaming panic must not emit a fake [DONE] terminator")
	})

	t.Run("responses buffered", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		res, err := svc.handleResponsesBufferedFromNativeAnthropic(newResp(), c, "MiniMax-M4", "MiniMax-M4", "MiniMax-M4", nil, time.Now(), apicompat.ResponsesClientToolMapping{})
		require.ErrorIs(t, err, errOpenAISSEPanic)
		require.NotNil(t, res)
		require.False(t, c.Writer.Written(), "buffered panic must not write a fake 200 OK JSON body")
		require.Empty(t, rec.Body.String())
	})

	t.Run("responses stream", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		res, err := svc.handleResponsesStreamingFromNativeAnthropic(newResp(), c, "MiniMax-M4", "MiniMax-M4", "MiniMax-M4", nil, time.Now(), apicompat.ResponsesClientToolMapping{})
		require.ErrorIs(t, err, errOpenAISSEPanic)
		require.NotNil(t, res)
		require.NotContains(t, rec.Body.String(), "response.completed", "streaming panic must not emit a fake response.completed terminal event")
	})
}
