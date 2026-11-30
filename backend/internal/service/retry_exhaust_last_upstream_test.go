//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAntigravityAccountSwitchError_ToUpstreamFailoverError(t *testing.T) {
	t.Run("preserves real upstream status headers and body", func(t *testing.T) {
		headers := http.Header{"Retry-After": []string{"9"}}
		body := []byte(`{"error":{"code":429,"message":"quota exhausted on last attempt"}}`)
		switchErr := &AntigravityAccountSwitchError{
			OriginalAccountID: 12,
			RateLimitedModel:  "gemini-3-flash",
			IsStickySession:   true,
			StatusCode:        http.StatusTooManyRequests,
			ResponseHeaders:   headers,
			ResponseBody:      body,
		}

		failoverErr := switchErr.toUpstreamFailoverError()
		require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
		require.Equal(t, "9", failoverErr.ResponseHeaders.Get("Retry-After"))
		require.Equal(t, body, failoverErr.ResponseBody)
		require.True(t, failoverErr.ForceCacheBilling)
		require.False(t, failoverErr.LocalSkipWithoutUpstream)

		// Mutating original headers/body must not mutate cloned fields.
		headers.Set("Retry-After", "999")
		body[0] = 'X'
		require.Equal(t, "9", failoverErr.ResponseHeaders.Get("Retry-After"))
		require.NotEqual(t, byte('X'), failoverErr.ResponseBody[0])
	})

	t.Run("pre-check skip marks LocalSkipWithoutUpstream with 503 fallback", func(t *testing.T) {
		switchErr := &AntigravityAccountSwitchError{
			OriginalAccountID: 15,
			RateLimitedModel:  "gemini-3-flash",
			IsStickySession:   true,
			PreCheckSkip:      true,
		}

		failoverErr := switchErr.toUpstreamFailoverError()
		require.Equal(t, http.StatusServiceUnavailable, failoverErr.StatusCode)
		require.True(t, failoverErr.ForceCacheBilling)
		require.True(t, failoverErr.LocalSkipWithoutUpstream)
	})
}

