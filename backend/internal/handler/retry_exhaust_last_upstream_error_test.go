//go:build unit

package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/testutil"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// Unit-test shims preserving the legacy zero-failover signatures used by
// existing //go:build unit slot tests without leaving unused helpers in
// production files when golangci-lint runs without -tags=unit.
func (h *OpenAIGatewayHandler) openAISlotLoopAction(
	c *gin.Context,
	slotResult openAISlotAcquireResult,
	accountID int64,
	groupID *int64,
	sessionHash string,
	failedAccountIDs map[int64]struct{},
	profitVetoCount *int,
	streamStarted bool,
	reqLog *zap.Logger,
	busySeen *bool,
) openAISlotLoopAction {
	return h.openAISlotLoopActionWithFailover(c, slotResult, accountID, groupID, sessionHash, failedAccountIDs, profitVetoCount, streamStarted, reqLog, busySeen, nil, nil)
}

func (h *OpenAIGatewayHandler) acquireResponsesAccountSlot(
	c *gin.Context,
	groupID *int64,
	sessionHash string,
	selection *service.AccountSelectionResult,
	reqStream bool,
	streamStarted *bool,
	reqLog *zap.Logger,
) (func(), openAISlotAcquireResult) {
	return h.acquireOpenAIAccountSlotWithFailover(c, groupID, sessionHash, selection, reqStream, streamStarted, reqLog, nil, nil, nil)
}

type scriptedRetryExhaustUpstream struct {
	mu      sync.Mutex
	calls   []int64
	handler func(callIdx int, req *http.Request, accountID int64) (*http.Response, error)
}

func (u *scriptedRetryExhaustUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	idx := len(u.calls)
	u.calls = append(u.calls, accountID)
	fn := u.handler
	u.mu.Unlock()
	return fn(idx, req, accountID)
}

func (u *scriptedRetryExhaustUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func (u *scriptedRetryExhaustUpstream) callIDs() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]int64, len(u.calls))
	copy(out, u.calls)
	return out
}

func TestRecordLastFailoverErr_PreservesRealUpstreamOverLocalSkips(t *testing.T) {
	real429 := &service.UpstreamFailoverError{
		StatusCode:   http.StatusTooManyRequests,
		ResponseBody: []byte(`{"error":{"message":"account-1 rate limited"}}`),
	}
	real500 := &service.UpstreamFailoverError{
		StatusCode:   http.StatusInternalServerError,
		ResponseBody: []byte(`{"error":{"message":"account-2 internal error"}}`),
	}
	localPreCheckSkip := &service.UpstreamFailoverError{
		StatusCode:               http.StatusServiceUnavailable,
		LocalSkipWithoutUpstream: true,
	}
	localZeroStatusCred := &service.UpstreamFailoverError{
		StatusCode: 0,
		Stage:      service.GatewayFailureStageAccountAuth,
		Scope:      service.GatewayFailureScopeAccount,
		Reason:     service.GrokCredentialReasonRevoked,
	}

	t.Run("local pre-check skip does not clobber earlier real upstream error", func(t *testing.T) {
		var last *service.UpstreamFailoverError
		recordLastFailoverErr(&last, real429)
		recordLastFailoverErr(&last, localPreCheckSkip)
		require.Same(t, real429, last)
	})

	t.Run("zero-status local credential failure does not clobber earlier real upstream error", func(t *testing.T) {
		var last *service.UpstreamFailoverError
		recordLastFailoverErr(&last, real429)
		recordLastFailoverErr(&last, localZeroStatusCred)
		require.Same(t, real429, last)
	})

	t.Run("later real upstream error replaces earlier real upstream error", func(t *testing.T) {
		var last *service.UpstreamFailoverError
		recordLastFailoverErr(&last, real429)
		recordLastFailoverErr(&last, real500)
		require.Same(t, real500, last)
	})

	t.Run("real upstream error replaces earlier local skip", func(t *testing.T) {
		var last *service.UpstreamFailoverError
		recordLastFailoverErr(&last, localPreCheckSkip)
		require.Same(t, localPreCheckSkip, last)
		recordLastFailoverErr(&last, real429)
		require.Same(t, real429, last)
	})

	t.Run("FailoverState preserves real upstream over subsequent local skip", func(t *testing.T) {
		state := NewFailoverState(3, false)
		action := state.HandleFailoverError(context.Background(), &mockTempUnscheduler{}, 10, service.PlatformAntigravity, 0, real429)
		require.Equal(t, FailoverContinue, action)
		require.Same(t, real429, state.LastFailoverErr)

		action = state.HandleFailoverError(context.Background(), &mockTempUnscheduler{}, 11, service.PlatformAntigravity, 0, localPreCheckSkip)
		require.Equal(t, FailoverContinue, action)
		require.Same(t, real429, state.LastFailoverErr)

		action = state.HandleFailoverError(context.Background(), &mockTempUnscheduler{}, 12, service.PlatformAntigravity, 0, real500)
		require.Equal(t, FailoverContinue, action)
		require.Same(t, real500, state.LastFailoverErr)
	})
}

func TestOpenAISlotLoopActionWithFailover_ReturnsLastUpstreamOnExhaustion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	last429 := &service.UpstreamFailoverError{
		StatusCode:   http.StatusTooManyRequests,
		ResponseBody: []byte(`{"error":{"type":"rate_limit_error","message":"upstream 429 before veto"}}`),
	}
	last500 := &service.UpstreamFailoverError{
		StatusCode:   http.StatusInternalServerError,
		ResponseBody: []byte(`{"error":{"type":"server_error","message":"upstream 500 before busy"}}`),
	}

	t.Run("profit veto exhausted after upstream 429 returns 429 instead of 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		failed := map[int64]struct{}{}
		vetoCount := maxProfitVetoAttempts - 1
		busySeen := false
		action := (&OpenAIGatewayHandler{}).openAISlotLoopActionWithFailover(
			c, openAISlotAcquireProfitVetoed, 101, nil, "", failed, &vetoCount, false, zap.NewNop(), &busySeen, last429, nil,
		)
		require.Equal(t, openAISlotLoopStop, action)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Contains(t, rec.Body.String(), "upstream 429 before veto")
	})

	t.Run("profit veto exhausted after upstream 429 invokes Anthropic callback", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		h := &OpenAIGatewayHandler{}
		failed := map[int64]struct{}{}
		vetoCount := maxProfitVetoAttempts - 1
		busySeen := false
		action := h.openAISlotLoopActionWithFailover(
			c, openAISlotAcquireProfitVetoed, 101, nil, "", failed, &vetoCount, false, zap.NewNop(), &busySeen, last429,
			func(err *service.UpstreamFailoverError) { h.handleAnthropicFailoverExhausted(c, err, false) },
		)
		require.Equal(t, openAISlotLoopStop, action)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Equal(t, "error", gjson.Get(rec.Body.String(), "type").String())
		require.Contains(t, rec.Body.String(), "upstream 429 before veto")
	})

	t.Run("profit veto exhausted without upstream error keeps local 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		failed := map[int64]struct{}{}
		vetoCount := maxProfitVetoAttempts - 1
		busySeen := false
		action := (&OpenAIGatewayHandler{}).openAISlotLoopActionWithFailover(
			c, openAISlotAcquireProfitVetoed, 101, nil, "", failed, &vetoCount, false, zap.NewNop(), &busySeen, nil, nil,
		)
		require.Equal(t, openAISlotLoopStop, action)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Contains(t, rec.Body.String(), profitVetoExhaustedMessage)
	})

	t.Run("duplicate busy account after upstream 500 returns 500 instead of 429", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		failed := map[int64]struct{}{202: {}}
		vetoCount := 0
		busySeen := false
		action := (&OpenAIGatewayHandler{}).openAISlotLoopActionWithFailover(
			c, openAISlotAcquireBusy, 202, nil, "", failed, &vetoCount, false, zap.NewNop(), &busySeen, last500, nil,
		)
		require.Equal(t, openAISlotLoopStop, action)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.Contains(t, rec.Body.String(), "upstream 500 before busy")
	})

	t.Run("duplicate busy account without upstream error keeps local 429", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		failed := map[int64]struct{}{202: {}}
		vetoCount := 0
		busySeen := false
		action := (&OpenAIGatewayHandler{}).openAISlotLoopActionWithFailover(
			c, openAISlotAcquireBusy, 202, nil, "", failed, &vetoCount, false, zap.NewNop(), &busySeen, nil, nil,
		)
		require.Equal(t, openAISlotLoopStop, action)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
	})
}

