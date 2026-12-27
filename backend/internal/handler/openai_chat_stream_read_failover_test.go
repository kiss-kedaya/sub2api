//go:build unit

package handler

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	streamReadHandlerCreated = `data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}` + "\n\n"
	streamReadHandlerSuccess = `data: {"type":"response.created","response":{"id":"resp_2","status":"in_progress"}}` + "\n\n" +
		`data: {"type":"response.output_text.delta","delta":"answer from second account"}` + "\n\n" +
		`data: {"type":"response.completed","response":{"id":"resp_2","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer from second account"}]}],"usage":{"input_tokens":5,"output_tokens":4,"total_tokens":9}}}` + "\n\n"
)

type streamReadFailoverUpstreamStub struct {
	service.HTTPUpstream
	mu      sync.Mutex
	count   int
	respond func(call int) (*http.Response, error)
}

func (u *streamReadFailoverUpstreamStub) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.count++
	call := u.count
	u.mu.Unlock()
	return u.respond(call)
}

func (u *streamReadFailoverUpstreamStub) calls() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.count
}

func streamReadSSEResponse(body io.ReadCloser) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"upstream-rid"}},
		Body:       body,
	}
}

func serveOpenAIStreamReadFailover(
	t *testing.T,
	path string,
	accountCount int,
	payload string,
	delay time.Duration,
) (*httptest.ResponseRecorder, *streamReadFailoverUpstreamStub) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	groupID := int64(401)
	group := &service.Group{
		ID:                             groupID,
		Platform:                       service.PlatformOpenAI,
		Status:                         service.StatusActive,
		Hydrated:                       true,
		CrossProtocolConversionEnabled: true,
		AllowMessagesDispatch:          true,
		RateMultiplier:                 1,
	}
	accounts := make([]service.Account, 0, accountCount)
	for i := 1; i <= accountCount; i++ {
		acc := service.Account{
			ID:          int64(800 + i),
			Name:        "openai-apikey",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Concurrency: 10,
			Credentials: map[string]any{
				"api_key":  "test-key-must-not-leak",
				"base_url": "https://api.openai.com",
			},
			Extra: map[string]any{
				"openai_responses_supported": true,
			},
		}
		accounts = append(accounts, acc)
	}

	upstream := &streamReadFailoverUpstreamStub{
		respond: func(call int) (*http.Response, error) {
			if call > 1 {
				return streamReadSSEResponse(io.NopCloser(strings.NewReader(streamReadHandlerSuccess))), nil
			}
			pr, pw := io.Pipe()
			go func() {
				if payload != "" {
					_, _ = io.WriteString(pw, payload)
				}
				if delay > 0 {
					time.Sleep(delay)
				}
				_ = pw.CloseWithError(errors.New("stream error: stream ID 5; INTERNAL_ERROR; received from peer"))
			}()
			return streamReadSSEResponse(pr), nil
		},
	}

	keepaliveSec := 0
	if delay > 0 {
		keepaliveSec = 1
	}
	cfg := &config.Config{
		RunMode: config.RunModeSimple,
		Gateway: config.GatewayConfig{
			MaxAccountSwitches:      3,
			StreamKeepaliveInterval: keepaliveSec,
			MaxLineSize:             1024 * 1024,
		},
	}
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)
	svc := service.NewOpenAIGatewayService(
		&openAIWSFailoverHandlerAccountRepoStub{accounts: accounts},
		&openAIWSUsageHandlerUsageLogRepoStub{}, nil, nil, nil, nil, nil, cfg, nil, nil,
		service.NewBillingService(cfg, nil), nil, billing,
		upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
	)
	h := NewOpenAIGatewayHandler(
		svc,
		service.NewConcurrencyService(nil),
		billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil, cfg,
	)

	requestBody := `{"model":"gpt-5.4","messages":[{"role":"user","content":"` +
		strings.Repeat("a", 70*1024) + `"}],"stream":true,"max_tokens":64}`

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(requestBody))
	c.Request.Header.Set("Content-Type", "application/json")
	key := &service.APIKey{
		ID:      77,
		UserID:  88,
		GroupID: &groupID,
		Group:   group,
		Status:  service.StatusActive,
		User:    &service.User{ID: 88, Balance: 100, Concurrency: 10, Status: service.StatusActive},
	}
	c.Set(string(middleware.ContextKeyAPIKey), key)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 88, Concurrency: 10})

	switch path {
	case "/v1/messages":
		h.Messages(c)
	default:
		h.ChatCompletions(c)
	}
	return rec, upstream
}

