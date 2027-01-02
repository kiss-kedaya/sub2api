package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

func TestOpenAIMessagesMissingDependenciesAnthropicEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		Group: &service.Group{Platform: service.PlatformOpenAI, AllowMessagesDispatch: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})

	(&OpenAIGatewayHandler{}).Messages(c)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
	require.NotEmpty(t, rec.Header().Get("Retry-After"))
	require.JSONEq(t, `{"type":"error","error":{"type":"api_error","message":"Service temporarily unavailable"}}`, rec.Body.String())
}

func TestOpenAIMessagesConcurrencyErrorsAnthropicEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name          string
		err           error
		slotType      string
		streamStarted bool
		wantCode      string
		wantMessage   string
	}{
		{
			name:          "user_nonstream_timeout",
			err:           &ConcurrencyError{SlotType: "user", IsTimeout: true},
			slotType:      "user",
			streamStarted: false,
			wantCode:      gatewayConcurrencyLimitCode,
			wantMessage:   "Concurrency limit exceeded for user, please retry later",
		},
		{
			name:          "account_stream_timeout",
			err:           &ConcurrencyError{SlotType: "account", IsTimeout: true},
			slotType:      "account",
			streamStarted: true,
			wantCode:      gatewayConcurrencyLimitCode,
			wantMessage:   "Concurrency limit exceeded for account, please retry later",
		},
		{
			name:          "queue_full_nonstream",
			err:           &WaitQueueFullError{SlotType: "user"},
			slotType:      "user",
			streamStarted: false,
			wantCode:      gatewayQueueFullCode,
			wantMessage:   "Too many pending requests, please retry later",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			if tc.streamStarted {
				c.Header("Content-Type", "text/event-stream")
				_, err := io.WriteString(c.Writer, string(SSEPingFormatComment))
				require.NoError(t, err)
				c.Writer.Flush()
			}

			(&OpenAIGatewayHandler{}).handleConcurrencyError(c, tc.err, tc.slotType, tc.streamStarted)

			if tc.streamStarted {
				require.Equal(t, http.StatusOK, rec.Code)
				prefix := string(SSEPingFormatComment) + "event: error\ndata: "
				body := rec.Body.String()
				require.True(t, strings.HasPrefix(body, prefix), "unexpected SSE body: %q", body)
				require.True(t, strings.HasSuffix(body, "\n\n"), "unexpected SSE body: %q", body)
				payload := strings.TrimSuffix(strings.TrimPrefix(body, prefix), "\n\n")
				require.JSONEq(t, `{"type":"error","error":{"type":"rate_limit_error","code":"`+tc.wantCode+`","message":"`+tc.wantMessage+`"}}`, payload)
				streamErrors := service.GetOpsStreamErrors(c)
				require.Len(t, streamErrors, 1, "must record ops stream error exactly once")
				require.Equal(t, http.StatusTooManyRequests, streamErrors[0].IntendedStatus)
				require.Equal(t, "rate_limit_error", streamErrors[0].ErrType)
				require.Equal(t, tc.wantCode, streamErrors[0].Code)
			} else {
				require.Equal(t, http.StatusTooManyRequests, rec.Code)
				require.NotEmpty(t, rec.Header().Get("Retry-After"))
				require.JSONEq(t, `{"type":"error","error":{"type":"rate_limit_error","code":"`+tc.wantCode+`","message":"`+tc.wantMessage+`"}}`, rec.Body.String())
			}
		})
	}
}

func TestOpenAIMessagesProfitVetoAfterPingAnthropicEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Header("Content-Type", "text/event-stream")
	_, err := io.WriteString(c.Writer, string(SSEPingFormatComment))
	require.NoError(t, err)
	c.Writer.Flush()

	(&OpenAIGatewayHandler{}).handleOpenAIProfitVetoExhausted(c, true, zap.NewNop(), maxProfitVetoAttempts)

	require.Equal(t, http.StatusOK, rec.Code)
	event, data, ok := strings.Cut(rec.Body.String(), "\ndata: ")
	require.True(t, ok)
	require.Equal(t, string(SSEPingFormatComment)+"event: error", event)
	require.True(t, gjson.Valid(data))
	require.Equal(t, "error", gjson.Get(data, "type").String())
	require.Equal(t, "api_error", gjson.Get(data, "error.type").String())
	require.False(t, gjson.Get(data, "error.code").Exists(), "empty code must be omitted")
	require.Equal(t, profitVetoExhaustedMessage, gjson.Get(data, "error.message").String())

	streamErrors := service.GetOpsStreamErrors(c)
	require.Len(t, streamErrors, 1, "must record ops stream error exactly once")
	require.Equal(t, http.StatusServiceUnavailable, streamErrors[0].IntendedStatus)
}

func TestOpenAIResponsesAndChatConcurrencyEnvelopesUnchanged(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, path := range []string{"/v1/responses", "/v1/chat/completions"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, path, nil)
			c.Header("Content-Type", "text/event-stream")
			_, err := io.WriteString(c.Writer, string(SSEPingFormatComment))
			require.NoError(t, err)
			c.Writer.Flush()

			(&OpenAIGatewayHandler{}).handleConcurrencyError(c, &ConcurrencyError{SlotType: "user", IsTimeout: true}, "user", true)

			event, data, ok := strings.Cut(rec.Body.String(), "\ndata: ")
			require.True(t, ok)
			require.True(t, gjson.Valid(data))
			if path == "/v1/responses" {
				require.Equal(t, string(SSEPingFormatComment)+"event: response.failed", event)
				require.Equal(t, "response.failed", gjson.Get(data, "type").String())
				require.Equal(t, gatewayConcurrencyLimitCode, gjson.Get(data, "response.error.code").String())
			} else {
				require.Equal(t, string(SSEPingFormatComment)+"event: error", event)
				require.False(t, gjson.Get(data, "type").Exists())
				require.Equal(t, "rate_limit_error", gjson.Get(data, "error.type").String())
				require.Equal(t, gatewayConcurrencyLimitCode, gjson.Get(data, "error.code").String())
			}
		})
	}
}