func TestAcquireOpenAIAccountSlotWithFailover_ReturnsLastUpstreamOnSlotFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	last429 := &service.UpstreamFailoverError{
		StatusCode:   http.StatusTooManyRequests,
		ResponseBody: []byte(`{"error":{"type":"rate_limit_error","message":"upstream 429 before slot fail"}}`),
	}
	slotErrCache := &concurrencyCacheMock{
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) {
			return false, errors.New("redis unavailable")
		},
	}
	h := &OpenAIGatewayHandler{
		concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(slotErrCache), SSEPingFormatComment, 0),
	}

	t.Run("nil selection after upstream 429 returns 429 instead of 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		started := false
		_, res := h.acquireOpenAIAccountSlotWithFailover(c, nil, "", nil, false, &started, zap.NewNop(), nil, last429, nil)
		require.Equal(t, openAISlotAcquireFailed, res)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Contains(t, rec.Body.String(), "upstream 429 before slot fail")
	})

	t.Run("nil selection without upstream error keeps local 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		started := false
		_, res := h.acquireOpenAIAccountSlotWithFailover(c, nil, "", nil, false, &started, zap.NewNop(), nil, nil, nil)
		require.Equal(t, openAISlotAcquireFailed, res)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	})

	t.Run("nil WaitPlan after upstream 429 returns 429 instead of 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		started := false
		sel := &service.AccountSelectionResult{Account: &service.Account{ID: 77, Concurrency: 1}, Acquired: false, WaitPlan: nil}
		_, res := h.acquireOpenAIAccountSlotWithFailover(c, nil, "", sel, false, &started, zap.NewNop(), nil, last429, nil)
		require.Equal(t, openAISlotAcquireFailed, res)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Contains(t, rec.Body.String(), "upstream 429 before slot fail")
	})

	t.Run("non-cancel slot error after upstream 429 returns 429", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		started := false
		sel := &service.AccountSelectionResult{
			Account:  &service.Account{ID: 77, Concurrency: 1},
			Acquired: false,
			WaitPlan: &service.AccountWaitPlan{MaxConcurrency: 1, Timeout: time.Second},
		}
		_, res := h.acquireOpenAIAccountSlotWithFailover(c, nil, "", sel, false, &started, zap.NewNop(), nil, last429, nil)
		require.Equal(t, openAISlotAcquireFailed, res)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		require.Contains(t, rec.Body.String(), "upstream 429 before slot fail")
	})

	t.Run("client disconnect during slot error does not emit upstream error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
		cancelCache := &concurrencyCacheMock{
			acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) {
				return false, context.Canceled
			},
		}
		cancelHandler := &OpenAIGatewayHandler{
			concurrencyHelper: NewConcurrencyHelper(service.NewConcurrencyService(cancelCache), SSEPingFormatComment, 0),
		}
		started := false
		sel := &service.AccountSelectionResult{
			Account:  &service.Account{ID: 77, Concurrency: 1},
			Acquired: false,
			WaitPlan: &service.AccountWaitPlan{MaxConcurrency: 1, Timeout: time.Second},
		}
		_, res := cancelHandler.acquireOpenAIAccountSlotWithFailover(c, nil, "", sel, false, &started, zap.NewNop(), nil, last429, nil)
		require.Equal(t, openAISlotAcquireFailed, res)
		require.NotContains(t, rec.Body.String(), "upstream 429 before slot fail")
	})
}

func TestAllFailoverExhaustedHandlers_NeverSynthesize503ForNon503Upstream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	handlers := []struct {
		name string
		run  func(*gin.Context, *service.UpstreamFailoverError)
	}{
		{
			name: "openai_responses",
			run: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, err, false)
			},
		},
		{
			name: "openai_anthropic_compat",
			run: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&OpenAIGatewayHandler{}).handleAnthropicFailoverExhausted(c, err, false)
			},
		},
		{
			name: "gateway_messages",
			run: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleFailoverExhausted(c, err, service.PlatformAnthropic, false)
			},
		},
		{
			name: "gateway_chat_completions",
			run: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleCCFailoverExhausted(c, err, false)
			},
		},
		{
			name: "gateway_responses",
			run: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleResponsesFailoverExhausted(c, err, false)
			},
		},
		{
			name: "gemini_v1beta",
			run: func(c *gin.Context, err *service.UpstreamFailoverError) {
				(&GatewayHandler{}).handleGeminiFailoverExhausted(c, err)
			},
		},
	}

	cases := []struct {
		name           string
		err            *service.UpstreamFailoverError
		wantStatus     int
		wantContains   string
		wantNotContain string
	}{
		{
			name: "upstream_429_preserved",
			err: &service.UpstreamFailoverError{
				StatusCode:   http.StatusTooManyRequests,
				ResponseBody: []byte(`{"error":{"type":"rate_limit_error","message":"upstream quota rate limit"}}`),
			},
			wantStatus:   http.StatusTooManyRequests,
			wantContains: "upstream quota rate limit",
		},
		{
			name: "upstream_500_preserved",
			err: &service.UpstreamFailoverError{
				StatusCode:   http.StatusInternalServerError,
				ResponseBody: []byte(`{"error":{"type":"api_error","message":"upstream 500 crash"}}`),
			},
			wantStatus:   http.StatusInternalServerError,
			wantContains: "upstream 500 crash",
		},
		{
			name: "upstream_502_preserved",
			err: &service.UpstreamFailoverError{
				StatusCode:   http.StatusBadGateway,
				ResponseBody: []byte(`{"error":{"message":"upstream bad gateway"}}`),
			},
			wantStatus:   http.StatusBadGateway,
			wantContains: "upstream bad gateway",
		},
		{
			name: "upstream_504_preserved",
			err: &service.UpstreamFailoverError{
				StatusCode:   http.StatusGatewayTimeout,
				ResponseBody: []byte(`{"error":{"message":"upstream gateway timeout"}}`),
			},
			wantStatus:   http.StatusGatewayTimeout,
			wantContains: "upstream gateway timeout",
		},
		{
			name: "upstream_529_preserved",
			err: &service.UpstreamFailoverError{
				StatusCode:   529,
				ResponseBody: []byte(`{"error":{"type":"overloaded_error","message":"upstream 529 overloaded"}}`),
			},
			wantStatus:   529,
			wantContains: "upstream 529 overloaded",
		},
		{
			name: "upstream_400_preserved",
			err: &service.UpstreamFailoverError{
				StatusCode:   http.StatusBadRequest,
				ResponseBody: []byte(`{"error":{"type":"invalid_request_error","message":"upstream invalid param"}}`),
			},
			wantStatus:   http.StatusBadRequest,
			wantContains: "upstream invalid param",
		},
		{
			name: "genuine_upstream_503_preserved",
			err: &service.UpstreamFailoverError{
				StatusCode:   http.StatusServiceUnavailable,
				ResponseBody: []byte(`{"error":{"type":"overloaded_error","message":"genuine upstream 503"}}`),
			},
			wantStatus:   http.StatusServiceUnavailable,
			wantContains: "genuine upstream 503",
		},
		{
			name: "upstream_401_masks_to_502_not_503_or_401",
			err: &service.UpstreamFailoverError{
				StatusCode:   http.StatusUnauthorized,
				ResponseBody: []byte(`{"error":{"type":"authentication_error","message":"provider key rejected"}}`),
			},
			wantStatus:   http.StatusBadGateway,
			wantContains: "provider key rejected",
		},
		{
			name: "upstream_financial_error_masks_to_502",
			err: &service.UpstreamFailoverError{
				StatusCode:   http.StatusForbidden,
				ResponseBody: []byte(`{"error":{"code":"insufficient_quota","message":"You exceeded your current quota balance $0.00"}}`),
			},
			wantStatus:     http.StatusBadGateway,
			wantContains:   service.UpstreamUnavailableMessage,
			wantNotContain: "current quota",
		},
	}

	for _, h := range handlers {
		for _, tc := range cases {
			t.Run(h.name+"/"+tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/test", nil)
				h.run(c, tc.err)
				require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
				require.Contains(t, rec.Body.String(), tc.wantContains)
				if tc.wantNotContain != "" {
					require.NotContains(t, rec.Body.String(), tc.wantNotContain)
				}
			})
		}
	}

	t.Run("group_redact_upstream_errors_false_honored_by_wrapUpstreamClientError", func(t *testing.T) {
		body := []byte(`{"error":{"type":"new_api_error","message":"upstream detail (request id: Synthetic123)"}}`)

		recRedacted := httptest.NewRecorder()
		cRedacted, _ := gin.CreateTestContext(recRedacted)
		cRedacted.Set("api_key", &service.APIKey{Group: &service.Group{ID: 1, Platform: service.PlatformOpenAI, RedactUpstreamErrors: true}})
		(&GatewayHandler{}).handleFailoverExhausted(cRedacted, &service.UpstreamFailoverError{
			StatusCode:   http.StatusInternalServerError,
			ResponseBody: body,
		}, service.PlatformAnthropic, false)
		require.Equal(t, http.StatusInternalServerError, recRedacted.Code)
		require.NotContains(t, recRedacted.Body.String(), "Synthetic123")

		recUnredacted := httptest.NewRecorder()
		cUnredacted, _ := gin.CreateTestContext(recUnredacted)
		cUnredacted.Set("api_key", &service.APIKey{Group: &service.Group{ID: 2, Platform: service.PlatformAnthropic, RedactUpstreamErrors: false}})
		(&GatewayHandler{}).handleFailoverExhausted(cUnredacted, &service.UpstreamFailoverError{
			StatusCode:   http.StatusInternalServerError,
			ResponseBody: body,
		}, service.PlatformAnthropic, false)
		require.Equal(t, http.StatusInternalServerError, recUnredacted.Code)
		require.Contains(t, recUnredacted.Body.String(), "Synthetic123")
	})

	t.Run("ws_failover_exhausted_preserves_last_upstream_status_and_message", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		closeOpenAIWSFailoverExhausted(c, nil, &service.UpstreamFailoverError{
			StatusCode:   http.StatusTooManyRequests,
			ResponseBody: []byte(`{"error":{"type":"rate_limit_error","message":"ws upstream 429 detail"}}`),
		})
		streamErr, ok := service.GetOpsStreamError(c)
		require.True(t, ok)
		require.Equal(t, http.StatusTooManyRequests, streamErr.IntendedStatus)
		require.Contains(t, streamErr.Message, "ws upstream 429 detail")

		recCooling := httptest.NewRecorder()
		cCooling, _ := gin.CreateTestContext(recCooling)
		closeOpenAIWSFailoverExhausted(cCooling, nil, &service.UpstreamFailoverError{
			StatusCode:   http.StatusForbidden,
			Stage:        service.GatewayFailureStageAccountAuth,
			ResponseBody: []byte(`{"code":"FORBIDDEN","message":"当前分组内支持该模型的货源均在冷却中。请稍后重试"}`),
		})
		streamErr, ok = service.GetOpsStreamError(cCooling)
		require.True(t, ok)
		require.Equal(t, http.StatusBadGateway, streamErr.IntendedStatus)
		require.Contains(t, streamErr.Message, "货源均在冷却中")
	})
}