func TestOpenAIHandleFailoverExhaustedStreamReadErrorCode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("before any write returns 502 json with stable code", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:          http.StatusBadGateway,
			StreamReadErrorCode: service.OpenAIUpstreamHTTP2StreamErrorCode,
			ClientMessage:       "Upstream HTTP/2 stream failed",
		}, false)

		require.Equal(t, http.StatusBadGateway, rec.Code)
		body := rec.Body.String()
		require.Equal(t, service.OpenAIUpstreamHTTP2StreamErrorCode, gjson.Get(body, "error.code").String())
		require.Equal(t, "Upstream HTTP/2 stream failed", gjson.Get(body, "error.message").String())
		require.Equal(t, "upstream_error", gjson.Get(body, "error.type").String())
	})

	t.Run("after keepalive write returns SSE error with stable code", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Header("Content-Type", "text/event-stream")
		_, err := c.Writer.Write([]byte(":\n\n"))
		require.NoError(t, err)

		(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:          http.StatusBadGateway,
			StreamReadErrorCode: service.OpenAIUpstreamHTTP2StreamErrorCode,
			ClientMessage:       "Upstream HTTP/2 stream failed",
		}, false)

		body := rec.Body.String()
		_, after, found := strings.Cut(body, "event: error\ndata: ")
		require.True(t, found, "body: %q", body)
		require.Equal(t, service.OpenAIUpstreamHTTP2StreamErrorCode, gjson.Get(after, "error.code").String())
		require.Equal(t, "Upstream HTTP/2 stream failed", gjson.Get(after, "error.message").String())
		require.Equal(t, "upstream_error", gjson.Get(after, "error.type").String())
	})

	t.Run("after keepalive write standard 502 failover also writes SSE error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Header("Content-Type", "text/event-stream")
		_, err := c.Writer.Write([]byte(":\n\n"))
		require.NoError(t, err)

		(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:   http.StatusBadGateway,
			ResponseBody: []byte(`{"error":{"message":"upstream down"}}`),
		}, false)

		body := rec.Body.String()
		require.Contains(t, body, "event: error\ndata: ", "body: %q", body)
	})
}

func TestOpenAIChatStreamReadErrorBeforeOutputSwitchesAccount(t *testing.T) {
	for name, delay := range map[string]time.Duration{"nothing written": 0, "keepalive only": 1400 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			rec, upstream := serveOpenAIStreamReadFailover(t, "/v1/chat/completions", 2, streamReadHandlerCreated, delay)

			body := rec.Body.String()
			require.Equal(t, 2, upstream.calls(), "body: %q", body)
			if delay > 0 {
				require.True(t, strings.HasPrefix(body, ":"), "expected SSE comment keepalive prefix, body: %q", body)
			} else {
				require.False(t, strings.HasPrefix(body, ":"), "body: %q", body)
			}
			require.Contains(t, body, "answer from second account")
			require.NotContains(t, body, `"error"`)
			require.Equal(t, 1, strings.Count(body, "data: [DONE]"), "body: %q", body)
		})
	}
}

func TestOpenAIMessagesStreamReadErrorBeforeOutputSwitchesAccount(t *testing.T) {
	rec, upstream := serveOpenAIStreamReadFailover(t, "/v1/messages", 2, "", 0)

	body := rec.Body.String()
	require.Equal(t, 2, upstream.calls(), "body: %q", body)
	require.Equal(t, 1, strings.Count(body, "event: message_start"), "body: %q", body)
	require.Contains(t, body, "answer from second account")
	require.Contains(t, body, "event: message_stop")
	require.NotContains(t, body, "event: error")
}

func TestOpenAIChatStreamReadErrorExhaustedKeepsStableCode(t *testing.T) {
	for name, delay := range map[string]time.Duration{"nothing written": 0, "keepalive only": 1400 * time.Millisecond} {
		t.Run(name, func(t *testing.T) {
			rec, upstream := serveOpenAIStreamReadFailover(t, "/v1/chat/completions", 1, streamReadHandlerCreated, delay)

			body := rec.Body.String()
			require.Equal(t, 1, upstream.calls(), "body: %q", body)
			payload := body
			if delay > 0 {
				_, after, found := strings.Cut(body, "event: error\ndata: ")
				require.True(t, found, "body: %q", body)
				payload = after
			} else {
				require.Equal(t, http.StatusBadGateway, rec.Code)
			}
			require.Equal(t, service.OpenAIUpstreamHTTP2StreamErrorCode, gjson.Get(payload, "error.code").String(), "body: %q", body)
			require.Equal(t, "Upstream HTTP/2 stream failed", gjson.Get(payload, "error.message").String())
			require.Equal(t, "upstream_error", gjson.Get(payload, "error.type").String())
		})
	}
}

func TestOpenAIChatStreamReadErrorAfterOutputDoesNotSwitchAccount(t *testing.T) {
	rec, upstream := serveOpenAIStreamReadFailover(
		t,
		"/v1/chat/completions",
		2,
		streamReadHandlerCreated+`data: {"type":"response.output_text.delta","delta":"partial"}`+"\n\n",
		0,
	)

	body := rec.Body.String()
	require.Equal(t, 1, upstream.calls(), "body: %q", body)
	require.Contains(t, body, "partial")
	require.Contains(t, body, service.OpenAIUpstreamHTTP2StreamErrorCode)
	require.NotContains(t, body, "answer from second account")
}
