//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpsTelemetryFieldExtractors(t *testing.T) {
	t.Run("extractOpsUpstreamRequestID prefers response header then event then request header", func(t *testing.T) {
		got := extractOpsUpstreamRequestID(
			service.OpsHeaderSnapshot{"X-Oneapi-Request-Id": "oneapi-999"},
			service.OpsHeaderSnapshot{"x-request-id": "gw-req-1"},
			[]*service.OpsUpstreamErrorEvent{{UpstreamRequestID: "ev-req-1"}},
		)
		require.Equal(t, "oneapi-999", got)

		got = extractOpsUpstreamRequestID(
			nil,
			service.OpsHeaderSnapshot{"x-request-id": "gw-req-1"},
			[]*service.OpsUpstreamErrorEvent{{UpstreamRequestID: "ev-req-2"}},
		)
		require.Equal(t, "ev-req-2", got)

		got = extractOpsUpstreamRequestID(
			nil,
			service.OpsHeaderSnapshot{"x-request-id": "gw-req-3"},
			nil,
		)
		require.Equal(t, "gw-req-3", got)
	})

	t.Run("extractOpsProviderErrorCode parses upstream detail, events, SSE body, and fallback", func(t *testing.T) {
		detail := `{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"too long"}}`
		require.Equal(t, "context_length_exceeded", extractOpsProviderErrorCode("", &detail, nil, nil))

		events := []*service.OpsUpstreamErrorEvent{
			{UpstreamResponseBody: `{"response":{"error":{"code":"rate_limit_exceeded"}}}`},
		}
		require.Equal(t, "rate_limit_exceeded", extractOpsProviderErrorCode("", nil, events, nil))

		sseBody := []byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"busy\"}}\n\n")
		require.Equal(t, "overloaded_error", extractOpsProviderErrorCode("", nil, nil, sseBody))

		require.Equal(t, "custom_code", extractOpsProviderErrorCode("custom_code", nil, nil, nil))
	})

	t.Run("classifyOpsNetworkErrorType classifies transport errors and leaves pure HTTP 4xx empty", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		status400 := 400
		require.Equal(t, "", classifyOpsNetworkErrorType(c, &service.OpsInsertErrorLogInput{
			ErrorPhase:         "upstream",
			ErrorType:          "invalid_request_error",
			StatusCode:         400,
			UpstreamStatusCode: &status400,
			ErrorMessage:       "bad model parameter",
		}))

		cases := []struct {
			name string
			msg  string
			want string
		}{
			{"dns", "dial tcp: lookup api.example.com: no such host", "dns_error"},
			{"refused", "dial tcp 10.0.0.1:443: connect: connection refused", "connection_refused"},
			{"reset", "read tcp: connection reset by peer", "connection_reset"},
			{"tls", "remote error: tls: handshake failure", "tls_error"},
			{"eof", "unexpected EOF while reading upstream body", "eof"},
			{"timeout", "context deadline exceeded (Client.Timeout exceeded)", "timeout"},
			{"cancel", "context canceled by client", "context_canceled"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := classifyOpsNetworkErrorType(c, &service.OpsInsertErrorLogInput{
					ErrorPhase:   "network",
					ErrorType:    "upstream_error",
					StatusCode:   502,
					ErrorMessage: tc.msg,
				})
				require.Equal(t, tc.want, got)
			})
		}
	})
}