func newOpenAIRetryExhaustTestRouter(
	t *testing.T,
	accounts []service.Account,
	upstream service.HTTPUpstream,
	maxSwitches int,
) (*gin.Engine, *grokCredentialHandlerRepo) {
	router, baseRepo, _ := newOpenAIRetryExhaustTestRouterWithHandler(t, accounts, upstream, maxSwitches)
	return router, baseRepo
}

func newOpenAIRetryExhaustTestRouterWithHandler(
	t *testing.T,
	accounts []service.Account,
	upstream service.HTTPUpstream,
	maxSwitches int,
) (*gin.Engine, *grokCredentialHandlerRepo, *OpenAIGatewayHandler) {
	t.Helper()
	groupID := int64(7001)
	baseRepo := &grokCredentialHandlerRepo{accounts: accounts, missingOnGet: map[int64]bool{}}
	repo := &multiPlatformRetryExhaustRepo{grokCredentialHandlerRepo: baseRepo}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.MaxAccountSwitches = maxSwitches
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	gateway := service.NewOpenAIGatewayService(
		repo, nil, nil, nil, nil, nil, testutil.StubGatewayCache{}, cfg, nil, nil,
		service.NewBillingService(cfg, nil), nil, billingCache, upstream,
		&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
	)
	cache := &concurrencyCacheMock{
		acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
	}
	h := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(cache), billingCache, &service.APIKeyService{}, nil, nil, nil, nil, cfg)
	group := &service.Group{
		ID:                             groupID,
		Platform:                       service.PlatformOpenAI,
		Status:                         service.StatusActive,
		Hydrated:                       true,
		AllowImageGeneration:           true,
		AllowMessagesDispatch:          true,
		CrossProtocolConversionEnabled: true,
	}
	apiKey := &service.APIKey{
		ID:      7002,
		UserID:  7003,
		GroupID: &groupID,
		Status:  service.StatusActive,
		User:    &service.User{ID: 7003, Status: service.StatusActive, Concurrency: 10, Balance: 100},
		Group:   group,
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))
		c.Set(string(middleware.ContextKeyAPIKey), apiKey)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.UserID, Concurrency: 10})
		c.Next()
	})
	router.POST("/v1/responses", h.Responses)
	router.POST("/v1/messages", h.Messages)
	router.POST("/v1/chat/completions", h.ChatCompletions)
	router.POST("/v1/embeddings", h.Embeddings)
	router.POST("/v1/images/generations", h.Images)
	return router, baseRepo, h
}

func makeOpenAIAPIKeyTestAccount(id int64, name string, priority int) service.Account {
	return service.Account{
		ID:          id,
		Name:        name,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 2,
		Priority:    priority,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://api.openai.test",
		},
	}
}

