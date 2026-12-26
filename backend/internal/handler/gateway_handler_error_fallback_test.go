package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGatewayEnsureForwardErrorResponse_WritesFallbackWhenNotWritten(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	h := &GatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.True(t, wrote)
	require.Equal(t, http.StatusBadGateway, w.Code)

	var parsed map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &parsed)
	require.NoError(t, err)
	assert.Equal(t, "error", parsed["type"])
	errorObj, ok := parsed["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "upstream_error", errorObj["type"])
	assert.Equal(t, "Upstream request failed", errorObj["message"])
}

// Writer 已写后 ensureForwardErrorResponse 必须把错误以 SSE 形式追加，
// 而不是 silent EOF。非 /responses 路径走 legacy data:{"type":"error"} 分支。
func TestGatewayEnsureForwardErrorResponse_AppendsSSEAfterWritten(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.String(http.StatusTeapot, "already written")

	h := &GatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.True(t, wrote)
	require.Equal(t, http.StatusTeapot, w.Code)
	assert.Contains(t, w.Body.String(), "already written")
	assert.Contains(t, w.Body.String(), `data: {"type":"error"`)
}

func TestGatewayEnsureForwardErrorResponse_SkipsCommittedSSEError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
	c.Header("Content-Type", "text/event-stream")
	_, _ = c.Writer.WriteString("event: error\ndata: {\"type\":\"error\"}\n\n")
	service.MarkResponseCommitted(c)

	h := &GatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, true)

	require.False(t, wrote)
	require.Equal(t, 1, strings.Count(w.Body.String(), "event: error"))
}

func TestGatewayEnsureForwardErrorResponse_OneErrorEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const fallback = "event: error\n" + `data: {"type":"error","error":{"type":"upstream_error","message":"Upstream request failed"}}` + "\n\n"
	const named = "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"
	unnamed := strings.TrimPrefix(named, "event: error\n")
	for _, tc := range []struct {
		name    string
		written string
		wrote   bool
	}{
		{"ping", "event: ping\ndata: {\"type\": \"ping\"}\n\n", true},
		{"error event", named, false},
		{"error event, then a content event", named + "event: content_block_stop\ndata: {\"type\":\"content_block_stop\"}\n\n", false},
		{"error event with CRLF line ends", strings.ReplaceAll(named, "\n", "\r\n"), false},
		{"error frame without an event line", unnamed, true},
		{"error frame without an event line, then an error event", unnamed + named, false},
		{"two spaces before the event name", strings.Replace(named, "event: error", "event:  error", 1), true},
		{"space after the event name", strings.Replace(named, "event: error", "event: error ", 1), true},
		{"longer event name", strings.Replace(named, "event: error", "event: errors", 1), true},
		{"unfinished error event", strings.TrimSuffix(named, "\n"), true},
		{"unfinished error event with CRLF line ends", strings.ReplaceAll(strings.TrimSuffix(named, "\n"), "\n", "\r\n"), true},
	} {
		for _, size := range []int{len(tc.written), 1} {
			t.Run(fmt.Sprintf("%s, %d bytes a write", tc.name, size), func(t *testing.T) {
				router := gin.New()
				router.Use(OpsErrorLoggerMiddleware(nil))
				router.POST(EndpointMessages, func(c *gin.Context) {
					c.Header("Content-Type", "text/event-stream")
					for chunk := range slices.Chunk([]byte(tc.written), size) {
						_, _ = c.Writer.Write(chunk)
					}
					require.Equal(t, tc.wrote, (&GatewayHandler{}).ensureForwardErrorResponse(c, false))
				})
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, EndpointMessages, nil))

				want := tc.written
				if tc.wrote {
					want += fallback
				}
				require.Equal(t, want, rec.Body.String())
			})
		}
	}
}

func TestGatewayHandleStreamingAwareError_ValidJSONWithControlChars(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)

	h := &GatewayHandler{}
	h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", "\x1b[31mask <admin> & retry", true)

	body := rec.Body.String()
	require.True(t, strings.HasPrefix(body, "event: error\ndata: "), body)
	payload := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(body, "event: error\n"), "data:"))
	require.True(t, gjson.Valid(payload), payload)
	require.NotContains(t, payload, `\u003c`)
	require.Equal(t, "\x1b[31mask <admin> & retry", gjson.Get(payload, "error.message").String())
}

// case B 回归：Anthropic-backed /responses，Writer 已被写过时
// ensureForwardErrorResponse 仍要发 response.failed。
func TestGatewayEnsureForwardErrorResponse_ResponsesRouteAfterWrittenEmitsResponseFailed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, EndpointResponses, nil)
	_, _ = c.Writer.WriteString(":\n\n")

	h := &GatewayHandler{}
	wrote := h.ensureForwardErrorResponse(c, false)

	require.True(t, wrote)
	body := w.Body.String()
	assert.Contains(t, body, ":\n\n")
	assert.Contains(t, body, "event: response.failed\n")
	assert.Contains(t, body, `"type":"response.failed"`)
}