func TestAntigravitySmartRetryExhausted_UsesLastAttemptStatusAndBody(t *testing.T) {
	initialBody := []byte(`{
		"error": {
			"code": 503,
			"message": "attempt-0-initial-overload",
			"status": "RESOURCE_EXHAUSTED",
			"details": [
				{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "metadata": {"model": "gemini-3-flash"}, "reason": "RATE_LIMIT_EXCEEDED"},
				{"@type": "type.googleapis.com/google.rpc.RetryInfo", "retryDelay": "0.05s"}
			]
		}
	}`)
	lastRetryBody := []byte(`{"error":{"code":429,"message":"last-retry-rate-limit-detail"}}`)

	account := &Account{
		ID:          81,
		Name:        "ag-last-attempt",
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
	}

	t.Run("multi-account switchError carries final retry 429 instead of initial 503", func(t *testing.T) {
		upstream := &mockSmartRetryUpstream{
			responses: []*http.Response{
				{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Retry-After": []string{"11"}},
					Body:       io.NopCloser(bytes.NewReader(lastRetryBody)),
				},
			},
			errors: []error{nil},
		}
		repo := &stubAntigravityAccountRepo{}
		cache := &stubSmartRetryCache{}
		svc := &AntigravityGatewayService{cache: cache}

		initialResp := &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Header:     http.Header{"Retry-After": []string{"1"}},
			Body:       io.NopCloser(bytes.NewReader(initialBody)),
		}
		params := antigravityRetryLoopParams{
			ctx:             context.Background(),
			prefix:          "[test-last-retry]",
			account:         account,
			accessToken:     "test-token",
			action:          "generateContent",
			body:            []byte(`{"input":"hi"}`),
			httpUpstream:    upstream,
			accountRepo:     repo,
			isStickySession: true,
			groupID:         5,
			sessionHash:     "sess-last-retry",
		}

		res := svc.handleSmartRetry(params, initialResp, initialBody, "https://ag-1.test", 0, []string{"https://ag-1.test"})
		require.NotNil(t, res)
		require.NotNil(t, res.switchError)
		require.Equal(t, http.StatusTooManyRequests, res.switchError.StatusCode)
		require.Equal(t, "11", res.switchError.ResponseHeaders.Get("Retry-After"))
		require.Contains(t, string(res.switchError.ResponseBody), "last-retry-rate-limit-detail")
		require.NotContains(t, string(res.switchError.ResponseBody), "attempt-0-initial-overload")

		failoverErr := res.switchError.toUpstreamFailoverError()
		require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
		require.Equal(t, "11", failoverErr.ResponseHeaders.Get("Retry-After"))
		require.Contains(t, string(failoverErr.ResponseBody), "last-retry-rate-limit-detail")
		require.False(t, failoverErr.LocalSkipWithoutUpstream)
	})

	t.Run("single-account short-delay exhausted returns final retry 429 instead of initial 503", func(t *testing.T) {
		upstream := &mockSmartRetryUpstream{
			responses: []*http.Response{
				{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Retry-After": []string{"7"}},
					Body:       io.NopCloser(bytes.NewReader(lastRetryBody)),
				},
			},
			errors: []error{nil},
		}
		repo := &stubAntigravityAccountRepo{}
		svc := &AntigravityGatewayService{}

		initialResp := &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Header:     http.Header{"Retry-After": []string{"1"}},
			Body:       io.NopCloser(bytes.NewReader(initialBody)),
		}
		params := antigravityRetryLoopParams{
			ctx:          ctxWithSingleAccountRetry(),
			prefix:       "[test-single-last-retry]",
			account:      account,
			accessToken:  "test-token",
			action:       "generateContent",
			body:         []byte(`{"input":"hi"}`),
			httpUpstream: upstream,
			accountRepo:  repo,
		}

		res := svc.handleSmartRetry(params, initialResp, initialBody, "https://ag-1.test", 0, []string{"https://ag-1.test"})
		require.NotNil(t, res)
		require.Nil(t, res.switchError)
		require.NotNil(t, res.resp)
		require.Equal(t, http.StatusTooManyRequests, res.resp.StatusCode)
		require.Equal(t, "7", res.resp.Header.Get("Retry-After"))
		body, err := io.ReadAll(res.resp.Body)
		require.NoError(t, err)
		require.Contains(t, string(body), "last-retry-rate-limit-detail")
		require.NotContains(t, string(body), "attempt-0-initial-overload")
	})
}

func TestAntigravitySingleAccountRetryInPlace_UsesLastAttemptStatusAndBody(t *testing.T) {
	initialBody := []byte(`{"error":{"code":503,"message":"initial-503-before-inplace"}}`)
	retry1Body := []byte(`{"error":{"code":503,"message":"retry-1-still-503","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"1s"}]}}`)
	retry3Body := []byte(`{"error":{"code":429,"message":"retry-3-final-429-exhausted"}}`)

	upstream := &mockSmartRetryUpstream{
		responses: []*http.Response{
			{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(retry1Body))},
			{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(retry1Body))},
			{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"13"}}, Body: io.NopCloser(bytes.NewReader(retry3Body))},
		},
		errors: []error{nil, nil, nil},
	}

	account := &Account{ID: 82, Name: "ag-inplace", Platform: PlatformAntigravity, Type: AccountTypeOAuth, Status: StatusActive, Schedulable: true, Concurrency: 1}
	initialResp := &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Header:     http.Header{"Retry-After": []string{"1"}},
		Body:       io.NopCloser(bytes.NewReader(initialBody)),
	}
	params := antigravityRetryLoopParams{
		ctx:          ctxWithSingleAccountRetry(),
		prefix:       "[test-inplace-last]",
		account:      account,
		accessToken:  "test-token",
		action:       "generateContent",
		body:         []byte(`{"input":"hi"}`),
		httpUpstream: upstream,
	}

	svc := &AntigravityGatewayService{}
	res := svc.handleSingleAccountRetryInPlace(params, initialResp, initialBody, "https://ag-1.test", 1*time.Second, "gemini-3-flash")
	require.NotNil(t, res)
	require.NotNil(t, res.resp)
	require.Equal(t, http.StatusTooManyRequests, res.resp.StatusCode)
	require.Equal(t, "13", res.resp.Header.Get("Retry-After"))
	body, err := io.ReadAll(res.resp.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "retry-3-final-429-exhausted")
	require.NotContains(t, string(body), "initial-503-before-inplace")
}