func TestOpenAIEndpoints_RetryExhaustionReturnsLastUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("responses two accounts 429 then 500 returns last 500 not 503", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, accountID int64) (*http.Response, error) {
				if accountID == 101 {
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"first-account-429"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"server_error","message":"last-account-500"}}`)),
				}, nil
			},
		}
		router, _ := newOpenAIRetryExhaustTestRouter(t, []service.Account{
			makeOpenAIAPIKeyTestAccount(101, "acc-1", 1),
			makeOpenAIAPIKeyTestAccount(102, "acc-2", 2),
		}, upstream, 3)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(`{"model":"gpt-5","input":"hi","stream":false}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "last-account-500")
		require.NotContains(t, rec.Body.String(), "first-account-429")
		require.Equal(t, []int64{101, 102}, upstream.callIDs())
	})

	t.Run("responses same-account retry then no account returns last 400 capacity error not 503", func(t *testing.T) {
		var repoRef *grokCredentialHandlerRepo
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
				// Simulate account becoming unschedulable before same-account re-selection
				// while failedAccountIDs is still empty!
				repoRef.mu.Lock()
				for i := range repoRef.accounts {
					repoRef.accounts[i].Schedulable = false
				}
				repoRef.mu.Unlock()
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later."}}`)),
				}, nil
			},
		}
		router, repo := newOpenAIRetryExhaustTestRouter(t, []service.Account{
			makeOpenAIAPIKeyTestAccount(201, "acc-same-retry", 1),
		}, upstream, 3)
		repoRef = repo

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(`{"model":"gpt-5","input":"hi","stream":false}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "Our servers are currently overloaded")
	})

	t.Run("responses zero accounts without upstream attempt keeps 503", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
				t.Fatal("upstream must not be called when zero accounts exist")
				return nil, nil
			},
		}
		router, _ := newOpenAIRetryExhaustTestRouter(t, nil, upstream, 3)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(`{"model":"gpt-5","input":"hi","stream":false}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	})

	t.Run("chat completions returns last upstream 429 on exhaustion", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"cc-last-429"}}`)),
				}, nil
			},
		}
		router, _ := newOpenAIRetryExhaustTestRouter(t, []service.Account{
			makeOpenAIAPIKeyTestAccount(301, "acc-cc", 1),
		}, upstream, 2)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}],"stream":false}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "cc-last-429")
	})

	t.Run("messages anthropic-compat returns last upstream 529 on exhaustion", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: 529,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"overloaded_error","message":"anthropic-compat-529"}}`)),
				}, nil
			},
		}
		router, _ := newOpenAIRetryExhaustTestRouter(t, []service.Account{
			makeOpenAIAPIKeyTestAccount(401, "acc-msg", 1),
		}, upstream, 2)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewBufferString(`{"model":"gpt-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, 529, rec.Code, rec.Body.String())
		require.Equal(t, "error", gjson.Get(rec.Body.String(), "type").String())
		require.Contains(t, rec.Body.String(), "anthropic-compat-529")
	})

	t.Run("embeddings returns last upstream 429 on exhaustion", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"embed-last-429"}}`)),
				}, nil
			},
		}
		router, _ := newOpenAIRetryExhaustTestRouter(t, []service.Account{
			makeOpenAIAPIKeyTestAccount(501, "acc-emb", 1),
		}, upstream, 2)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewBufferString(`{"model":"text-embedding-3-small","input":"hello"}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "embed-last-429")
	})

	t.Run("images generations returns last upstream 500 on exhaustion", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"server_error","message":"image-last-500"}}`)),
				}, nil
			},
		}
		router, _ := newOpenAIRetryExhaustTestRouter(t, []service.Account{
			makeOpenAIAPIKeyTestAccount(601, "acc-img", 1),
		}, upstream, 2)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewBufferString(`{"model":"gpt-image-1","prompt":"a cat"}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "image-last-500")
	})
}

func TestGatewayWebSearch_RetryExhaustionReturnsLastUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newWebSearchRouter := func(accounts []service.Account, upstream service.HTTPUpstream) *gin.Engine {
		groupID := int64(8001)
		group := &service.Group{
			ID:       groupID,
			Platform: service.PlatformGrok,
			Status:   service.StatusActive,
			Hydrated: true,
		}
		repo := &grokCredentialHandlerRepo{accounts: accounts, missingOnGet: map[int64]bool{}}
		cfg := &config.Config{RunMode: config.RunModeSimple}
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
		t.Cleanup(billingCache.Stop)
		gwSvc := service.NewGatewayService(
			repo, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, testutil.StubGatewayCache{}, cfg,
			nil, nil, service.NewBillingService(cfg, nil), nil, billingCache, nil, upstream,
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		)
		concCache := &concurrencyCacheMock{
			acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
			acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
		}
		h := &GatewayHandler{
			gatewayService:      gwSvc,
			billingCacheService: billingCache,
			concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(concCache), SSEPingFormatClaude, 0),
			maxAccountSwitches:  3,
			cfg:                 cfg,
		}
		apiKey := &service.APIKey{
			ID:      8002,
			UserID:  8003,
			GroupID: &groupID,
			Status:  service.StatusActive,
			Group:   group,
			User:    &service.User{ID: 8003, Status: service.StatusActive, Concurrency: 10, Balance: 100},
		}
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))
			c.Set(string(middleware.ContextKeyAPIKey), apiKey)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.UserID, Concurrency: 10})
			c.Next()
		})
		router.POST("/v1/web_search", h.WebSearch)
		return router
	}

	t.Run("upstream 429 then no accounts returns 429 with upstream message instead of 503 or 502", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}, "Retry-After": []string{"12"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"grok-search-429-detail"}}`)),
				}, nil
			},
		}
		router := newWebSearchRouter([]service.Account{
			{
				ID: 8101, Name: "grok-search-1", Platform: service.PlatformGrok, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: 1,
				Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://api.x.test"},
			},
		}, upstream)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/web_search", bytes.NewBufferString(`{"query":"golang release"}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		require.Equal(t, "12", rec.Header().Get("Retry-After"))
		require.Contains(t, rec.Body.String(), "grok-search-429-detail")
	})

	t.Run("zero accounts on first hop keeps 503 scheduling_error", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
				t.Fatal("upstream must not be called when zero accounts exist")
				return nil, nil
			},
		}
		router := newWebSearchRouter(nil, upstream)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/web_search", bytes.NewBufferString(`{"query":"golang release"}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		require.Equal(t, "scheduling_error", gjson.Get(rec.Body.String(), "error.type").String())
	})
}

type multiPlatformRetryExhaustRepo struct {
	*grokCredentialHandlerRepo
}

func (r *multiPlatformRetryExhaustRepo) ListSchedulableByGroupIDAndPlatforms(_ context.Context, _ int64, platforms []string) ([]service.Account, error) {
	return r.listByPlatforms(platforms), nil
}

func (r *multiPlatformRetryExhaustRepo) ListSchedulableByPlatforms(_ context.Context, platforms []string) ([]service.Account, error) {
	return r.listByPlatforms(platforms), nil
}

func (r *multiPlatformRetryExhaustRepo) ListModelAvailabilityCandidates(_ context.Context, _ *int64, platforms []string, _ bool) ([]service.Account, error) {
	return r.listByPlatforms(platforms), nil
}

func (r *multiPlatformRetryExhaustRepo) listByPlatforms(platforms []string) []service.Account {
	r.mu.Lock()
	defer r.mu.Unlock()
	allowed := make(map[string]struct{}, len(platforms))
	for _, p := range platforms {
		allowed[p] = struct{}{}
	}
	out := make([]service.Account, 0, len(r.accounts))
	for _, acc := range r.accounts {
		if !acc.IsSchedulable() {
			continue
		}
		if _, ok := allowed[acc.Platform]; ok {
			out = append(out, acc)
		}
	}
	return out
}

func TestGatewayHandlerLoops_ReturnLastUpstreamErrorOnExhaustionAndSlotFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newAnthropicGatewayRouter := func(accounts []service.Account, upstream service.HTTPUpstream, acquireAccountFn func(context.Context, int64, int, string) (bool, error)) *gin.Engine {
		groupID := int64(8501)
		group := &service.Group{
			ID:                             groupID,
			Platform:                       service.PlatformAnthropic,
			Status:                         service.StatusActive,
			Hydrated:                       true,
			CrossProtocolConversionEnabled: true,
		}
		repo := &multiPlatformRetryExhaustRepo{
			grokCredentialHandlerRepo: &grokCredentialHandlerRepo{accounts: accounts, missingOnGet: map[int64]bool{}},
		}
		cfg := &config.Config{RunMode: config.RunModeSimple}
		cfg.Gateway.MaxAccountSwitches = 3
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
		t.Cleanup(billingCache.Stop)
		concCache := &concurrencyCacheMock{
			acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
			acquireAccountSlotFn: acquireAccountFn,
		}
		concSvc := service.NewConcurrencyService(concCache)
		rateLimitSvc := service.NewRateLimitService(repo, nil, cfg, nil, nil)
		gwSvc := service.NewGatewayService(
			repo, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, testutil.StubGatewayCache{}, cfg,
			nil, concSvc, service.NewBillingService(cfg, nil), rateLimitSvc, billingCache, nil, upstream,
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		)
		h := &GatewayHandler{
			gatewayService:      gwSvc,
			billingCacheService: billingCache,
			concurrencyHelper:   NewConcurrencyHelper(concSvc, SSEPingFormatClaude, 0),
			maxAccountSwitches:  3,
			cfg:                 cfg,
		}
		apiKey := &service.APIKey{
			ID:      8502,
			UserID:  8503,
			GroupID: &groupID,
			Status:  service.StatusActive,
			Group:   group,
			User:    &service.User{ID: 8503, Status: service.StatusActive, Concurrency: 10, Balance: 100},
		}
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))
			c.Set(string(middleware.ContextKeyAPIKey), apiKey)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.UserID, Concurrency: 10})
			c.Next()
		})
		router.POST("/v1/messages", h.Messages)
		router.POST("/v1/chat/completions", h.ChatCompletions)
		router.POST("/v1/responses", h.Responses)
		return router
	}

	makeAnthropicAccount := func(id int64, name string, priority int) service.Account {
		return service.Account{
			ID: id, Name: name, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: priority,
			Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://api.anthropic.test"},
		}
	}

	endpoints := []struct {
		name string
		path string
		body string
	}{
		{name: "messages", path: "/v1/messages", body: `{"model":"claude-sonnet-4-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`},
		{name: "chat_completions", path: "/v1/chat/completions", body: `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}],"stream":false}`},
		{name: "responses", path: "/v1/responses", body: `{"model":"claude-sonnet-4-5","input":"hi","stream":false}`},
	}

	for _, ep := range endpoints {
		t.Run(ep.name+"_upstream_429_then_slot_error_returns_429", func(t *testing.T) {
			upstream := &scriptedRetryExhaustUpstream{
				handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewBufferString(`{"type":"error","error":{"type":"rate_limit_error","message":"anthropic-429-before-slot-fail"}}`)),
					}, nil
				},
			}
			// Account 8601 gets a slot and fails with upstream 429.
			// Account 8602 triggers a non-cancel concurrency slot error -> must return Account 8601's 429, not local 500/503!
			acquireAccountFn := func(_ context.Context, accountID int64, _ int, _ string) (bool, error) {
				if accountID == 8602 {
					return false, errors.New("redis slot error on second account")
				}
				return true, nil
			}
			router := newAnthropicGatewayRouter([]service.Account{
				makeAnthropicAccount(8601, "anth-1", 1),
				makeAnthropicAccount(8602, "anth-2", 2),
			}, upstream, acquireAccountFn)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, ep.path, bytes.NewBufferString(ep.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "anthropic-429-before-slot-fail")
		})

		t.Run(ep.name+"_zero_accounts_keeps_503", func(t *testing.T) {
			upstream := &scriptedRetryExhaustUpstream{
				handler: func(_ int, _ *http.Request, _ int64) (*http.Response, error) {
					t.Fatal("upstream must not be called when zero accounts exist")
					return nil, nil
				},
			}
			router := newAnthropicGatewayRouter(nil, upstream, func(context.Context, int64, int, string) (bool, error) {
				return true, nil
			})

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, ep.path, bytes.NewBufferString(ep.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		})
	}
}

