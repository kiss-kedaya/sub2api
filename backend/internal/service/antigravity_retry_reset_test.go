//go:build unit

package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHandleSmartRetry_LastRetryInfoControlsCooldown(t *testing.T) {
	for _, delay := range []time.Duration{5 * time.Second, 60 * time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			makeBody := func(d string) string {
				return fmt.Sprintf(`{"error":{"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED","metadata":{"model":"gemini-3-flash"}},{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":%q}]}}`, d)
			}
			first := []byte(makeBody("1s"))
			upstream := &mockSmartRetryUpstream{
				responses: []*http.Response{{StatusCode: http.StatusTooManyRequests, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(makeBody(delay.String())))}},
				errors:    []error{nil},
			}
			repo := &stubAntigravityAccountRepo{}
			account := &Account{ID: 2, Type: AccountTypeOAuth, Platform: PlatformAntigravity}
			params := antigravityRetryLoopParams{
				ctx: context.Background(), prefix: "[test]", account: account,
				accessToken: "synthetic-test-token", action: "generateContent", body: []byte(`{"input":"test"}`),
				httpUpstream: upstream, accountRepo: repo,
			}
			resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(first))}
			start := time.Now()
			result := (&AntigravityGatewayService{}).handleSmartRetry(params, resp, first, "https://ag-1.test", 0, []string{"https://ag-1.test"})
			end := time.Now()
			require.NotNil(t, result)
			require.NotNil(t, result.switchError)
			require.Len(t, upstream.calls, 1, "the final reset must not cause another retry")
			require.Len(t, repo.modelRateLimitCalls, 2)
			for _, call := range repo.modelRateLimitCalls {
				require.False(t, call.resetAt.Before(start.Add(delay)), "cooldown must honor the final response")
				require.False(t, call.resetAt.After(end.Add(delay)), "cooldown must not exceed the final delay")
			}
		})
	}
}

func TestHandleSmartRetry_ExplicitRetryAfterOn429SwitchesWithCooldown(t *testing.T) {
	body := []byte(`{"error":{"code":429,"message":"Too many requests","status":"RESOURCE_EXHAUSTED"}}`)
	headers := http.Header{"Retry-After": []string{"45"}}
	repo := &stubAntigravityAccountRepo{}
	account := &Account{ID: 9, Type: AccountTypeOAuth, Platform: PlatformAntigravity}
	var cooldownCalled bool
	var gotRetryAfter string
	params := antigravityRetryLoopParams{
		ctx: context.Background(), prefix: "[test]", account: account,
		accessToken: "synthetic-test-token", action: "generateContent",
		requestedModel: "gemini-3-flash", body: []byte(`{"input":"test"}`),
		httpUpstream: &mockSmartRetryUpstream{}, accountRepo: repo,
		handleError: func(_ context.Context, _ string, _ *Account, statusCode int, hdrs http.Header, _ []byte, _ string, _ int64, _ string, _ bool) *handleModelRateLimitResult {
			cooldownCalled = statusCode == http.StatusTooManyRequests
			gotRetryAfter = hdrs.Get("Retry-After")
			return nil
		},
	}
	resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: headers, Body: io.NopCloser(bytes.NewReader(body))}
	start := time.Now()
	retryAt := antigravity429RetryAt(http.StatusTooManyRequests, headers, body)
	require.False(t, retryAt.Before(start.Add(44*time.Second)))
	result := (&AntigravityGatewayService{}).handleSmartRetry(params, resp, body, "https://ag-1.test", 0, []string{"https://ag-1.test"})
	require.NotNil(t, result)
	require.NotNil(t, result.switchError)
	require.Equal(t, http.StatusTooManyRequests, result.switchError.StatusCode)
	require.Equal(t, "45", result.switchError.ResponseHeaders.Get("Retry-After"))
	require.True(t, cooldownCalled)
	require.Equal(t, "45", gotRetryAfter)
	require.False(t, isBareAntigravity429(http.StatusTooManyRequests, headers, body))
}

func TestHandleSmartRetry_QuotaExhaustedOveragesTriedBeforeLongRetryAfter(t *testing.T) {
	body := []byte(`{"error":{"code":429,"message":"Quota exhausted","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"QUOTA_EXHAUSTED","metadata":{"model":"gemini-3-flash"}}]}}`)
	headers := http.Header{"Retry-After": []string{"3600"}}
	upstream := &mockSmartRetryUpstream{
		responses: []*http.Response{{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"credits ok"}]}}]}`)),
		}},
		errors: []error{nil},
	}
	repo := &stubAntigravityAccountRepo{}
	account := &Account{
		ID:       10,
		Type:     AccountTypeOAuth,
		Platform: PlatformAntigravity,
		Extra: map[string]any{
			"allow_overages": true,
		},
	}
	cooldownCalled := false
	params := antigravityRetryLoopParams{
		ctx:            context.Background(),
		prefix:         "[test]",
		account:        account,
		accessToken:    "synthetic-test-token",
		action:         "generateContent",
		requestedModel: "gemini-3-flash",
		body:           []byte(`{"model":"gemini-3-flash","request":{"contents":[]}}`),
		httpUpstream:   upstream,
		accountRepo:    repo,
		handleError: func(_ context.Context, _ string, _ *Account, _ int, _ http.Header, _ []byte, _ string, _ int64, _ string, _ bool) *handleModelRateLimitResult {
			cooldownCalled = true
			return nil
		},
	}
	resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: headers, Body: io.NopCloser(bytes.NewReader(body))}

	result := (&AntigravityGatewayService{}).handleSmartRetry(params, resp, body, "https://ag-1.test", 0, []string{"https://ag-1.test"})
	require.NotNil(t, result)
	require.Nil(t, result.switchError, "credits overages must succeed before Retry-After>=7s switches away")
	require.NotNil(t, result.resp)
	require.Equal(t, http.StatusOK, result.resp.StatusCode)
	require.Len(t, upstream.calls, 1)
	require.False(t, cooldownCalled)
}
