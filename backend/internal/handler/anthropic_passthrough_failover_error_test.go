//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newAnthropicFailoverTestContext(redact bool) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	group := &service.Group{
		ID:                   118,
		Platform:             service.PlatformAnthropic,
		RedactUpstreamErrors: redact,
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, group))
	c.Request = req
	c.Set("api_key", &service.APIKey{ID: 1, GroupID: &group.ID, Group: group})
	return c, rec
}

func TestGatewayHandler_HandleFailoverExhausted_AnthropicPassthroughRawErrorAndShields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &GatewayHandler{}

	t.Run("502 string error Overloaded passes through verbatim with safe headers", func(t *testing.T) {
		c, rec := newAnthropicFailoverTestContext(false)
		raw := []byte(`{"error":"Overloaded"}`)
		h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:           http.StatusBadGateway,
			ResponseBody:         raw,
			AnthropicPassthrough: true,
			ResponseHeaders: http.Header{
				"Content-Type":                       []string{"application/json"},
				"Request-Id":                         []string{"req_502_raw"},
				"Anthropic-Ratelimit-Requests-Limit": []string{"500"},
				"Anthropic-Organization-Id":          []string{"org_118"},
				"Set-Cookie":                         []string{"secret=1"},
			},
		}, service.PlatformAnthropic, false)

		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Equal(t, string(raw), rec.Body.String())
		require.Equal(t, "req_502_raw", rec.Header().Get("Request-Id"))
		require.Equal(t, "500", rec.Header().Get("Anthropic-Ratelimit-Requests-Limit"))
		require.Equal(t, "org_118", rec.Header().Get("Anthropic-Organization-Id"))
		require.Empty(t, rec.Header().Get("Set-Cookie"))
	})

	t.Run("404 and 429 preserve request_id and validated single Retry-After", func(t *testing.T) {
		c, rec := newAnthropicFailoverTestContext(false)
		raw := []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"limit hit"},"request_id":"req_429_raw"}`)
		h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:           http.StatusTooManyRequests,
			ResponseBody:         raw,
			AnthropicPassthrough: true,
			ResponseHeaders: http.Header{
				"Content-Type": []string{"application/json"},
				"Retry-After":  []string{"25"},
				"Request-Id":   []string{"req_429_raw"},
			},
		}, service.PlatformAnthropic, false)

		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Equal(t, string(raw), rec.Body.String())
		require.Equal(t, []string{"25"}, rec.Header().Values("Retry-After"))
		require.Equal(t, "req_429_raw", rec.Header().Get("Request-Id"))

		cUnsafe, recUnsafe := newAnthropicFailoverTestContext(false)
		h.handleFailoverExhausted(cUnsafe, &service.UpstreamFailoverError{
			StatusCode:           http.StatusTooManyRequests,
			ResponseBody:         raw,
			AnthropicPassthrough: true,
			ResponseHeaders: http.Header{
				"Content-Type": []string{"application/json"},
				"Retry-After":  []string{"999999999"},
			},
		}, service.PlatformAnthropic, false)
		require.Equal(t, http.StatusTooManyRequests, recUnsafe.Code)
		require.Empty(t, recUnsafe.Header().Get("Retry-After"))
	})

	t.Run("401 and 403 still mask to 502 even on unredacted passthrough", func(t *testing.T) {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			c, rec := newAnthropicFailoverTestContext(false)
			h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
				StatusCode:           status,
				ResponseBody:         []byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid key"},"request_id":"req_auth"}`),
				AnthropicPassthrough: true,
			}, service.PlatformAnthropic, false)
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.NotContains(t, rec.Body.String(), "req_auth")
		}
	})

	t.Run("financial error is always shielded on unredacted passthrough", func(t *testing.T) {
		c, rec := newAnthropicFailoverTestContext(false)
		h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:           http.StatusPaymentRequired,
			ResponseBody:         []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low"}}`),
			AnthropicPassthrough: true,
		}, service.PlatformAnthropic, false)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Contains(t, rec.Body.String(), service.UpstreamUnavailableMessage)
		require.NotContains(t, rec.Body.String(), "credit balance")
	})

	t.Run("request-body budget 503 is always shielded on unredacted passthrough", func(t *testing.T) {
		c, rec := newAnthropicFailoverTestContext(false)
		h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:           http.StatusServiceUnavailable,
			ResponseBody:         []byte(`{"error":{"message":"Request body buffering capacity is exhausted; retry later","type":"overloaded_error"}}`),
			AnthropicPassthrough: true,
		}, service.PlatformAnthropic, false)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Contains(t, rec.Body.String(), service.UpstreamRequestBodyBudgetClientMessage)
		require.NotContains(t, rec.Body.String(), "buffering capacity")
	})

	t.Run("failover redaction stamped from stricter group blocks raw passthrough", func(t *testing.T) {
		c, rec := newAnthropicFailoverTestContext(false)
		h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:           http.StatusInternalServerError,
			ResponseBody:         []byte(`{"type":"error","error":{"type":"api_error","message":"boom (request id: Synthetic999)"},"request_id":"req_hidden"}`),
			AnthropicPassthrough: true,
			RedactUpstreamErrors: true,
		}, service.PlatformAnthropic, false)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.NotContains(t, rec.Body.String(), "Synthetic999")
		require.NotContains(t, rec.Body.String(), "req_hidden")
	})

	t.Run("non-JSON HTML upstream 502 falls back to JSON wrapper", func(t *testing.T) {
		c, rec := newAnthropicFailoverTestContext(false)
		h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:           http.StatusBadGateway,
			ResponseBody:         []byte(`<html><body>502 Bad Gateway</body></html>`),
			AnthropicPassthrough: true,
		}, service.PlatformAnthropic, false)
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.True(t, gjson.ValidBytes(rec.Body.Bytes()), rec.Body.String())
		require.NotContains(t, rec.Body.String(), "<html>")
	})

	t.Run("streamStarted writes SSE error event instead of raw JSON body", func(t *testing.T) {
		c, rec := newAnthropicFailoverTestContext(false)
		h.handleFailoverExhausted(c, &service.UpstreamFailoverError{
			StatusCode:           http.StatusBadGateway,
			ResponseBody:         []byte(`{"error":"Overloaded"}`),
			AnthropicPassthrough: true,
		}, service.PlatformAnthropic, true)
		require.Contains(t, rec.Body.String(), "data: ")
		require.Contains(t, rec.Body.String(), "Overloaded")
	})
}