type captureWSCloseConn struct {
	service.GatewayClientWebSocket
	closeStatus coderws.StatusCode
	closeReason string
	closed      bool
}

func (w *captureWSCloseConn) Close(code coderws.StatusCode, reason string) error {
	w.closed = true
	w.closeStatus = code
	w.closeReason = reason
	return nil
}

func (w *captureWSCloseConn) CloseNow() error { return nil }

func TestReviewFixes_RecordLastFailoverErrAndBudgetMarking(t *testing.T) {
	t.Run("local skip current does not block replacement by subsequent credential failure", func(t *testing.T) {
		localSkip := &service.UpstreamFailoverError{
			StatusCode:               http.StatusServiceUnavailable,
			LocalSkipWithoutUpstream: true,
		}
		credFail := &service.UpstreamFailoverError{
			StatusCode: 0,
			Stage:      service.GatewayFailureStageAccountAuth,
			Scope:      service.GatewayFailureScopeAccount,
			Reason:     service.GrokCredentialReasonRevoked,
		}
		var last *service.UpstreamFailoverError
		recordLastFailoverErr(&last, localSkip)
		recordLastFailoverErr(&last, credFail)
		require.Same(t, credFail, last)
	})

	t.Run("FailoverState budget exhaustion marks retained LastFailoverErr instead of discarded local skip", func(t *testing.T) {
		real502 := &service.UpstreamFailoverError{
			StatusCode:   http.StatusBadGateway,
			ResponseBody: []byte(`{"error":{"message":"real-upstream-502"}}`),
		}
		localSkip := &service.UpstreamFailoverError{
			StatusCode:               http.StatusServiceUnavailable,
			LocalSkipWithoutUpstream: true,
		}
		state := NewFailoverState(3, false)
		state.budget.settings.maxAttempts = 2
		require.Equal(t, FailoverContinue, state.HandleFailoverError(context.Background(), &mockTempUnscheduler{}, 1, service.PlatformAntigravity, 0, real502))
		require.Equal(t, FailoverExhausted, state.HandleFailoverError(context.Background(), &mockTempUnscheduler{}, 2, service.PlatformAntigravity, 0, localSkip))
		require.Same(t, real502, state.LastFailoverErr)
		require.True(t, state.LastFailoverErr.BudgetExhausted)
		require.False(t, localSkip.BudgetExhausted)
	})
}

func TestReviewFixes_LocalCapabilitySkipsDoNotClobberEarlierUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("previous_response_id oauth skip after API-key upstream 429 returns 429", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, accountID int64) (*http.Response, error) {
				require.Equal(t, int64(201), accountID)
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}, "Retry-After": []string{"8"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"api-key-upstream-429"}}`)),
				}, nil
			},
		}
		oauthAcc := service.Account{
			ID: 202, Name: "oauth-acc", Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth,
			Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: 2,
			Credentials: map[string]any{"access_token": "test-oauth-token", "chatgpt_account_id": "acct_202"},
		}
		router, _, h := newOpenAIRetryExhaustTestRouterWithHandler(t, []service.Account{
			makeOpenAIAPIKeyTestAccount(201, "api-key-1", 1),
			oauthAcc,
		}, upstream, 3)
		require.NoError(t, h.gatewayService.BindOpenAIHTTPResponseOwner(context.Background(), 7001, "resp_prev_123", 7003, 7002))

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(`{"model":"gpt-5","previous_response_id":"resp_prev_123","input":"continue","stream":false}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		require.Equal(t, "8", rec.Header().Get("Retry-After"))
		require.Contains(t, rec.Body.String(), "api-key-upstream-429")
	})

	t.Run("responses tools unsupported local skip after Responses upstream 429 returns 429", func(t *testing.T) {
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, accountID int64) (*http.Response, error) {
				require.Equal(t, int64(301), accountID)
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"responses-acc-429"}}`)),
				}, nil
			},
		}
		responsesAcc := makeOpenAIAPIKeyTestAccount(301, "sol-responses", 1)
		responsesAcc.Credentials["model_mapping"] = map[string]any{"public-alias": "gpt-6.1-sol"}
		responsesAcc.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}

		ccOnlyAcc := makeOpenAIAPIKeyTestAccount(302, "sol-cc-only", 2)
		ccOnlyAcc.Credentials["model_mapping"] = map[string]any{"public-alias": "gpt-6.1-sol"}
		ccOnlyAcc.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)}

		router, _ := newOpenAIRetryExhaustTestRouter(t, []service.Account{responsesAcc, ccOnlyAcc}, upstream, 3)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(`{"model":"public-alias","input":"hi","stream":false,"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "responses-acc-429")
		require.NotContains(t, rec.Body.String(), "only supports Chat Completions")
	})
}