func TestGatewayForwardErrorAlreadyCommunicated(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("json error already written", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)
		before := c.Writer.Size()
		c.JSON(http.StatusBadGateway, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "upstream_error",
				"message": "Your Claude Code version (2.1.39) is below the minimum required version (2.1.81). Please update: npm update -g @anthropic-ai/claude-code",
			},
		})

		reported := gatewayForwardErrorAlreadyCommunicated(c, before, errors.New("upstream error: 400 message=version too low"))

		require.True(t, reported)
		body := w.Body.String()
		assert.NotContains(t, body, `data: {"type":"error"`)
	})

	t.Run("sse ping still needs fallback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)
		c.Header("Content-Type", "text/event-stream")
		before := c.Writer.Size()
		_, _ = c.Writer.WriteString(":\n\n")

		reported := gatewayForwardErrorAlreadyCommunicated(c, before, errors.New("stream read error: unexpected EOF"))

		require.False(t, reported)
	})

	t.Run("complete upstream error event must not append generic 502", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)
		c.Header("Content-Type", "text/event-stream")
		before := c.Writer.Size()
		const frame = "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"relay_stream_error\",\"status_code\":500,\"message\":\"upstream interrupted\"}}\n\n"
		_, _ = c.Writer.WriteString(frame)
		c.Writer.Flush()
		err := fmt.Errorf("forward failed: %w", &service.AnthropicPassthroughStreamError{
			StatusCode: 500, ErrorType: "relay_stream_error", ResponseWritten: true,
		})
		reported := gatewayForwardErrorAlreadyCommunicated(c, before, err)
		if !reported {
			(&GatewayHandler{}).ensureForwardErrorResponse(c, true)
		}
		require.True(t, reported)
		require.Equal(t, frame, w.Body.String())
		require.NotContains(t, w.Body.String(), "Upstream request failed")
	})

	t.Run("failed terminal write still needs fallback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)
		c.Header("Content-Type", "text/event-stream")
		before := c.Writer.Size()
		_, _ = c.Writer.WriteString(":\n\n")
		require.False(t, gatewayForwardErrorAlreadyCommunicated(c, before, &service.AnthropicPassthroughStreamError{
			StatusCode: 500, ErrorType: "relay_stream_error", ResponseWritten: false,
		}))
	})

	t.Run("terminal marker without output still needs fallback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)
		require.False(t, gatewayForwardErrorAlreadyCommunicated(c, c.Writer.Size(), &service.AnthropicPassthroughStreamError{
			StatusCode: 500, ErrorType: "relay_stream_error", ResponseWritten: true,
		}))
	})

	t.Run("no write still needs fallback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)

		reported := gatewayForwardErrorAlreadyCommunicated(c, c.Writer.Size(), errors.New("upstream request failed"))

		require.False(t, reported)
	})

	// apikey 场景核心回归：复刻 GatewayService.handleErrorResponse 的 case 400 ——
	// 原样透传上游 JSON body 后返回 err。此时错误已经完整告知客户端，
	// handler 不得再追加 data:{"type":"error"} 帧，否则响应被污染成「JSON + 一行 data:」。
	t.Run("upstream 400 json passthrough via c.Data", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)
		before := c.Writer.Size()
		upstreamBody := []byte(`{"type":"error","error":{"type":"upstream_error","message":"Your Claude Code version (2.1.39) is below the minimum required version (2.1.81). Please update: npm update -g @anthropic-ai/claude-code"}}`)
		c.Data(http.StatusBadRequest, "application/json", upstreamBody)

		reported := gatewayForwardErrorAlreadyCommunicated(c, before, errors.New("upstream error: 400 message=version too low"))

		require.True(t, reported)
		body := w.Body.String()
		assert.NotContains(t, body, `data: {"type":"error"`)
		// 客户端只应收到上游那一份错误，没有被追加第二份。
		assert.Equal(t, 1, strings.Count(body, `"type":"error"`))
	})

	// 流式已开始（已 flush 真实 SSE 事件，不只是 ping）+ 上游中途 400：
	// HTTP 200 已固化，仍需 handler 补协议级终止帧，故不算「已完整告知」。
	t.Run("streaming 400 mid-stream still needs fallback", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)
		c.Header("Content-Type", "text/event-stream")
		before := c.Writer.Size()
		_, _ = c.Writer.WriteString("event: message_start\ndata: {\"type\":\"message_start\"}\n\n")

		reported := gatewayForwardErrorAlreadyCommunicated(c, before, errors.New("upstream error: 400 message=version too low"))

		require.False(t, reported)
	})

	// 防御边界：err 为 nil 时永远不算「已告知」，避免在成功路径误吞兜底逻辑。
	t.Run("nil error never reports communicated", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, EndpointMessages, nil)
		c.JSON(http.StatusOK, gin.H{"ok": true})

		reported := gatewayForwardErrorAlreadyCommunicated(c, 0, nil)

		require.False(t, reported)
	})
}
