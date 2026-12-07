//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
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
		// Explicit Retry-After on 429 switches/fails over with the actual 429 so
		// single-account exhaustion does not retry it as a capacity 503.
		require.NotNil(t, res.switchError)
		require.Equal(t, http.StatusTooManyRequests, res.switchError.StatusCode)
		require.Equal(t, "7", res.switchError.ResponseHeaders.Get("Retry-After"))
		require.Contains(t, string(res.switchError.ResponseBody), "last-retry-rate-limit-detail")
		require.NotContains(t, string(res.switchError.ResponseBody), "attempt-0-initial-overload")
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
	require.NotNil(t, res.switchError)
	require.Equal(t, http.StatusTooManyRequests, res.switchError.StatusCode)
	require.Equal(t, "13", res.switchError.ResponseHeaders.Get("Retry-After"))
	require.Contains(t, string(res.switchError.ResponseBody), "retry-3-final-429-exhausted")
	require.NotContains(t, string(res.switchError.ResponseBody), "initial-503-before-inplace")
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

func TestReviewFixes_ServiceRetryExhaustionEdgeCases(t *testing.T) {
	t.Run("handleModelRateLimit preserves upstream Retry-After headers on SwitchError", func(t *testing.T) {
		svc := &AntigravityGatewayService{}
		account := &Account{ID: 91, Platform: PlatformAntigravity, Type: AccountTypeOAuth}
		body := []byte(`{
			"error": {
				"code": 429,
				"message": "quota exhausted",
				"status": "RESOURCE_EXHAUSTED",
				"details": [
					{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "metadata": {"model": "gemini-3-flash"}, "reason": "RATE_LIMIT_EXCEEDED"},
					{"@type": "type.googleapis.com/google.rpc.RetryInfo", "retryDelay": "30s"}
				]
			}
		}`)
		res := svc.handleUpstreamError(
			context.Background(), "[test]", account,
			http.StatusTooManyRequests, http.Header{"Retry-After": []string{"30"}}, body,
			"gemini-3-flash", 1, "sess", true,
		)
		require.NotNil(t, res)
		require.NotNil(t, res.SwitchError)
		require.Equal(t, http.StatusTooManyRequests, res.SwitchError.StatusCode)
		require.Equal(t, "30", res.SwitchError.ResponseHeaders.Get("Retry-After"))
		failoverErr := res.SwitchError.toUpstreamFailoverError()
		require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
		require.Equal(t, "30", failoverErr.ResponseHeaders.Get("Retry-After"))
	})

	t.Run("newOpenAIWSCapacityShedFailoverError preserves explicit status from WS payload", func(t *testing.T) {
		svc := &OpenAIGatewayService{}
		acc := &Account{ID: 92, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		body429 := []byte(`{"type":"error","status":429,"error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later."}}`)
		err429 := svc.newOpenAIWSCapacityShedFailoverError(acc, nil, body429, "Our servers are currently overloaded. Please try again later.")
		require.Equal(t, http.StatusTooManyRequests, err429.StatusCode)
		require.Equal(t, http.StatusTooManyRequests, err429.ClientStatusCode)

		bodyNoStatus := []byte(`{"type":"error","error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later."}}`)
		err503 := svc.newOpenAIWSCapacityShedFailoverError(acc, nil, bodyNoStatus, "Our servers are currently overloaded. Please try again later.")
		require.Equal(t, http.StatusServiceUnavailable, err503.StatusCode)
		require.Equal(t, http.StatusServiceUnavailable, err503.ClientStatusCode)
	})

	t.Run("newOpenAIResponsesToolsUnsupportedFailoverError sets LocalSkipWithoutUpstream", func(t *testing.T) {
		err := newOpenAIResponsesToolsUnsupportedFailoverError("gpt-6.1-sol")
		require.True(t, err.LocalSkipWithoutUpstream)
		require.Equal(t, OpenAIResponsesToolsUnsupportedReason, err.Reason)
	})
}

type liveMultiAccountRepo struct {
	AccountRepository
	accounts []Account
}

func (r liveMultiAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	for _, acc := range r.accounts {
		if acc.ID == id {
			c := acc
			return &c, nil
		}
	}
	return nil, errors.New("account not found")
}

func (r liveMultiAccountRepo) ListSchedulableByGroupID(_ context.Context, _ int64) ([]Account, error) {
	return append([]Account(nil), r.accounts...), nil
}

func (r liveMultiAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, _ int64, platform string) ([]Account, error) {
	out := make([]Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if acc.Platform == platform {
			out = append(out, acc)
		}
	}
	return out, nil
}

func (r liveMultiAccountRepo) ListSchedulableByPlatform(_ context.Context, platform string) ([]Account, error) {
	return r.ListSchedulableByGroupIDAndPlatform(context.Background(), 0, platform)
}

func (r liveMultiAccountRepo) ListSchedulableUngroupedByPlatform(context.Context, string) ([]Account, error) {
	return nil, nil
}

type liveTransferFailingCache struct {
	liveCreateTestConcurrencyCache
	migrateErr error
}

func (c *liveTransferFailingCache) AcquireLiveLeaseTransferring(context.Context, LiveLeaseTransferRequest) (bool, error) {
	return true, nil
}

func (c *liveTransferFailingCache) AbortLiveLeaseTransfer(context.Context, LiveLeaseTransferRequest) error {
	return nil
}

func (c *liveTransferFailingCache) MigrateLiveLeaseAccount(context.Context, LiveLeaseTransferRequest) (bool, error) {
	return false, c.migrateErr
}

func (c *liveTransferFailingCache) ReleaseLiveLeaseAccount(context.Context, int64, string) error {
	return nil
}

type liveScriptedUpstream struct {
	do func(*http.Request, int64) (*http.Response, error)
}

func (u *liveScriptedUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	return u.do(req, accountID)
}

func (u *liveScriptedUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func TestCreateLiveCall_PreservesLastUpstreamErrorAcrossMigrationAndSlotFailures(t *testing.T) {
	group := &Group{
		ID: 44, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true,
		SubscriptionType: SubscriptionTypeStandard, AllowLive: true,
	}
	key := liveTestAPIKey(group)
	accounts := []Account{
		{
			ID: 71, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
			Schedulable: true, Concurrency: 2, Priority: 1, GroupIDs: []int64{group.ID},
			Credentials: map[string]any{"access_token": "test-access-token-1", "chatgpt_account_id": "acct_71"},
		},
		{
			ID: 72, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Status: StatusActive,
			Schedulable: true, Concurrency: 2, Priority: 2, GroupIDs: []int64{group.ID},
			Credentials: map[string]any{"access_token": "test-access-token-2", "chatgpt_account_id": "acct_72"},
		},
	}

	for _, tc := range []struct {
		name       string
		migrateErr error
	}{
		{name: "migration_concurrency_full", migrateErr: ErrLiveConcurrencyFull},
		{name: "migration_redis_unavailable", migrateErr: errors.New("redis down")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := &liveCreateTestCache{closeOnSave: true}
			concCache := &liveTransferFailingCache{migrateErr: tc.migrateErr}
			upstream := &liveScriptedUpstream{
				do: func(_ *http.Request, accountID int64) (*http.Response, error) {
					require.Equal(t, int64(71), accountID)
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Content-Type": []string{"application/json"}, "Retry-After": []string{"14"}},
						Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"live-first-account-429"}}`)),
					}, nil
				},
			}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			cfg.Gateway.Scheduling.LoadBatchEnabled = false
			svc := &OpenAIGatewayService{
				cfg: cfg, accountRepo: liveMultiAccountRepo{accounts: accounts},
				cache: cache, concurrencyService: NewConcurrencyService(concCache), httpUpstream: upstream,
				liveAttestation: liveAttestationStub{header: "attestation"}, liveAttestationCipher: liveTestCipher{},
			}

			created, err := svc.CreateLiveCall(context.Background(), &LiveCallRequest{
				SDP: "v=0\r\n", Session: json.RawMessage(`{"model":"gpt-live-test"}`),
			}, LiveCallIdentity{
				APIKey: key, APIKeyID: key.ID, UserID: key.UserID,
				GroupID: key.GroupID, RouteGroupIDs: key.RouteGroupIDs,
			}, 2)

			require.Nil(t, created)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, http.StatusTooManyRequests, failoverErr.StatusCode)
			require.Equal(t, "14", failoverErr.ResponseHeaders.Get("Retry-After"))
			require.Contains(t, string(failoverErr.ResponseBody), "live-first-account-429")
		})
	}
}

func TestAntigravityTokenFailure_SetsLocalSkipWithoutUpstream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &AntigravityGatewayService{
		tokenProvider:  &AntigravityTokenProvider{},
		settingService: &SettingService{cfg: &config.Config{}},
	}
	account := &Account{
		ID:          901,
		Name:        "ag-missing-token",
		Platform:    PlatformAntigravity,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{},
	}

	t.Run("claude forward", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		body := []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)
		_, err := svc.Forward(context.Background(), c, account, body, false)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
		require.True(t, failoverErr.LocalSkipWithoutUpstream)
	})

	t.Run("gemini forward", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil)

		body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		_, err := svc.ForwardGemini(context.Background(), c, account, "gemini-2.5-pro", "generateContent", false, body, false)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
		require.True(t, failoverErr.LocalSkipWithoutUpstream)
	})

	t.Run("compat prepare", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		_, err := svc.prepareAntigravityCompatCall(context.Background(), c, account, antigravityCompatRequest{
			originalModel: "claude-sonnet-4-5",
			claudeBody:    []byte(`{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`),
		})
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
		require.True(t, failoverErr.LocalSkipWithoutUpstream)
	})
}

func TestContextShouldRedactUpstreamErrors_ForceOverrideTrumpsPermissiveGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	permissiveGroup := &Group{ID: 77, Platform: PlatformAnthropic, RedactUpstreamErrors: false}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, permissiveGroup))

	require.False(t, ContextShouldRedactUpstreamErrors(c))

	c.Request = c.Request.WithContext(WithForceRedactUpstreamErrors(c.Request.Context()))
	require.True(t, ContextShouldRedactUpstreamErrors(c))
	redact, bound := ContextGroupRedactUpstreamErrors(c.Request.Context())
	require.True(t, bound)
	require.True(t, redact)

	// Gin-key override also enforces redaction even if Request context has permissive group.
	c.Request = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, permissiveGroup))
	require.False(t, ContextShouldRedactUpstreamErrors(c))
	c.Set(ForceRedactUpstreamErrorsGinKey, true)
	require.True(t, ContextShouldRedactUpstreamErrors(c))
}

func TestHandleRetryExhaustedError_ForwardsFinalRetryAfterHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &GatewayService{cfg: &config.Config{}}
	account := &Account{ID: 88, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}

	t.Run("forwards valid numeric Retry-After", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Retry-After": []string{"42"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"slow down"}}`)),
		}

		_, err := svc.handleRetryExhaustedError(context.Background(), resp, c, account)
		require.Error(t, err)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Equal(t, "42", rec.Header().Get("Retry-After"))
	})

	t.Run("drops unsafe Retry-After header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Retry-After": []string{"999999999"}},
			Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"slow down"}}`)),
		}

		_, err := svc.handleRetryExhaustedError(context.Background(), resp, c, account)
		require.Error(t, err)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Empty(t, rec.Header().Get("Retry-After"))
	})
}

type stubGrokWSDialer struct {
	status  int
	headers http.Header
	err     error
}

func (d stubGrokWSDialer) Dial(context.Context, string, http.Header, string) (openAIWSClientConn, int, http.Header, error) {
	return nil, d.status, d.headers, d.err
}

func TestOpenGrokRealtime_PreservesHandshakeHeadersOnDialError(t *testing.T) {
	svc := &OpenAIGatewayService{
		cfg: &config.Config{},
		openaiWSPassthroughDialer: stubGrokWSDialer{
			status:  http.StatusTooManyRequests,
			headers: http.Header{"Retry-After": []string{"120"}},
			err:     errors.New("websocket handshake rejected"),
		},
	}
	account := &Account{
		ID:          77,
		Platform:    PlatformGrok,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"base_url": "https://api.x.ai/v1"},
	}

	_, err := svc.OpenGrokRealtime(context.Background(), account, "test-token", "grok-voice-latest")
	var dialErr *GrokRealtimeDialError
	require.ErrorAs(t, err, &dialErr)
	require.Equal(t, http.StatusTooManyRequests, dialErr.StatusCode)
	require.Equal(t, "120", dialErr.Headers.Get("Retry-After"))
}

func TestAntigravityCompatTransportError_Classifies401SwitchAsCredentialRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &AntigravityGatewayService{}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	switchErr := &AntigravityAccountSwitchError{
		OriginalAccountID: 42,
		StatusCode:        http.StatusUnauthorized,
		ResponseBody:      []byte(`{"error":{"message":"invalid token"}}`),
	}

	err := svc.handleAntigravityCompatTransportError(context.Background(), c, switchErr)
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusUnauthorized, failoverErr.StatusCode)
	require.Equal(t, GatewayFailureStageAccountAuth, failoverErr.Stage)
	require.Equal(t, GatewayFailureScopeAccount, failoverErr.Scope)
	require.Equal(t, AntigravityCredentialRejectedReason, failoverErr.Reason)
	require.Equal(t, NextAccountRetry, failoverErr.NextAccountAction)
	require.Equal(t, http.StatusBadGateway, failoverErr.ClientStatusCode)
	require.Equal(t, AntigravityCredentialRejectedClientMessage, failoverErr.ClientMessage)
}

func TestDoGrokNativeResponsesJSON_InvalidBaseURLIsLocalSkipFailover(t *testing.T) {
	svc := &GatewayService{cfg: &config.Config{}, httpUpstream: &liveScriptedUpstream{}}
	account := &Account{
		ID:       99,
		Platform: PlatformGrok,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-grok-key",
			"base_url": "http://127.0.0.1/invalid-private-target",
		},
	}

	_, err := svc.DoGrokNativeResponsesJSON(context.Background(), account, []byte(`{"model":"grok-4"}`))
	var failoverErr *UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.Equal(t, GatewayFailureReason("grok_search_base_url"), failoverErr.Reason)
	require.True(t, failoverErr.LocalSkipWithoutUpstream)
}
