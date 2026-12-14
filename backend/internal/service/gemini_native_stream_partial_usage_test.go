//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type geminiErrAfterBody struct {
	data *bytes.Reader
	err  error
}

func (b *geminiErrAfterBody) Read(p []byte) (int, error) {
	n, err := b.data.Read(p)
	if err == io.EOF {
		return n, b.err
	}
	return n, err
}

func (b *geminiErrAfterBody) Close() error { return nil }

type geminiStreamErrUpstream struct {
	HTTPUpstream
	sse string
	err error
}

func (u *geminiStreamErrUpstream) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       &geminiErrAfterBody{data: bytes.NewReader([]byte(u.sse)), err: u.err},
	}, nil
}

func newGeminiStreamReadErrTestCtx(target string, reqBody []byte) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, target, bytes.NewReader(reqBody))
	return c, rec
}

func TestGeminiForwardNative_UpstreamReadErrorPreservesObservedUsageAndInvariants(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reqBody := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	target := "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse"
	textChunk := `data: {"candidates":[{"content":{"parts":[{"text":"hello"}],"role":"model"}}]}` + "\n\n"
	finalChunk := `data: {"candidates":[{"content":{"parts":[{"text":" world"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}` + "\n\n"
	truncatedZeroOutChunk := `data: {"candidates":[{"content":{"parts":[{"text":""}],"role":"model"}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":0,"totalTokenCount":10}}` + "\n\n"
	promptBlockedChunk := `data: {"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":0,"totalTokenCount":10}}` + "\n\n"

	t.Run("observed usage after finishReason is returned with error", func(t *testing.T) {
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: textChunk + finalChunk, err: io.ErrUnexpectedEOF})
		c, rec := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", "streamGenerateContent", true, reqBody)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.NotNil(t, res)
		require.Equal(t, 10, res.Usage.InputTokens)
		require.Equal(t, 5, res.Usage.OutputTokens)
		require.False(t, res.ClientDisconnect)
		require.False(t, res.IncompleteStream)
		require.False(t, res.PolicyRefusalBilled)
		require.Contains(t, rec.Body.String(), "hello")
	})

	t.Run("truncated stream without terminal preserves IncompleteStream for #456 billing", func(t *testing.T) {
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: truncatedZeroOutChunk, err: io.ErrUnexpectedEOF})
		c, _ := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", "streamGenerateContent", true, reqBody)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.NotNil(t, res)
		require.Equal(t, 10, res.Usage.InputTokens)
		require.Zero(t, res.Usage.OutputTokens)
		require.False(t, res.ClientDisconnect)
		require.True(t, res.IncompleteStream)
		require.False(t, res.PolicyRefusalBilled)
	})

	t.Run("prompt block refusal before read error preserves PolicyRefusalBilled", func(t *testing.T) {
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: promptBlockedChunk, err: io.ErrUnexpectedEOF})
		c, _ := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", "streamGenerateContent", true, reqBody)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.NotNil(t, res)
		require.Equal(t, 10, res.Usage.InputTokens)
		require.Zero(t, res.Usage.OutputTokens)
		require.False(t, res.ClientDisconnect)
		require.False(t, res.IncompleteStream)
		require.True(t, res.PolicyRefusalBilled)
	})

	t.Run("read error without observed usage stays unbilled", func(t *testing.T) {
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: textChunk, err: io.ErrUnexpectedEOF})
		c, _ := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", "streamGenerateContent", true, reqBody)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.Nil(t, res)
	})

	t.Run("truncated partial JSON frame does not overwrite previous complete usage", func(t *testing.T) {
		completeFrame := `data: {"candidates":[{"content":{"parts":[{"text":"hello"}],"role":"model"}}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":20,"totalTokenCount":120}}` + "\n\n"
		truncatedWithoutNL := `data: {"usageMetadata":{"promptTokenCount":1`
		truncatedWithNL := `data: {"usageMetadata":{"promptTokenCount":1` + "\n\n"

		for _, tc := range []struct {
			name string
			tail string
		}{
			{name: "unterminated partial line", tail: truncatedWithoutNL},
			{name: "newline terminated partial JSON", tail: truncatedWithNL},
		} {
			t.Run(tc.name, func(t *testing.T) {
				svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: completeFrame + tc.tail, err: io.ErrUnexpectedEOF})
				c, rec := newGeminiStreamReadErrTestCtx(target, reqBody)
				account := geminiGoneAPIKeyAccount()

				res, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", "streamGenerateContent", true, reqBody)
				require.ErrorIs(t, err, io.ErrUnexpectedEOF)
				require.NotNil(t, res)
				require.Equal(t, 100, res.Usage.InputTokens)
				require.Equal(t, 20, res.Usage.OutputTokens)
				require.False(t, res.ClientDisconnect)
				require.True(t, res.IncompleteStream)
				require.Contains(t, rec.Body.String(), "hello")
			})
		}
	})
}

func TestGeminiForwardNative_PresetFillerDoesNotCountAsTTFTOrDeliveredOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reqBody := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	target := "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse"
	presetChunk := `data: {"candidates":[{"content":{"parts":[{"text":"**Thinking**\nSynthetic relay filler","thought":true}],"role":"model"},"index":0}],"modelVersion":"gemini-2.5-pro","origin":"preset","responseId":"interaction_1"}` + "\n\n"
	realFinalChunk := `data: {"candidates":[{"content":{"parts":[{"text":"real answer"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":4,"totalTokenCount":16}}` + "\n\n"

	t.Run("preset filler alone before EOF is relayed but leaves FirstTokenMs nil and IncompleteStream true", func(t *testing.T) {
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: presetChunk, err: io.EOF})
		c, rec := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", "streamGenerateContent", true, reqBody)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Nil(t, res.FirstTokenMs, "synthetic preset filler must not record fake TTFT")
		require.True(t, res.IncompleteStream)
		require.Zero(t, res.Usage.OutputTokens)
		require.Contains(t, rec.Body.String(), `"origin":"preset"`, "filler frame must still pass through downstream")
	})

	t.Run("preset filler followed by read error stays unbilled", func(t *testing.T) {
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: presetChunk, err: io.ErrUnexpectedEOF})
		c, rec := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", "streamGenerateContent", true, reqBody)
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		require.Nil(t, res)
		require.Contains(t, rec.Body.String(), `"origin":"preset"`)
	})

	t.Run("preset filler followed by real chunk records TTFT and usage cleanly", func(t *testing.T) {
		svc := newGeminiGoneService(&geminiStreamErrUpstream{sse: presetChunk + realFinalChunk, err: io.EOF})
		c, rec := newGeminiStreamReadErrTestCtx(target, reqBody)
		account := geminiGoneAPIKeyAccount()

		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-pro", "streamGenerateContent", true, reqBody)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.FirstTokenMs)
		require.False(t, res.IncompleteStream)
		require.Equal(t, 12, res.Usage.InputTokens)
		require.Equal(t, 4, res.Usage.OutputTokens)
		require.Contains(t, rec.Body.String(), `"origin":"preset"`)
		require.Contains(t, rec.Body.String(), "real answer")
	})
}