func TestReviewFixes_FailoverExhaustedParityCredentialMaskingAndRedaction(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("gateway and gemini handlers mask Antigravity and TypeSafe credential failures safely", func(t *testing.T) {
		agCredErr := &service.UpstreamFailoverError{
			StatusCode:        http.StatusUnauthorized,
			Stage:             service.GatewayFailureStageAccountAuth,
			Scope:             service.GatewayFailureScopeAccount,
			Reason:            service.AntigravityCredentialRejectedReason,
			NextAccountAction: service.NextAccountRetry,
			ClientStatusCode:  http.StatusBadGateway,
			ClientMessage:     service.AntigravityCredentialRejectedClientMessage,
			ResponseBody:      []byte(`{"error":{"message":"Invalid bearer token refresh_token=must-not-leak"}}`),
		}
		for _, tc := range []struct {
			name string
			run  func(*gin.Context)
		}{
			{
				name: "gateway_messages",
				run: func(c *gin.Context) {
					(&GatewayHandler{}).handleFailoverExhausted(c, agCredErr, service.PlatformAntigravity, false)
				},
			},
			{
				name: "gemini_v1beta",
				run: func(c *gin.Context) {
					(&GatewayHandler{}).handleGeminiFailoverExhausted(c, agCredErr)
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				tc.run(c)
				require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
				require.Contains(t, rec.Body.String(), service.AntigravityCredentialRejectedClientMessage)
				require.NotContains(t, strings.ToLower(rec.Body.String()), "bearer")
				require.NotContains(t, rec.Body.String(), "must-not-leak")
			})
		}

		tsCredErr := &service.UpstreamFailoverError{
			StatusCode:        http.StatusUnauthorized,
			Stage:             service.GatewayFailureStageAccountAuth,
			Scope:             service.GatewayFailureScopeAccount,
			Reason:            service.TypeSafeCredentialRejectedReason,
			NextAccountAction: service.NextAccountRetry,
			ResponseBody:      []byte(`{"error":{"message":"provider secret invalid-token-must-not-leak"}}`),
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		(&GatewayHandler{}).handleFailoverExhausted(c, tsCredErr, service.PlatformTypeSafe, false)
		require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "Upstream request failed")
		require.NotContains(t, rec.Body.String(), "invalid-token-must-not-leak")
	})

	t.Run("cooling plus capacity-shed preserves Retry-After 30 and upstream 429 across all handlers", func(t *testing.T) {
		bothErr := &service.UpstreamFailoverError{
			StatusCode:             http.StatusTooManyRequests,
			ResponseBody:           []byte(`{"error":{"code":"server_is_overloaded","message":"当前分组内支持该模型的货源均在冷却中。Our servers are currently overloaded. Please try again later."}}`),
			RetryableOnSameAccount: true,
			RequestScopedTransient: true,
			ClientStatusCode:       http.StatusTooManyRequests,
			ClientMessage:          "当前分组内支持该模型的货源均在冷却中。Our servers are currently overloaded. Please try again later.",
		}
		for _, tc := range []struct {
			name string
			run  func(*gin.Context)
		}{
			{"openai_responses", func(c *gin.Context) { (&OpenAIGatewayHandler{}).handleFailoverExhausted(c, bothErr, false) }},
			{"openai_anthropic", func(c *gin.Context) { (&OpenAIGatewayHandler{}).handleAnthropicFailoverExhausted(c, bothErr, false) }},
			{"gateway_messages", func(c *gin.Context) {
				(&GatewayHandler{}).handleFailoverExhausted(c, bothErr, service.PlatformAnthropic, false)
			}},
			{"gateway_cc", func(c *gin.Context) { (&GatewayHandler{}).handleCCFailoverExhausted(c, bothErr, false) }},
			{"gateway_responses", func(c *gin.Context) { (&GatewayHandler{}).handleResponsesFailoverExhausted(c, bothErr, false) }},
			{"gemini_v1beta", func(c *gin.Context) { (&GatewayHandler{}).handleGeminiFailoverExhausted(c, bothErr) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				tc.run(c)
				require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
				require.Equal(t, "30", rec.Header().Get("Retry-After"))
			})
		}
	})

	t.Run("compat CC, Responses, and WS close error writers honor group RedactUpstreamErrors", func(t *testing.T) {
		msgWithTrace := "upstream busy (request id: Synthetic999)"

		recCC := httptest.NewRecorder()
		cCC, _ := gin.CreateTestContext(recCC)
		cCC.Set("api_key", &service.APIKey{Group: &service.Group{ID: 1, RedactUpstreamErrors: true}})
		(&GatewayHandler{}).chatCompletionsErrorResponse(cCC, http.StatusTooManyRequests, "rate_limit_error", msgWithTrace)
		require.NotContains(t, recCC.Body.String(), "Synthetic999")

		recResp := httptest.NewRecorder()
		cResp, _ := gin.CreateTestContext(recResp)
		cResp.Set("api_key", &service.APIKey{Group: &service.Group{ID: 1, RedactUpstreamErrors: true}})
		(&GatewayHandler{}).responsesErrorResponse(cResp, http.StatusTooManyRequests, "rate_limit_error", msgWithTrace)
		require.NotContains(t, recResp.Body.String(), "Synthetic999")

		wsConn := &captureWSCloseConn{}
		recWS := httptest.NewRecorder()
		cWS, _ := gin.CreateTestContext(recWS)
		cWS.Set("api_key", &service.APIKey{Group: &service.Group{ID: 1, RedactUpstreamErrors: true}})
		closeOpenAIWSFailoverExhausted(cWS, wsConn, &service.UpstreamFailoverError{
			StatusCode:             http.StatusTooManyRequests,
			ResponseBody:           []byte(`{"error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded (request id: Synthetic999)"}}`),
			RequestScopedTransient: true,
			ClientStatusCode:       http.StatusTooManyRequests,
			ClientMessage:          "Our servers are currently overloaded (request id: Synthetic999)",
		})
		require.True(t, wsConn.closed)
		require.NotContains(t, wsConn.closeReason, "Synthetic999")
	})

	t.Run("Live writeLiveCreateError returns last upstream status and masks 401 to 502", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			err        *service.UpstreamFailoverError
			wantStatus int
			wantBody   string
			wantRetry  string
		}{
			{
				name: "upstream_429_preserved",
				err: &service.UpstreamFailoverError{
					StatusCode:      http.StatusTooManyRequests,
					ResponseHeaders: http.Header{"Retry-After": []string{"15"}},
					ResponseBody:    []byte(`{"error":{"type":"rate_limit_error","message":"live-rate-limited"}}`),
				},
				wantStatus: http.StatusTooManyRequests,
				wantBody:   "live-rate-limited",
				wantRetry:  "15",
			},
			{
				name: "upstream_500_preserved",
				err: &service.UpstreamFailoverError{
					StatusCode:   http.StatusInternalServerError,
					ResponseBody: []byte(`{"error":{"type":"server_error","message":"live-upstream-500"}}`),
				},
				wantStatus: http.StatusInternalServerError,
				wantBody:   "live-upstream-500",
			},
			{
				name: "upstream_401_masked_to_502",
				err: &service.UpstreamFailoverError{
					StatusCode:   http.StatusUnauthorized,
					ResponseBody: []byte(`{"error":{"type":"authentication_error","message":"Upstream request failed"}}`),
				},
				wantStatus: http.StatusBadGateway,
				wantBody:   "Upstream request failed",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				(&OpenAIGatewayHandler{}).writeLiveCreateError(c, tc.err)
				require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
				require.Contains(t, rec.Body.String(), tc.wantBody)
				if tc.wantRetry != "" {
					require.Equal(t, tc.wantRetry, rec.Header().Get("Retry-After"))
				}
			})
		}
	})
}

