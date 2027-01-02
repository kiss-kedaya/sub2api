package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestDetectInterceptType_MaxTokensOneHaikuRequiresClaudeCodeClient(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`)

	notClaudeCode := detectInterceptType(body, "claude-haiku-4-5", 1, false)
	require.Equal(t, InterceptTypeNone, notClaudeCode)

	isClaudeCode := detectInterceptType(body, "claude-haiku-4-5", 1, true)
	require.Equal(t, InterceptTypeMaxTokensOneHaiku, isClaudeCode)
}

func TestDetectInterceptType_SuggestionModeUnaffected(t *testing.T) {
	body := []byte(`{
		"messages":[{
			"role":"user",
			"content":[{"type":"text","text":"[SUGGESTION MODE:foo]"}]
		}],
		"system":[]
	}`)

	got := detectInterceptType(body, "claude-sonnet-4-5", 256, false)
	require.Equal(t, InterceptTypeSuggestionMode, got)
}

func TestSendMockInterceptResponse_MaxTokensOneHaiku(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)

	sendMockInterceptResponse(ctx, "claude-haiku-4-5", InterceptTypeMaxTokensOneHaiku)

	require.Equal(t, http.StatusOK, rec.Code)

	var response map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	require.Equal(t, "max_tokens", response["stop_reason"])

	id, ok := response["id"].(string)
	require.True(t, ok)
	require.True(t, strings.HasPrefix(id, "msg_01"))

	content, ok := response["content"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, content)

	firstBlock, ok := content[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "#", firstBlock["text"])

	usage, ok := response["usage"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, float64(1), usage["output_tokens"])
}

func TestIsClaudeDesktopProbe(t *testing.T) {
	desktop := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Claude/20.10192.1 Chrome/156.0.8078.159 Electron/45.8.2 Safari/537.36 MSIX"

	require.True(t, isClaudeDesktopProbe(desktop, 1))
	require.False(t, isClaudeDesktopProbe(desktop, 1024))
	require.False(t, isClaudeDesktopProbe("Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/156.0.0.0 Electron/45.8.2 Safari/537.36", 1))
}

func TestSendMockInterceptStream_MaxTokensOneHaiku(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)

	sendMockInterceptStream(ctx, "claude-haiku-4-5", InterceptTypeMaxTokensOneHaiku)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))

	body := rec.Body.String()
	var sawTextDelta, sawMessageDelta, sawMessageStop bool
	for _, block := range strings.Split(strings.TrimSpace(body), "\n\n") {
		eventLine, dataLine, ok := strings.Cut(block, "\ndata: ")
		require.True(t, ok, "invalid SSE block: %q", block)
		require.True(t, gjson.Valid(dataLine), "invalid JSON in SSE block: %q", dataLine)
		switch eventLine {
		case "event: message_start":
			require.True(t, strings.HasPrefix(gjson.Get(dataLine, "message.id").String(), "msg_01"))
		case "event: content_block_delta":
			sawTextDelta = true
			require.Equal(t, "#", gjson.Get(dataLine, "delta.text").String())
		case "event: message_delta":
			sawMessageDelta = true
			require.Equal(t, "max_tokens", gjson.Get(dataLine, "delta.stop_reason").String())
			require.Equal(t, int64(1), gjson.Get(dataLine, "usage.output_tokens").Int())
		case "event: message_stop":
			sawMessageStop = true
		}
	}
	require.True(t, sawTextDelta)
	require.True(t, sawMessageDelta)
	require.True(t, sawMessageStop)
}
