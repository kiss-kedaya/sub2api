package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type countTokensStubUpstream struct {
	calls   atomic.Int32
	status  int
	headers http.Header
	body    string
}

func (u *countTokensStubUpstream) Do(_ *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.calls.Add(1)
	hdr := http.Header{"Content-Type": []string{"application/json"}}
	for k, vals := range u.headers {
		hdr[k] = append([]string(nil), vals...)
	}
	return &http.Response{
		StatusCode: u.status,
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(u.body)),
	}, nil
}

func (u *countTokensStubUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, concurrency)
}

func TestValidateCountTokensRateLimitFallbackExtra(t *testing.T) {
	t.Parallel()

	require.NoError(t, ValidateCountTokensRateLimitFallbackExtra(nil))
	require.NoError(t, ValidateCountTokensRateLimitFallbackExtra(map[string]any{}))

	extraNil := map[string]any{CountTokensRateLimitFallbackExtraKey: nil}
	require.NoError(t, ValidateCountTokensRateLimitFallbackExtra(extraNil))
	require.Equal(t, CountTokensRateLimitFallbackOff, extraNil[CountTokensRateLimitFallbackExtraKey])

	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", CountTokensRateLimitFallbackOff},
		{"off", CountTokensRateLimitFallbackOff},
		{"  OFF ", CountTokensRateLimitFallbackOff},
		{"local_estimate", CountTokensRateLimitFallbackLocalEstimate},
		{" LOCAL_ESTIMATE ", CountTokensRateLimitFallbackLocalEstimate},
		{"return_404", CountTokensRateLimitFallbackReturn404},
		{"local_only", CountTokensRateLimitFallbackLocalOnly},
	} {
		extra := map[string]any{CountTokensRateLimitFallbackExtraKey: tc.in}
		require.NoError(t, ValidateCountTokensRateLimitFallbackExtra(extra), tc.in)
		require.Equal(t, tc.want, extra[CountTokensRateLimitFallbackExtraKey])
	}

	for _, bad := range []any{"invalid", true, 123, []string{"local_estimate"}} {
		extra := map[string]any{CountTokensRateLimitFallbackExtraKey: bad}
		require.Error(t, ValidateCountTokensRateLimitFallbackExtra(extra), "expected error for %v", bad)
	}
}

func TestAccountGetCountTokensRateLimitFallbackMode(t *testing.T) {
	t.Parallel()

	var nilAcc *Account
	require.Equal(t, CountTokensRateLimitFallbackOff, nilAcc.GetCountTokensRateLimitFallbackMode())

	// Non-Anthropic or non-APIKey accounts always stay off.
	require.Equal(t, CountTokensRateLimitFallbackOff, (&Account{
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{CountTokensRateLimitFallbackExtraKey: CountTokensRateLimitFallbackLocalEstimate},
	}).GetCountTokensRateLimitFallbackMode())
	require.Equal(t, CountTokensRateLimitFallbackOff, (&Account{
		Platform: PlatformAnthropic,
		Type:     AccountTypeOAuth,
		Extra:    map[string]any{CountTokensRateLimitFallbackExtraKey: CountTokensRateLimitFallbackLocalEstimate},
	}).GetCountTokensRateLimitFallbackMode())

	for _, mode := range []string{
		CountTokensRateLimitFallbackOff,
		CountTokensRateLimitFallbackLocalEstimate,
		CountTokensRateLimitFallbackReturn404,
		CountTokensRateLimitFallbackLocalOnly,
	} {
		acc := &Account{
			Platform: PlatformAnthropic,
			Type:     AccountTypeAPIKey,
			Extra:    map[string]any{CountTokensRateLimitFallbackExtraKey: mode},
		}
		require.Equal(t, mode, acc.GetCountTokensRateLimitFallbackMode())
	}
}

