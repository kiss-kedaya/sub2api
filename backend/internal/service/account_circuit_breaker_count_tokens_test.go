package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type circuitBreakerObservedTestUpstream struct {
	observer UpstreamAttemptObserver
	status   int
	body     string
	err      error
}

func (u *circuitBreakerObservedTestUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	var resp *http.Response
	if u.err == nil {
		resp = &http.Response{
			StatusCode: u.status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(u.body)),
		}
	}
	if u.observer != nil {
		if bodyObs, ok := u.observer.(UpstreamAttemptBodyObserver); ok && u.err == nil && resp != nil &&
			bodyObs.WantsAttemptBody(req.Context(), accountID, resp.StatusCode) {
			bodyObs.ObserveUpstreamAttemptBody(req.Context(), accountID, resp.StatusCode, nil, []byte(u.body))
		} else {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			u.observer.ObserveUpstreamAttempt(req.Context(), accountID, status, u.err)
		}
	}
	return resp, u.err
}

func (u *circuitBreakerObservedTestUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, concurrency)
}

func TestAccountCircuitBreaker_SkipContextNeverSamplesOrTripsOrResetsOpen(t *testing.T) {
	t.Parallel()

	settings := DefaultAccountCircuitBreakerSettings()
	settings.MinRequests = 5
	settings.FastTripMinRequests = 5
	var trips []AccountCircuitTrip
	breaker := NewAccountCircuitBreaker(settings, func(_ context.Context, trip AccountCircuitTrip) error {
		trips = append(trips, trip)
		return nil
	})
	breaker.RunPersistSynchronouslyForTest()

	const accountID int64 = 501
	baseCtx := context.WithValue(context.Background(), ctxkey.UserID, int64(42))
	baseCtx = context.WithValue(baseCtx, ctxkey.AccountID, accountID)
	baseCtx = context.WithValue(baseCtx, ctxkey.Platform, PlatformAnthropic)
	skipCtx := context.WithValue(baseCtx, ctxkey.SkipAccountCircuitBreaker, true)

	// 1. Even 20 consecutive 500s / transport errors with SkipAccountCircuitBreaker must record 0 samples and never trip.
	require.False(t, breaker.WantsAttemptBody(skipCtx, accountID, http.StatusBadRequest))
	for i := 0; i < 20; i++ {
		breaker.ObserveUpstreamAttempt(skipCtx, accountID, http.StatusInternalServerError, nil)
		breaker.ObserveUpstreamAttemptBody(skipCtx, accountID, http.StatusBadRequest, nil, []byte(`{"error":{"message":"This organization has been disabled."}}`))
		breaker.ObserveUpstreamStreamError(skipCtx, accountID, errors.New("stream error: stream ID 1; INTERNAL_ERROR"))
	}
	require.Zero(t, breaker.Stats().Observed)
	require.Zero(t, breaker.Stats().Failures)
	require.Zero(t, breaker.Stats().Trips)
	require.Empty(t, trips)
	require.False(t, breaker.IsOpen(accountID))

	// 2. Trip the account via real generation traffic (10 consecutive 500s = fast trip).
	for i := 0; i < 10; i++ {
		breaker.ObserveUpstreamAttempt(baseCtx, accountID, http.StatusInternalServerError, nil)
	}
	require.True(t, breaker.IsOpen(accountID))
	require.Len(t, trips, 1)

	// 3. A subsequent count_tokens request with SkipAccountCircuitBreaker must NOT clear the open breaker.
	breaker.ObserveUpstreamAttempt(skipCtx, accountID, http.StatusOK, nil)
	breaker.ObserveUpstreamAttempt(skipCtx, accountID, http.StatusInternalServerError, nil)
	require.True(t, breaker.IsOpen(accountID), "skip ctx must not reset an already-open circuit breaker")
}

