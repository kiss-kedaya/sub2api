//go:build unit

package service

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type sseLimitCountingReader struct {
	r    io.Reader
	read int64
}

func (c *sseLimitCountingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += int64(n)
	return n, err
}

func TestReadSSELineLimited_BoundsMemoryAndAllows10MBBase64(t *testing.T) {
	t.Parallel()

	// 1. Over-limit line without newline returns bufio.ErrTooLong immediately
	// without draining a huge stream.
	huge := io.LimitReader(infiniteByteReader('a'), 64*1024*1024)
	cr := &sseLimitCountingReader{r: huge}
	_, err := readSSELineLimited(bufio.NewReader(cr), sseScannerTokenMax)
	require.ErrorIs(t, err, bufio.ErrTooLong)
	require.Less(t, cr.read, int64(sseScannerTokenMax+64*1024))

	// 2. 10 MiB valid base64 SSE event passes cleanly under 16 MiB (Gemini) & 32 MiB (OpenAI images).
	payload10MB := strings.Repeat("QUJD", (10*1024*1024)/4)
	validLine := fmt.Sprintf("data: {\"inlineData\":{\"mimeType\":\"image/png\",\"data\":\"%s\"}}\n", payload10MB)

	gotStr, err := readSSELineStringLimited(bufio.NewReader(strings.NewReader(validLine)), sseScannerTokenMax)
	require.NoError(t, err)
	require.Equal(t, validLine, gotStr)

	gotBytes, err := readSSELineLimited(bufio.NewReader(strings.NewReader(validLine)), openAIImagesSSELineMaxBytes)
	require.NoError(t, err)
	require.Equal(t, validLine, string(gotBytes))

	// 3. collectGeminiSSEObservedWithContext aborts on >16 MiB line and passes 10 MiB event.
	_, _, _, err = collectGeminiSSEObservedWithContext(context.Background(), io.LimitReader(infiniteByteReader('x'), sseScannerTokenMax+8192), false, nil)
	require.ErrorIs(t, err, bufio.ErrTooLong)

	validGeminiStream := fmt.Sprintf("data: {\"candidates\":[{\"content\":{\"parts\":[{\"inlineData\":{\"mimeType\":\"image/png\",\"data\":\"%s\"}}]},\"finishReason\":\"STOP\"}]}\n\ndata: [DONE]\n\n", payload10MB)
	resp, _, _, err := collectGeminiSSEObservedWithContext(context.Background(), strings.NewReader(validGeminiStream), false, nil)
	require.NoError(t, err)
	require.NotNil(t, resp)
}

func TestAccountTestService_BoundedBodyAndSSELineLimit(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	// 1. readAccountTestBodyLimited rejects oversized JSON bodies without OOM.
	oversized := bytes.NewReader(bytes.Repeat([]byte("a"), 1024))
	_, err := readAccountTestBodyLimited(oversized, 512)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds")

	// 2. AccountTestService stream processors reject >16 MiB single lines cleanly.
	svc := &AccountTestService{}
	for _, tc := range []struct {
		name string
		fn   func(c *gin.Context, body io.Reader) error
	}{
		{"gemini", svc.processGeminiStream},
		{"claude", svc.processClaudeStream},
		{"openai_chat", svc.processOpenAIChatCompletionsStream},
		{"openai_responses", svc.processOpenAIStream},
		{"cn_adaptive_anthropic", svc.processCNProviderAdaptiveAnthropicStream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/test", nil)

			cr := &sseLimitCountingReader{r: io.LimitReader(infiniteByteReader('z'), sseScannerTokenMax+65536)}
			_ = tc.fn(c, cr)
			require.Less(t, cr.read, int64(sseScannerTokenMax+64*1024))
			require.Contains(t, rec.Body.String(), `"type":"error"`)
		})
	}
}

func TestCollectStreamToNonStreamingEnforcesTotalByteLimit(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	// 1. collectGeminiSSEObservedWithLimits aborts once total bytes exceed maxTotalBytes
	// even when every individual SSE event is far smaller than maxLineSize.
	chunk := fmt.Sprintf("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":%q}]}}]}\n\n", strings.Repeat("a", 512))
	oversizedStream := strings.Repeat(chunk, 128) // ~70 KiB total
	_, _, _, err := collectGeminiSSEObservedWithLimits(context.Background(), strings.NewReader(oversizedStream), false, sseScannerTokenMax, 4096, nil)
	require.Error(t, err)

	// 2. collectClaudeStreamResponse aborts once resp.Body exceeds the configured
	// upstream response read limit instead of accumulating unbounded collectedParts.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	svc := &AntigravityGatewayService{
		settingService: &SettingService{
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					UpstreamResponseReadMaxBytes: 4096,
				},
			},
		},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(oversizedStream)),
	}
	_, _, err = svc.collectClaudeStreamResponse(c, resp, time.Now(), "claude-sonnet-4-5")
	require.Error(t, err)

	// 3. Unterminated single line exceeding maxLineSize aborts at maxLineSize before buffering maxTotalBytes.
	cr := &sseLimitCountingReader{r: io.LimitReader(infiniteByteReader('x'), 64*1024)}
	_, _, _, err = collectGeminiSSEObservedWithLimits(context.Background(), cr, false, 1024, 32*1024, nil)
	require.ErrorIs(t, err, bufio.ErrTooLong)
	require.Less(t, cr.read, int64(16*1024))

	// 4. MaxInt64 total read limit does not overflow or panic on Read.
	br := newBoundedTotalBytesReader(strings.NewReader("ok"), math.MaxInt64)
	buf := make([]byte, 8)
	n, err := br.Read(buf)
	require.NoError(t, err)
	require.Equal(t, "ok", string(buf[:n]))
}

type infiniteByteReader byte

func (b infiniteByteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(b)
	}
	return len(p), nil
}