func TestParseCountTokensRetryAfter(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	require.Equal(t, defaultCountTokensRateLimitHold, parseCountTokensRetryAfter(nil, now))
	require.Equal(t, defaultCountTokensRateLimitHold, parseCountTokensRetryAfter(http.Header{}, now))
	require.Equal(t, defaultCountTokensRateLimitHold, parseCountTokensRetryAfter(http.Header{"Retry-After": []string{"0"}}, now))
	require.Equal(t, defaultCountTokensRateLimitHold, parseCountTokensRetryAfter(http.Header{"Retry-After": []string{"garbage"}}, now))
	require.Equal(t, minCountTokensRateLimitHold, parseCountTokensRetryAfter(http.Header{"Retry-After": []string{"5"}}, now))
	require.Equal(t, 45*time.Second, parseCountTokensRetryAfter(http.Header{"Retry-After": []string{"45"}}, now))
	require.Equal(t, maxCountTokensRateLimitHold, parseCountTokensRetryAfter(http.Header{"Retry-After": []string{"300"}}, now))
	require.Equal(t, maxCountTokensRateLimitHold, parseCountTokensRetryAfter(http.Header{"Retry-After": []string{"9223372037"}}, now))
	require.Equal(t, maxCountTokensRateLimitHold, parseCountTokensRetryAfter(http.Header{"Retry-After": []string{"99999999999999999999999999"}}, now))
	require.Equal(t, defaultCountTokensRateLimitHold, parseCountTokensRetryAfter(http.Header{"Retry-After": []string{"-99999999999999999999999999"}}, now))

	futureDate := now.Add(40 * time.Second).Format(http.TimeFormat)
	require.Equal(t, 40*time.Second, parseCountTokensRetryAfter(http.Header{"Retry-After": []string{futureDate}}, now))
}

func TestCountTokensRateLimitGuardMonotonicAndBoundedEviction(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	guard := &countTokensRateLimitGuard{now: func() time.Time { return now }}

	// Monotonic extension: a concurrent shorter 15s hold must not shrink an active 60s hold.
	require.Equal(t, 60*time.Second, guard.noteRateLimited(42, http.Header{"Retry-After": []string{"60"}}))
	guard.noteRateLimited(42, http.Header{"Retry-After": []string{"15"}})
	now = now.Add(30 * time.Second)
	require.True(t, guard.isCoolingDown(42), "active 60s cooldown must not be shortened by a 15s Retry-After")

	// Fill to capacity with staggered expiry: earliest entry (ID 1001) should be evicted, not the whole map.
	base := time.Date(2026, 12, 24, 13, 0, 0, 0, time.UTC)
	guard2 := &countTokensRateLimitGuard{now: func() time.Time { return base }}
	guard2.noteRateLimited(1001, http.Header{"Retry-After": []string{"15"}})
	for i := int64(2); i <= maxCountTokensRateLimitGuardStates; i++ {
		guard2.noteRateLimited(1000+i, http.Header{"Retry-After": []string{"60"}})
	}
	guard2.noteRateLimited(9999, http.Header{"Retry-After": []string{"60"}})
	require.False(t, guard2.isCoolingDown(1001), "earliest-expiring account should be evicted")
	require.True(t, guard2.isCoolingDown(1002), "newer active cooldowns must be retained")
	require.True(t, guard2.isCoolingDown(9999), "newly inserted account must be cooling down")
}