func TestCountTokensForwardersSkipAccountCircuitBreaker(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	makeGatewayCtx := func(path, body string, accountID int64, platform string) (*gin.Context, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx := context.WithValue(context.Background(), ctxkey.UserID, int64(99))
		ctx = context.WithValue(ctx, ctxkey.AccountID, accountID)
		ctx = context.WithValue(ctx, ctxkey.Platform, platform)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		c.Request = req
		return c, rec
	}

	t.Run("Anthropic ForwardCountTokens and Passthrough never trip circuit breaker on repeated 500s", func(t *testing.T) {
		t.Parallel()
		for _, passthrough := range []bool{false, true} {
			name := "standard"
			if passthrough {
				name = "passthrough"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				settings := DefaultAccountCircuitBreakerSettings()
				settings.MinRequests = 5
				settings.FastTripMinRequests = 5
				breaker := NewAccountCircuitBreaker(settings, nil)
				breaker.RunPersistSynchronouslyForTest()
				upstream := &circuitBreakerObservedTestUpstream{
					observer: breaker,
					status:   http.StatusInternalServerError,
					body:     `{"error":{"type":"api_error","message":"upstream 500"}}`,
				}
				svc := &GatewayService{
					cfg:          &config.Config{Gateway: config.GatewayConfig{ResponseHeaderTimeout: 10}},
					httpUpstream: upstream,
				}
				extra := map[string]any{}
				if passthrough {
					extra["anthropic_passthrough"] = true
				}
				account := &Account{
					ID:          601,
					Name:        "relay-anthropic",
					Platform:    PlatformAnthropic,
					Type:        AccountTypeAPIKey,
					Credentials: map[string]any{"api_key": "relay-secret-val", "base_url": "https://relay.example.com"},
					Extra:       extra,
				}
				rawBody := `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`
				for i := 0; i < 12; i++ {
					c, _ := makeGatewayCtx("/v1/messages/count_tokens", rawBody, account.ID, PlatformAnthropic)
					parsed, err := ParseGatewayRequest(NewRequestBodyRef([]byte(rawBody)), "")
					require.NoError(t, err)
					err = svc.ForwardCountTokens(c.Request.Context(), c, account, parsed)
					require.Error(t, err)
				}
				require.Zero(t, breaker.Stats().Observed)
				require.Zero(t, breaker.Stats().Failures)
				require.Zero(t, breaker.Stats().Trips)
				require.False(t, breaker.IsOpen(account.ID))
			})
		}
	})

	t.Run("OpenAI ForwardResponsesInputTokens and ForwardCountTokensAsAnthropic never trip circuit breaker on repeated 500s", func(t *testing.T) {
		t.Parallel()
		settings := DefaultAccountCircuitBreakerSettings()
		settings.MinRequests = 5
		settings.FastTripMinRequests = 5
		breaker := NewAccountCircuitBreaker(settings, nil)
		breaker.RunPersistSynchronouslyForTest()
		upstream := &circuitBreakerObservedTestUpstream{
			observer: breaker,
			status:   http.StatusInternalServerError,
			body:     `{"error":{"message":"upstream 500"}}`,
		}
		svc := &OpenAIGatewayService{
			cfg:          &config.Config{Gateway: config.GatewayConfig{ResponseHeaderTimeout: 10}},
			httpUpstream: upstream,
		}
		account := &Account{
			ID:          602,
			Name:        "openai-direct",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "openai-secret-val"},
		}
		for i := 0; i < 12; i++ {
			c1, _ := makeGatewayCtx("/v1/responses/input_tokens", `{"model":"gpt-5.4","input":"hello"}`, account.ID, PlatformOpenAI)
			err := svc.ForwardResponsesInputTokens(c1.Request.Context(), c1, account, []byte(`{"model":"gpt-5.4","input":"hello"}`))
			require.Error(t, err)

			c2, _ := makeGatewayCtx("/v1/messages/count_tokens", `{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}]}`, account.ID, PlatformOpenAI)
			err = svc.ForwardCountTokensAsAnthropic(c2.Request.Context(), c2, account, []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}]}`), "")
			require.Error(t, err)
		}
		require.Zero(t, breaker.Stats().Observed)
		require.Zero(t, breaker.Stats().Failures)
		require.Zero(t, breaker.Stats().Trips)
		require.False(t, breaker.IsOpen(account.ID))
	})

	t.Run("withCountTokensExchangeTimeout sets SkipAccountCircuitBreaker and deadline", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := withCountTokensExchangeTimeout(context.Background(), &config.Config{
			Gateway: config.GatewayConfig{ResponseHeaderTimeout: 5},
		})
		defer cancel()
		require.True(t, skipAccountCircuitBreaker(ctx))
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.WithinDuration(t, time.Now().Add(5*time.Second), deadline, 2*time.Second)
	})
}