func TestReviewFixes_WebSearchAndSystemOneEndToEndRetryExhaustion(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("WebSearch trailing local token failure does not clobber earlier upstream 429", func(t *testing.T) {
		groupID := int64(8201)
		group := &service.Group{
			ID:       groupID,
			Platform: service.PlatformGrok,
			Status:   service.StatusActive,
			Hydrated: true,
		}
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, accountID int64) (*http.Response, error) {
				require.Equal(t, int64(8211), accountID)
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}, "Retry-After": []string{"9"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"grok-first-429"}}`)),
				}, nil
			},
		}
		accounts := []service.Account{
			{
				ID: 8211, Name: "grok-1", Platform: service.PlatformGrok, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: 1,
				Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://api.x.test"},
			},
			{
				ID: 8212, Name: "grok-missing-token", Platform: service.PlatformGrok, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true, Concurrency: 1, Priority: 2,
				Credentials: map[string]any{"base_url": "https://api.x.test"}, // triggers local grok_search_token failure
			},
		}
		repo := &multiPlatformRetryExhaustRepo{
			grokCredentialHandlerRepo: &grokCredentialHandlerRepo{accounts: accounts, missingOnGet: map[int64]bool{}},
		}
		cfg := &config.Config{RunMode: config.RunModeSimple}
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
		t.Cleanup(billingCache.Stop)
		gwSvc := service.NewGatewayService(
			repo, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, testutil.StubGatewayCache{}, cfg,
			nil, nil, service.NewBillingService(cfg, nil), nil, billingCache, nil, upstream,
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		)
		concCache := &concurrencyCacheMock{
			acquireUserSlotFn:    func(context.Context, int64, int, string) (bool, error) { return true, nil },
			acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
		}
		h := &GatewayHandler{
			gatewayService:      gwSvc,
			billingCacheService: billingCache,
			concurrencyHelper:   NewConcurrencyHelper(service.NewConcurrencyService(concCache), SSEPingFormatClaude, 0),
			maxAccountSwitches:  3,
			cfg:                 cfg,
		}
		apiKey := &service.APIKey{
			ID: 8202, UserID: 8203, GroupID: &groupID, Status: service.StatusActive, Group: group,
			User: &service.User{ID: 8203, Status: service.StatusActive, Concurrency: 10, Balance: 100},
		}
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))
			c.Set(string(middleware.ContextKeyAPIKey), apiKey)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.UserID, Concurrency: 10})
			c.Next()
		})
		router.POST("/v1/web_search", h.WebSearch)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/web_search", bytes.NewBufferString(`{"query":"golang"}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		require.Equal(t, "9", rec.Header().Get("Retry-After"))
		require.Contains(t, rec.Body.String(), "grok-first-429")
	})

	t.Run("SystemOne upstream 429 then second account slot error returns 429 not 503", func(t *testing.T) {
		groupID := int64(8301)
		group := &service.Group{
			ID:       groupID,
			Platform: service.PlatformTypeSafe,
			Status:   service.StatusActive,
			Hydrated: true,
		}
		upstream := &scriptedRetryExhaustUpstream{
			handler: func(_ int, _ *http.Request, accountID int64) (*http.Response, error) {
				require.Equal(t, int64(8311), accountID)
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}, "Retry-After": []string{"6"}},
					Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"systemone-429-detail"}}`)),
				}, nil
			},
		}
		accounts := []service.Account{
			{
				ID: 8311, Name: "ts-1", Platform: service.PlatformTypeSafe, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: 1,
				Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://api.typesafe.test"},
			},
			{
				ID: 8312, Name: "ts-2", Platform: service.PlatformTypeSafe, Type: service.AccountTypeAPIKey,
				Status: service.StatusActive, Schedulable: true, Concurrency: 2, Priority: 2,
				Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "https://api.typesafe.test"},
			},
		}
		repo := &multiPlatformRetryExhaustRepo{
			grokCredentialHandlerRepo: &grokCredentialHandlerRepo{accounts: accounts, missingOnGet: map[int64]bool{}},
		}
		cfg := &config.Config{RunMode: config.RunModeSimple, Gateway: config.GatewayConfig{MaxBodySize: 1 << 20, MaxAccountSwitches: 3}}
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
		t.Cleanup(billingCache.Stop)
		concCache := &concurrencyCacheMock{
			acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
			acquireAccountSlotFn: func(_ context.Context, accountID int64, _ int, _ string) (bool, error) {
				if accountID == 8312 {
					return false, errors.New("redis slot error on second typesafe account")
				}
				return true, nil
			},
		}
		concSvc := service.NewConcurrencyService(concCache)
		gwSvc := service.NewGatewayService(
			repo, &fakeGroupRepo{group: group}, nil, nil, nil, nil, nil, testutil.StubGatewayCache{}, cfg,
			nil, concSvc, service.NewBillingService(cfg, nil), nil, billingCache, nil, upstream,
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		)
		h := &GatewayHandler{
			gatewayService:      gwSvc,
			billingCacheService: billingCache,
			concurrencyHelper:   NewConcurrencyHelper(concSvc, SSEPingFormatClaude, 0),
			maxAccountSwitches:  3,
			cfg:                 cfg,
		}
		apiKey := &service.APIKey{
			ID: 8302, UserID: 8303, GroupID: &groupID, Status: service.StatusActive, Group: group,
			User: &service.User{ID: 8303, Status: service.StatusActive, Concurrency: 10, Balance: 100},
		}
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))
			c.Set(string(middleware.ContextKeyAPIKey), apiKey)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.UserID, Concurrency: 10})
			c.Next()
		})
		router.POST("/v1/systemone", h.SystemOne)

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/systemone", bytes.NewBufferString(validSystemOneHandlerBody))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		require.Equal(t, "6", rec.Header().Get("Retry-After"))
		require.Contains(t, rec.Body.String(), "systemone-429-detail")
	})
}

func TestReviewFixes_BudgetExhaustedPreservesEarlierUpstreamErrorOverLocalSkip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ConfigureRetryGuard(&config.Config{
		Gateway: config.GatewayConfig{
			RetryGuard: config.GatewayRetryGuardConfig{MaxAttempts: 1},
		},
	})
	t.Cleanup(func() { ConfigureRetryGuard(nil) })

	for _, ep := range []struct {
		name string
		path string
		body string
	}{
		{
			name: "responses",
			path: "/v1/responses",
			body: `{"model":"public-alias","input":"hi","stream":false,"tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`,
		},
		{
			name: "messages",
			path: "/v1/messages",
			body: `{"model":"public-alias","max_tokens":16,"messages":[{"role":"user","content":"hi"}],"tools":[{"name":"lookup","input_schema":{"type":"object"}}]}`,
		},
		{
			name: "chat_completions",
			path: "/v1/chat/completions",
			body: `{"model":"public-alias","messages":[{"role":"user","content":"hi"}],"stream":false,"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]}`,
		},
	} {
		t.Run(ep.name, func(t *testing.T) {
			upstream := &scriptedRetryExhaustUpstream{
				handler: func(_ int, _ *http.Request, accountID int64) (*http.Response, error) {
					require.Equal(t, int64(401), accountID)
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Content-Type": []string{"application/json"}, "Retry-After": []string{"11"}},
						Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"type":"rate_limit_error","message":"budget-first-429"}}`)),
					}, nil
				},
			}
			responsesAcc := makeOpenAIAPIKeyTestAccount(401, "sol-resp", 1)
			responsesAcc.Credentials["model_mapping"] = map[string]any{"public-alias": "gpt-6.1-sol"}
			responsesAcc.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceResponses)}

			ccOnlyAcc := makeOpenAIAPIKeyTestAccount(402, "sol-cc", 2)
			ccOnlyAcc.Credentials["model_mapping"] = map[string]any{"public-alias": "gpt-6.1-sol"}
			ccOnlyAcc.Extra = map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)}

			router, _ := newOpenAIRetryExhaustTestRouter(t, []service.Account{responsesAcc, ccOnlyAcc}, upstream, 3)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, ep.path, bytes.NewBufferString(ep.body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
			require.Equal(t, "11", rec.Header().Get("Retry-After"))
			require.Contains(t, rec.Body.String(), "budget-first-429")
			require.NotContains(t, rec.Body.String(), "only supports Chat Completions")
		})
	}
}

func TestReviewFixes_LocalNonZeroSkipPreservesEarlierUpstreamError(t *testing.T) {
	t.Run("preserves earlier 429 over antigravity local token 502 skip", func(t *testing.T) {
		var last *service.UpstreamFailoverError
		first := &service.UpstreamFailoverError{
			StatusCode:   http.StatusTooManyRequests,
			ResponseBody: []byte(`{"error":{"type":"rate_limit_error","message":"account-a-429"}}`),
		}
		localTokenFail := &service.UpstreamFailoverError{
			StatusCode:               http.StatusBadGateway,
			ResponseBody:             []byte(`{"error":{"type":"authentication_error","message":"Failed to get upstream access token"}}`),
			LocalSkipWithoutUpstream: true,
		}
		recordLastFailoverErr(&last, first)
		recordLastFailoverErr(&last, localTokenFail)

		require.Same(t, first, last)
	})

	t.Run("records initial local token 502 when no prior upstream error exists", func(t *testing.T) {
		var last *service.UpstreamFailoverError
		localTokenFail := &service.UpstreamFailoverError{
			StatusCode:               http.StatusBadGateway,
			ResponseBody:             []byte(`{"error":{"type":"authentication_error","message":"Failed to get upstream access token"}}`),
			LocalSkipWithoutUpstream: true,
		}
		recordLastFailoverErr(&last, localTokenFail)

		require.Same(t, localTokenFail, last)
	})

	t.Run("replaces earlier 429 with real upstream 502", func(t *testing.T) {
		var last *service.UpstreamFailoverError
		first := &service.UpstreamFailoverError{
			StatusCode:   http.StatusTooManyRequests,
			ResponseBody: []byte(`{"error":{"type":"rate_limit_error","message":"account-a-429"}}`),
		}
		realUpstream502 := &service.UpstreamFailoverError{
			StatusCode:   http.StatusBadGateway,
			ResponseBody: []byte(`{"error":{"type":"upstream_error","message":"account-b-real-502"}}`),
		}
		recordLastFailoverErr(&last, first)
		recordLastFailoverErr(&last, realUpstream502)

		require.Same(t, realUpstream502, last)
	})

	t.Run("response-less grok dial failure does not clobber earlier HTTP 429", func(t *testing.T) {
		var last *service.UpstreamFailoverError
		http429 := &service.UpstreamFailoverError{
			StatusCode:   http.StatusTooManyRequests,
			ResponseBody: []byte(`dial upstream status 429`),
		}
		dialOnly := &service.UpstreamFailoverError{
			StatusCode:               http.StatusBadGateway,
			ResponseBody:             []byte(`dial tcp 10.0.0.1:443: i/o timeout`),
			LocalSkipWithoutUpstream: true,
		}
		recordLastFailoverErr(&last, http429)
		recordLastFailoverErr(&last, dialOnly)

		require.Same(t, http429, last)

		// Without a prior HTTP error, the dial failure is still recorded.
		var onlyDial *service.UpstreamFailoverError
		recordLastFailoverErr(&onlyDial, dialOnly)
		require.Same(t, dialOnly, onlyDial)
	})
}

func TestReviewFixes_CCFailoverExhaustedEmitsTerminalSSEWithoutKeepalive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &GatewayHandler{}
	lastErr := &service.UpstreamFailoverError{
		StatusCode:   http.StatusTooManyRequests,
		ResponseBody: []byte(`{"error":{"type":"rate_limit_error","message":"cc-slot-wait-429"}}`),
	}

	t.Run("emits SSE error event when stream only wrote slot-wait heartbeat pings", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		ping := ": ping\n\n"
		n, err := c.Writer.WriteString(ping)
		require.NoError(t, err)
		recordGatewayStreamHeartbeat(c, n)

		h.handleCCFailoverExhausted(c, lastErr, true)

		body := rec.Body.String()
		require.Contains(t, body, "data: {\"type\":\"error\"")
		require.Contains(t, body, "cc-slot-wait-429")
	})

	t.Run("does not append error when semantic stream bytes were already written", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		_, err := c.Writer.WriteString("data: {\"id\":\"chatcmpl_1\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		require.NoError(t, err)

		h.handleCCFailoverExhausted(c, lastErr, true)

		body := rec.Body.String()
		require.NotContains(t, body, "cc-slot-wait-429")
		require.NotContains(t, body, "\"type\":\"error\"")
	})
}

func TestReviewFixes_RetainedErrorEnforcesOriginatingGroupRedactionAcrossSwitch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	strictGroup := &service.Group{ID: 101, Platform: service.PlatformOpenAI, RedactUpstreamErrors: true}
	permissiveGroup := &service.Group{ID: 102, Platform: service.PlatformAnthropic, RedactUpstreamErrors: false}

	secretBody := []byte(`{"error":{"type":"server_error","message":"Upstream https://secret-relay.internal/v1 failed (request id: 20260402175029164488029xX52J3hH)"}}`)

	makeCtxForGroup := func(g *service.Group) (*gin.Context, *httptest.ResponseRecorder) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, g))
		gid := g.ID
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 1, GroupID: &gid, Group: g})
		return c, rec
	}

	rebindGroup := func(c *gin.Context, g *service.Group) {
		gid := g.ID
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, g))
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 1, GroupID: &gid, Group: g})
	}

	t.Run("strict group A error rendered after switching to permissive group B stays redacted", func(t *testing.T) {
		c, rec := makeCtxForGroup(strictGroup)
		var lastErr *service.UpstreamFailoverError
		recordLastFailoverErrForContext(c, &lastErr, &service.UpstreamFailoverError{
			StatusCode:   http.StatusInternalServerError,
			ResponseBody: secretBody,
		})
		require.NotNil(t, lastErr)
		require.True(t, lastErr.RedactUpstreamErrors)

		// Simulate bindSelectedKeyRoute switching the request to permissive group B.
		rebindGroup(c, permissiveGroup)
		require.False(t, service.ContextShouldRedactUpstreamErrors(c))

		// Exercise acquireResponsesAccountSlotWithFailover slot failure exit.
		h := &OpenAIGatewayHandler{}
		selection := &service.AccountSelectionResult{
			Account:  &service.Account{ID: 55, Platform: service.PlatformOpenAI},
			Acquired: false,
			WaitPlan: nil,
		}
		var streamStarted bool
		_, slotRes := h.acquireResponsesAccountSlotWithFailover(
			c, &permissiveGroup.ID, "", selection, false, &streamStarted, zap.NewNop(), lastErr, nil,
		)
		require.Equal(t, openAISlotAcquireFailed, slotRes)
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		require.NotContains(t, rec.Body.String(), "secret-relay.internal")
		require.NotContains(t, rec.Body.String(), "20260402175029164488029xX52J3hH")
		require.Contains(t, rec.Body.String(), "[redacted]")
		// Temporary redaction override must be cleaned up after rendering.
		require.False(t, service.ContextShouldRedactUpstreamErrors(c))
	})

	t.Run("gateway and cc and responses and gemini and anthropic and ws formatters all enforce originating redaction", func(t *testing.T) {
		newCaptured := func(c *gin.Context) *service.UpstreamFailoverError {
			var last *service.UpstreamFailoverError
			recordLastFailoverErrForContext(c, &last, &service.UpstreamFailoverError{
				StatusCode:   http.StatusInternalServerError,
				ResponseBody: secretBody,
			})
			return last
		}

		for _, tc := range []struct {
			name   string
			render func(c *gin.Context, err *service.UpstreamFailoverError)
		}{
			{
				name: "gateway_handler",
				render: func(c *gin.Context, err *service.UpstreamFailoverError) {
					(&GatewayHandler{}).handleFailoverExhausted(c, err, service.PlatformAnthropic, false)
				},
			},
			{
				name: "chat_completions",
				render: func(c *gin.Context, err *service.UpstreamFailoverError) {
					(&GatewayHandler{}).handleCCFailoverExhausted(c, err, false)
				},
			},
			{
				name: "responses",
				render: func(c *gin.Context, err *service.UpstreamFailoverError) {
					(&GatewayHandler{}).handleResponsesFailoverExhausted(c, err, false)
				},
			},
			{
				name: "gemini",
				render: func(c *gin.Context, err *service.UpstreamFailoverError) {
					(&GatewayHandler{}).handleGeminiFailoverExhausted(c, err)
				},
			},
			{
				name: "openai_anthropic",
				render: func(c *gin.Context, err *service.UpstreamFailoverError) {
					(&OpenAIGatewayHandler{}).handleAnthropicFailoverExhausted(c, err, false)
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, rec := makeCtxForGroup(strictGroup)
				captured := newCaptured(c)
				rebindGroup(c, permissiveGroup)
				tc.render(c, captured)
				require.NotContains(t, rec.Body.String(), "secret-relay.internal")
				require.NotContains(t, rec.Body.String(), "20260402175029164488029xX52J3hH")
				require.Contains(t, rec.Body.String(), "[redacted]")
				require.False(t, service.ContextShouldRedactUpstreamErrors(c))
			})
		}
	})

	t.Run("permissive group A error stays unredacted under permissive group B", func(t *testing.T) {
		c, rec := makeCtxForGroup(permissiveGroup)
		var lastErr *service.UpstreamFailoverError
		recordLastFailoverErrForContext(c, &lastErr, &service.UpstreamFailoverError{
			StatusCode:   http.StatusInternalServerError,
			ResponseBody: secretBody,
		})
		require.False(t, lastErr.RedactUpstreamErrors)

		(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, lastErr, false)
		require.Contains(t, rec.Body.String(), "secret-relay.internal")
	})

	t.Run("permissive group A error rendered under stricter group B applies group B redaction", func(t *testing.T) {
		c, rec := makeCtxForGroup(permissiveGroup)
		var lastErr *service.UpstreamFailoverError
		recordLastFailoverErrForContext(c, &lastErr, &service.UpstreamFailoverError{
			StatusCode:   http.StatusInternalServerError,
			ResponseBody: secretBody,
		})
		require.False(t, lastErr.RedactUpstreamErrors)

		rebindGroup(c, strictGroup)
		(&OpenAIGatewayHandler{}).handleFailoverExhausted(c, lastErr, false)
		require.NotContains(t, rec.Body.String(), "secret-relay.internal")
		require.NotContains(t, rec.Body.String(), "20260402175029164488029xX52J3hH")
		require.Contains(t, rec.Body.String(), "[redacted]")
	})
}