func TestEstimateAnthropicCountTokensFallbackExoticAndLargePayloads(t *testing.T) {
	t.Parallel()

	// Exotic thinking / web_search_tool_result / content-document blocks dropped by
	// AnthropicToResponses must not collapse to 1.
	exoticBody := []byte(`{"model":"claude-opus-5-6","messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"` + strings.Repeat("architecture design specification ", 40) + `","signature":"sig_test"}]}]}`)
	require.Greater(t, estimateAnthropicCountTokensFallback(exoticBody), 50)

	// Large (>256 KiB) or base64 payloads use the zero-decode scanner and return a positive estimate.
	largeBase64 := []byte(`{"model":"claude-opus-5-6","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + strings.Repeat("AAAA", 1024) + `"}},{"type":"text","text":"Describe this diagram in detail please."}]}]}`)
	require.Greater(t, estimateAnthropicCountTokensFallback(largeBase64), 10)
}

func TestForwardCountTokensRateLimitFallback(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	const sampleBody = `{"model":"claude-opus-5-6","system":"You are a concise assistant.","messages":[{"role":"user","content":"Count the tokens in this Anthropic request payload please."}]}`
	const rateLimit429Body = `{"type":"error","error":{"type":"rate_limit_error","message":"This request would exceed your rate limit of 2 requests per minute for the token counting endpoint. Please try again later."}}`

	newCtx := func(body string) (*gin.Context, *httptest.ResponseRecorder, *ParsedRequest) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages/count_tokens", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		c.Request = req
		parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(body)), "")
		require.NoError(t, err)
		return c, rec, parsed
	}

	makeAccount := func(id int64, passthrough bool, mode string) *Account {
		extra := map[string]any{}
		if passthrough {
			extra["anthropic_passthrough"] = true
		}
		if mode != "" {
			extra[CountTokensRateLimitFallbackExtraKey] = mode
		}
		return &Account{
			ID:          id,
			Name:        "relay-anthropic",
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://relay.example.com"},
			Extra:       extra,
		}
	}

	for _, passthrough := range []bool{false, true} {
		pathName := "standard"
		if passthrough {
			pathName = "passthrough"
		}

		t.Run(pathName+"_off_preserves_429_error", func(t *testing.T) {
			t.Parallel()
			up := &countTokensStubUpstream{status: http.StatusTooManyRequests, body: rateLimit429Body}
			svc := &GatewayService{cfg: &config.Config{}, httpUpstream: up}
			c, rec, parsed := newCtx(sampleBody)

			err := svc.ForwardCountTokens(context.Background(), c, makeAccount(101, passthrough, CountTokensRateLimitFallbackOff), parsed)
			require.Error(t, err)
			require.Equal(t, http.StatusTooManyRequests, rec.Code)
			require.Equal(t, int32(1), up.calls.Load())
		})

		t.Run(pathName+"_local_estimate_falls_back_cools_down_and_recovers", func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
			up := &countTokensStubUpstream{
				status:  http.StatusTooManyRequests,
				headers: http.Header{"Retry-After": []string{"20"}},
				body:    rateLimit429Body,
			}
			svc := &GatewayService{cfg: &config.Config{}, httpUpstream: up}
			svc.countTokensRateLimit.now = func() time.Time { return now }
			acc := makeAccount(202, passthrough, CountTokensRateLimitFallbackLocalEstimate)

			// 1st call hits upstream 429 -> local estimate 200, nil error, no ops upstream error.
			c1, rec1, p1 := newCtx(sampleBody)
			require.NoError(t, svc.ForwardCountTokens(context.Background(), c1, acc, p1))
			require.Equal(t, http.StatusOK, rec1.Code)
			var resp1 map[string]int
			require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &resp1))
			require.Greater(t, resp1["input_tokens"], 5)
			_, hasOpsErr := c1.Get(OpsUpstreamStatusCodeKey)
			require.False(t, hasOpsErr, "429 fallback must not record ops upstream error")
			require.Equal(t, int32(1), up.calls.Load())

			// 2nd call inside 20s cooldown skips upstream completely and returns local estimate 200.
			now = now.Add(10 * time.Second)
			c2, rec2, p2 := newCtx(sampleBody)
			require.NoError(t, svc.ForwardCountTokens(context.Background(), c2, acc, p2))
			require.Equal(t, http.StatusOK, rec2.Code)
			require.Equal(t, int32(1), up.calls.Load(), "cooldown must skip doomed upstream 429")

			// After cooldown expires and upstream recovers, normal 200 upstream result is returned.
			now = now.Add(15 * time.Second)
			up.status = http.StatusOK
			up.body = `{"input_tokens":777}`
			c3, rec3, p3 := newCtx(sampleBody)
			require.NoError(t, svc.ForwardCountTokens(context.Background(), c3, acc, p3))
			require.Equal(t, http.StatusOK, rec3.Code)
			require.JSONEq(t, `{"input_tokens":777}`, rec3.Body.String())
			require.Equal(t, int32(2), up.calls.Load())
		})

		t.Run(pathName+"_return_404_falls_back_and_cools_down", func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
			up := &countTokensStubUpstream{status: http.StatusTooManyRequests, body: rateLimit429Body}
			svc := &GatewayService{cfg: &config.Config{}, httpUpstream: up}
			svc.countTokensRateLimit.now = func() time.Time { return now }
			acc := makeAccount(303, passthrough, CountTokensRateLimitFallbackReturn404)

			c1, rec1, p1 := newCtx(sampleBody)
			require.NoError(t, svc.ForwardCountTokens(context.Background(), c1, acc, p1))
			require.Equal(t, http.StatusNotFound, rec1.Code)
			require.Contains(t, rec1.Body.String(), `"not_found_error"`)
			require.Equal(t, int32(1), up.calls.Load())

			c2, rec2, p2 := newCtx(sampleBody)
			require.NoError(t, svc.ForwardCountTokens(context.Background(), c2, acc, p2))
			require.Equal(t, http.StatusNotFound, rec2.Code)
			require.Equal(t, int32(1), up.calls.Load())
		})

		t.Run(pathName+"_local_only_skips_upstream_completely", func(t *testing.T) {
			t.Parallel()
			up := &countTokensStubUpstream{status: http.StatusTooManyRequests, body: rateLimit429Body}
			svc := &GatewayService{cfg: &config.Config{}, httpUpstream: up}
			acc := makeAccount(404, passthrough, CountTokensRateLimitFallbackLocalOnly)

			c, rec, p := newCtx(sampleBody)
			require.NoError(t, svc.ForwardCountTokens(context.Background(), c, acc, p))
			require.Equal(t, http.StatusOK, rec.Code)
			var resp map[string]int
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			require.Greater(t, resp["input_tokens"], 5)
			require.Zero(t, up.calls.Load(), "local_only must never call upstream")
		})

		t.Run(pathName+"_non_429_errors_not_swallowed", func(t *testing.T) {
			t.Parallel()
			up := &countTokensStubUpstream{
				status: http.StatusBadRequest,
				body:   `{"type":"error","error":{"type":"invalid_request_error","message":"bad body"}}`,
			}
			svc := &GatewayService{cfg: &config.Config{}, httpUpstream: up}
			acc := makeAccount(505, passthrough, CountTokensRateLimitFallbackLocalEstimate)

			c, rec, p := newCtx(sampleBody)
			err := svc.ForwardCountTokens(context.Background(), c, acc, p)
			require.Error(t, err)
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Equal(t, int32(1), up.calls.Load())
		})

		t.Run(pathName+"_financial_429_not_swallowed_or_cooled_down", func(t *testing.T) {
			t.Parallel()
			up := &countTokensStubUpstream{
				status: http.StatusTooManyRequests,
				body:   `{"type":"error","error":{"type":"insufficient_quota","message":"You exceeded your current quota, please check your plan and billing details."}}`,
			}
			svc := &GatewayService{cfg: &config.Config{}, httpUpstream: up}
			acc := makeAccount(606, passthrough, CountTokensRateLimitFallbackLocalEstimate)

			c, rec, p := newCtx(sampleBody)
			err := svc.ForwardCountTokens(context.Background(), c, acc, p)
			require.Error(t, err)
			expectedStatus := http.StatusTooManyRequests
			if passthrough {
				// GuardUpstreamFinancialError shields upstream billing errors as 502 on passthrough.
				expectedStatus = http.StatusBadGateway
			}
			require.Equal(t, expectedStatus, rec.Code)
			require.False(t, svc.countTokensRateLimit.isCoolingDown(acc.ID), "financial 429 must not arm count_tokens fallback cooldown")
			require.Equal(t, int32(1), up.calls.Load())
		})
	}
}