func TestGatewayService_HandleRetryExhaustedError_ReturnsLastUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &GatewayService{cfg: &config.Config{}}
	account := &Account{ID: 55, Name: "acc-retry-exhausted", Platform: PlatformAnthropic, Type: AccountTypeAPIKey}

	tests := []struct {
		name           string
		upstreamStatus int
		upstreamBody   string
		wantStatus     int
		wantErrType    string
		wantContains   string
		wantNotContain string
	}{
		{
			name:           "preserves upstream 429 and message",
			upstreamStatus: http.StatusTooManyRequests,
			upstreamBody:   `{"type":"error","error":{"type":"rate_limit_error","message":"upstream rate limit on final retry"}}`,
			wantStatus:     http.StatusTooManyRequests,
			wantErrType:    "rate_limit_error",
			wantContains:   "upstream rate limit on final retry",
		},
		{
			name:           "preserves upstream 500 and message",
			upstreamStatus: http.StatusInternalServerError,
			upstreamBody:   `{"type":"error","error":{"type":"api_error","message":"upstream internal boom"}}`,
			wantStatus:     http.StatusInternalServerError,
			wantErrType:    "api_error",
			wantContains:   "upstream internal boom",
		},
		{
			name:           "preserves upstream 529 overloaded",
			upstreamStatus: 529,
			upstreamBody:   `{"type":"error","error":{"type":"overloaded_error","message":"upstream overloaded 529"}}`,
			wantStatus:     529,
			wantErrType:    "overloaded_error",
			wantContains:   "upstream overloaded 529",
		},
		{
			name:           "preserves genuine upstream 503",
			upstreamStatus: http.StatusServiceUnavailable,
			upstreamBody:   `{"type":"error","error":{"type":"overloaded_error","message":"provider genuinely returned 503"}}`,
			wantStatus:     http.StatusServiceUnavailable,
			wantErrType:    "overloaded_error",
			wantContains:   "provider genuinely returned 503",
		},
		{
			name:           "masks upstream 401 to 502 instead of 401 or 503",
			upstreamStatus: http.StatusUnauthorized,
			upstreamBody:   `{"type":"error","error":{"type":"authentication_error","message":"invalid provider key"}}`,
			wantStatus:     http.StatusBadGateway,
			wantErrType:    "upstream_error",
			wantContains:   "invalid provider key",
		},
		{
			name:           "masks upstream financial error to 502 without leaking balance",
			upstreamStatus: http.StatusBadRequest,
			upstreamBody:   `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API"}}`,
			wantStatus:     http.StatusBadGateway,
			wantErrType:    "upstream_error",
			wantContains:   UpstreamUnavailableMessage,
			wantNotContain: "credit balance",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

			resp := &http.Response{
				StatusCode: tt.upstreamStatus,
				Header:     http.Header{"X-Request-Id": []string{"req-final-retry"}},
				Body:       io.NopCloser(bytes.NewBufferString(tt.upstreamBody)),
			}

			res, err := svc.handleRetryExhaustedError(context.Background(), resp, c, account)
			require.Nil(t, res)
			require.Error(t, err)
			require.Equal(t, tt.wantStatus, rec.Code, rec.Body.String())

			var payload struct {
				Type  string `json:"type"`
				Error struct {
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
			require.Equal(t, "error", payload.Type)
			require.Equal(t, tt.wantErrType, payload.Error.Type)
			require.Contains(t, payload.Error.Message, tt.wantContains)
			if tt.wantNotContain != "" {
				require.NotContains(t, payload.Error.Message, tt.wantNotContain)
			}
		})
	}
}
