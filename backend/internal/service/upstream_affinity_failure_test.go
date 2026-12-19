package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type failedAffinityCall struct {
	groupID   int64
	userID    int64
	key       string
	accountID int64
}

type failedAffinityCacheStub struct {
	GatewayCache
	ids         []int64
	invalidated []string
	calls       []failedAffinityCall
	canceled    bool
}

func (s *failedAffinityCacheStub) FailedUserAccounts(context.Context, int64, int64) ([]int64, error) {
	return s.ids, nil
}
func (s *failedAffinityCacheStub) InvalidateFailedSession(ctx context.Context, groupID, userID int64, key string, accountID int64) error {
	s.invalidated = append(s.invalidated, key)
	s.calls = append(s.calls, failedAffinityCall{groupID: groupID, userID: userID, key: key, accountID: accountID})
	s.canceled = ctx.Err() != nil
	return nil
}

type upstreamAffinityAccountRepoStub struct {
	AccountRepository
}

func (r *upstreamAffinityAccountRepoStub) GetByID(context.Context, int64) (*Account, error) {
	return nil, ErrAccountNotFound
}

func TestUpstreamWaitLimitKeepsSessionAffinity(t *testing.T) {
	cache := &failedAffinityCacheStub{}
	account := &Account{ID: 1, Platform: PlatformDeepseek}
	ctx := withUpstreamAttempts(context.Background())
	state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	require.True(t, ok)

	invalidateUpstreamAffinity(ctx, cache, nil, []string{"session"}, account,
		&UpstreamFailoverError{StatusCode: 504, Reason: upstreamWaitLimitReason, NextAccountAction: NextAccountStop})
	require.Empty(t, cache.invalidated, "the provider went silent on one request; the account is not at fault")
	require.NotContains(t, state.failed, int64(1))

	invalidateUpstreamAffinity(ctx, cache, nil, []string{"session"}, account, &UpstreamFailoverError{StatusCode: 502})
	require.Equal(t, []string{"session"}, cache.invalidated, "other upstream failures still move the session")
}

func TestUpstreamPreferencesTriesUnusedBeforeBoundedFallback(t *testing.T) {
	ctx := withUpstreamAttempts(context.Background())
	state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	require.True(t, ok)
	state.failed[1] = true
	excluded := map[int64]struct{}{1: {}, 3: {}}
	var attempts []int64
	selectOne := func(ids map[int64]struct{}) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error) {
		for _, id := range []int64{1, 2, 3} {
			if _, no := ids[id]; !no {
				attempts = append(attempts, id)
				return &AccountSelectionResult{Account: &Account{ID: id}}, OpenAIAccountScheduleDecision{}, nil, nil
			}
		}
		return nil, OpenAIAccountScheduleDecision{}, nil, ErrNoAvailableAccounts
	}
	r, _, _, err := selectWithUpstreamPreferences(ctx, nil, nil, excluded, selectOne)
	require.NoError(t, err)
	require.Equal(t, int64(2), r.Account.ID)
	state.failed[2] = false
	excluded[2] = struct{}{}
	r, _, _, err = selectWithUpstreamPreferences(ctx, nil, nil, excluded, selectOne)
	require.NoError(t, err)
	require.Equal(t, int64(1), r.Account.ID)
	_, _, _, err = selectWithUpstreamPreferences(ctx, nil, nil, excluded, selectOne)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, []int64{2, 1}, attempts)
	require.Contains(t, excluded, int64(3), "profit/busy exclusions must not be changed")
}

func TestUpstreamPreferencesFallbackReservation(t *testing.T) {
	ctx := withUpstreamAttempts(context.Background())
	state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	require.True(t, ok)
	state.failed[1] = true
	entered, resume, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, _, _, err := selectWithUpstreamPreferences(ctx, nil, nil, nil, func(ids map[int64]struct{}) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error) {
			if _, excluded := ids[1]; excluded {
				return nil, OpenAIAccountScheduleDecision{}, nil, ErrNoAvailableAccounts
			}
			// Selection can take the attempt lock: the caller must release it first.
			if state.mu.TryLock() {
				state.mu.Unlock()
			} else {
				t.Error("selection must run without the attempt lock held")
			}
			close(entered)
			<-resume
			return nil, OpenAIAccountScheduleDecision{}, nil, ErrNoAvailableAccounts
		})
		done <- err
	}()
	<-entered
	_, _, _, err := selectWithUpstreamPreferences(ctx, nil, nil, nil, func(ids map[int64]struct{}) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error) {
		require.Contains(t, ids, int64(1), "another selector cannot spend an in-flight reservation")
		return nil, OpenAIAccountScheduleDecision{}, nil, ErrNoAvailableAccounts
	})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	close(resume)
	require.ErrorIs(t, <-done, ErrNoAvailableAccounts)
	state.mu.Lock()
	used := state.fallbackUsed
	state.mu.Unlock()
	require.False(t, used, "failed selection must restore only its own reservation")
}

func TestUpstreamPreferencesHistoricalFailureIsSoft(t *testing.T) {
	ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(8)))
	cache := &failedAffinityCacheStub{ids: []int64{1}}
	gid := int64(7)
	key := &APIKey{GroupID: &gid}
	for _, available := range [][]int64{{1, 2}, {1}} {
		r, _, _, err := selectWithUpstreamPreferences(ctx, cache, key, nil, func(ids map[int64]struct{}) (*AccountSelectionResult, OpenAIAccountScheduleDecision, *APIKey, error) {
			for _, id := range available {
				if _, no := ids[id]; !no {
					return &AccountSelectionResult{Account: &Account{ID: id}}, OpenAIAccountScheduleDecision{}, key, nil
				}
			}
			return nil, OpenAIAccountScheduleDecision{}, key, ErrNoAvailableAccounts
		})
		require.NoError(t, err)
		require.Equal(t, available[len(available)-1], r.Account.ID)
	}
}

func TestUpstreamAffinityCleanupSurvivesCanceledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(withUpstreamAttempts(context.Background()))
	ctx = withOpenAILegacySessionHash(ctx, "legacy")
	cancel()
	cache := &failedAffinityCacheStub{}
	svc := &OpenAIGatewayService{cache: cache}
	svc.InvalidateUpstreamAffinity(ctx, nil, nil, "current", &Account{ID: 1}, errors.New("stream failed"))
	require.Equal(t, []string{"openai:current", "openai:legacy"}, cache.invalidated)
	require.False(t, cache.canceled)
	state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
	require.True(t, ok)
	require.Contains(t, state.failed, int64(1))
}

func TestRequestScopedFailoverErrorPreservesAffinity(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{
			name: "alpha search request compatibility 400",
			err: &UpstreamFailoverError{
				StatusCode:        http.StatusBadRequest,
				Stage:             GatewayFailureStageRequestCompatibility,
				Scope:             GatewayFailureScopeRequest,
				NextAccountAction: NextAccountRetry,
			},
		},
		{
			name: "model missing 404 failover error",
			err: newOpenAIUpstreamFailoverError(
				http.StatusNotFound,
				nil,
				[]byte(`{"error":{"type":"invalid_request_error","code":"model_not_found","message":"The requested model was not found"}}`),
				"The requested model was not found",
				false,
			),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gid := int64(21)
			cache := &failedAffinityCacheStub{}
			svc := &OpenAIGatewayService{cache: cache}
			ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(78)))

			svc.InvalidateUpstreamAffinity(ctx, nil, &gid, "sess-request-scoped", &Account{ID: 111, Platform: PlatformOpenAI}, tc.err)

			require.Empty(t, cache.calls, "request/model/capability-scoped failures must not touch sticky bindings or upstream_failed_user")
			state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
			require.True(t, ok)
			require.NotContains(t, state.failed, int64(111))
			require.Contains(t, requestScopedFailedAccounts(ctx), int64(111))
		})
	}
}

func TestNewOpenAIUpstreamFailoverError_ModelMissingIsRequestScoped(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusCode int
		body       string
	}{
		{name: "404 model_not_found", statusCode: http.StatusNotFound, body: `{"error":{"code":"model_not_found","message":"model not found"}}`},
		{name: "400 model_not_found", statusCode: http.StatusBadRequest, body: `{"error":{"code":"model_not_found","message":"model not found"}}`},
		{name: "404 model phrase", statusCode: http.StatusNotFound, body: `{"error":{"message":"unknown model"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failoverErr := newOpenAIUpstreamFailoverError(tc.statusCode, nil, []byte(tc.body), "model not found", false)
			require.Equal(t, GatewayFailureStageRequestCompatibility, failoverErr.Stage)
			require.Equal(t, GatewayFailureScopeRequest, failoverErr.Scope)
			require.Equal(t, NextAccountRetry, failoverErr.NextAccountAction)
			require.False(t, failoverErr.ShouldReportAccountScheduleFailure())
		})
	}

	t.Run("ordinary upstream 404 route failure stays an account/server failure", func(t *testing.T) {
		body := []byte(`{"error":{"message":"upstream route unavailable"}}`)
		failoverErr := newOpenAIUpstreamFailoverError(http.StatusNotFound, nil, body, "upstream route unavailable", false)
		require.NotEqual(t, GatewayFailureScopeRequest, failoverErr.Scope)
		require.NotEqual(t, GatewayFailureStageRequestCompatibility, failoverErr.Stage)
	})
}

func TestOpenAIStickyReplaceableAccountIDsSkipsRequestScopedFailedAccounts(t *testing.T) {
	ctx := withUpstreamAttempts(context.Background())
	recordRequestScopedFailedAccount(ctx, &Account{ID: 101})
	recordRequestScopedFailedAccount(ctx, &Account{ID: 303})
	excluded := map[int64]struct{}{101: {}, 202: {}, 303: {}}

	require.ElementsMatch(t, []int64{202}, openAIStickyReplaceableAccountIDs(ctx, 101, excluded),
		"request-scoped failed accounts must not replace the healthy sticky binding")
	require.Empty(t, openAIStickyReplaceableAccountIDs(ctx, 101, map[int64]struct{}{101: {}}))
}

func TestOpenAIModelMissingThroughEarlyErrorExitsPreservesAffinity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	modelBody := []byte(`{"error":{"type":"invalid_request_error","code":"model_not_found","param":"model","message":"The requested model was not found"}}`)

	for _, tc := range []struct {
		name             string
		compat           bool
		customErrorCodes bool
	}{
		{name: "responses_passthrough_rule"},
		{name: "compat_passthrough_rule", compat: true},
		{name: "responses_custom_error_code_exit", customErrorCodes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			if !tc.customErrorCodes {
				rules := &ErrorPassthroughService{}
				rules.setLocalCache([]*model.ErrorPassthroughRule{{
					ID:              1,
					Enabled:         true,
					ErrorCodes:      []int{http.StatusNotFound},
					Keywords:        []string{"model_not_found"},
					MatchMode:       model.MatchModeAll,
					PassthroughCode: true,
					PassthroughBody: true,
				}})
				BindErrorPassthroughService(c, rules)
			}
			account := &Account{ID: 131, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			if tc.customErrorCodes {
				account.Credentials = map[string]any{
					"custom_error_codes_enabled": true,
					"custom_error_codes":         []any{float64(http.StatusBadRequest)},
				}
			}
			resp := &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(modelBody)),
			}
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			var err error
			if tc.compat {
				_, err = svc.handleCompatErrorResponse(resp, c, account, writeChatCompletionsError)
			} else {
				_, err = svc.handleErrorResponse(context.Background(), resp, c, account, nil)
			}
			require.Error(t, err)
			require.True(t, isOpsRequestScopedErrorForCurrentTurn(c), "model-not-found early exits must mark the request scoped")

			cache := &failedAffinityCacheStub{}
			svc.cache = cache
			gid := int64(71)
			ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(91)))
			svc.InvalidateUpstreamAffinity(ctx, c, &gid, "sess-model-missing", account, err)
			require.Empty(t, cache.calls, "passthrough/custom-code early exits must not invalidate affinity")
			state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
			require.True(t, ok)
			require.NotContains(t, state.failed, int64(131))
			require.Empty(t, state.failedGroups)
		})
	}
}

func TestOpenAIAlphaSearchRequestScopedGenericFailover(t *testing.T) {
	account := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	require.False(t, isOpenAIAlphaSearchRequestScopedGenericFailover(
		account, http.StatusBadRequest, nil,
		[]byte(`{"error":{"code":"daybreak_red_strong_session_required","message":"strong session required"}}`),
		"strong session required",
	), "structured strong-session rejection must stay account-scoped")
	require.False(t, isOpenAIAlphaSearchRequestScopedGenericFailover(
		account, http.StatusUnauthorized, nil,
		[]byte(`{"error":{"message":"invalid api key"}}`),
		"invalid api key",
	))
	require.True(t, isOpenAIAlphaSearchRequestScopedGenericFailover(
		account, http.StatusBadRequest, nil,
		[]byte(`{"error":{"type":"invalid_request_error","message":"Search unavailable"}}`),
		"Search unavailable",
	))
	require.True(t, isOpenAIAlphaSearchRequestScopedGenericFailover(
		account, http.StatusNotFound, nil,
		[]byte(`{"error":{"code":"model_not_found","message":"model not found"}}`),
		"model not found",
	))
	for _, tc := range []struct {
		name string
		body string
		msg  string
	}{
		{name: "billing frozen", body: `{"error":{"code":"billing","ref_code":400901,"message":"计费账户已被冻结"}}`, msg: "计费账户已被冻结"},
		{name: "usage limit exhausted", body: `{"error":{"ref_code":400001,"message":"已达到使用限制或余额不足"}}`, msg: "已达到使用限制或余额不足"},
		{name: "insufficient quota", body: `{"error":{"code":"insufficient_quota","message":"quota exhausted"}}`, msg: "quota exhausted"},
		{name: "credential auth failure", body: `{"error":{"code":"invalid_api_key","message":"bad key"}}`, msg: "bad key"},
		{name: "transient overload", body: `{"error":{"code":"server_is_overloaded","message":"server is overloaded"}}`, msg: "server is overloaded"},
		{name: "access state", body: `{"error":{"code":"deactivated_workspace","message":"workspace deactivated"}}`, msg: "workspace deactivated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.False(t, isOpenAIAlphaSearchRequestScopedGenericFailover(
				account, http.StatusBadRequest, nil, []byte(tc.body), tc.msg,
			))
		})
	}
}

func TestForwardAlphaSearchViaResponsesWebSearch_RouteNotFoundStaysAccountScoped(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name              string
		body              string
		contentType       string
		wantRequestScoped bool
	}{
		{
			name:              "nginx HTML 404 stays account-scoped",
			body:              `<html><head><title>404 Not Found</title></head><body><center><h1>404 Not Found</h1></center><hr><center>nginx</center></body></html>`,
			contentType:       "text/html",
			wantRequestScoped: false,
		},
		{
			name:              "JSON model_not_found 404 stays request-scoped",
			body:              `{"error":{"type":"invalid_request_error","code":"model_not_found","message":"model not found"}}`,
			contentType:       "application/json",
			wantRequestScoped: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &httpUpstreamRecorder{
				resp: &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{tc.contentType}},
					Body:       io.NopCloser(bytes.NewBufferString(tc.body)),
				},
			}
			cfg := &config.Config{}
			cfg.Security.URLAllowlist.Enabled = false
			svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream, accountRepo: &upstreamAffinityAccountRepoStub{}}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", nil)
			account := &Account{
				ID:          412,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "fixture-key", "base_url": "https://api.openai.com"},
			}
			alphaBody := []byte(`{"id":"search-route","model":"gpt-5.4","commands":{"search_query":[{"q":"test"}]}}`)
			_, err := svc.forwardAlphaSearchViaResponsesWebSearch(
				c.Request.Context(), c, account, alphaBody, "fixture-key", "", "gpt-5.4", "gpt-5.4",
			)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			if tc.wantRequestScoped {
				require.Equal(t, GatewayFailureScopeRequest, failoverErr.Scope)
				require.Equal(t, GatewayFailureStageRequestCompatibility, failoverErr.Stage)
			} else {
				require.NotEqual(t, GatewayFailureScopeRequest, failoverErr.Scope)
				require.NotEqual(t, GatewayFailureStageRequestCompatibility, failoverErr.Stage)
			}
		})
	}
}

func TestTransientRequestScopedFailoverStillInvalidatesAffinity(t *testing.T) {
	t.Run("transient 502 invalid json, 502 agent task unavailable, and 503 body budget still invalidate", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  *UpstreamFailoverError
		}{
			{
				name: "502 parse response invalid json response",
				err: &UpstreamFailoverError{
					StatusCode:             http.StatusBadGateway,
					ResponseBody:           []byte(`{"error":{"type":"upstream_error","message":"parse response: invalid json response"}}`),
					RequestScopedTransient: true,
					Scope:                  GatewayFailureScopeRequest,
				},
			},
			{
				name: "502 agent_task_unavailable",
				err: &UpstreamFailoverError{
					StatusCode:             http.StatusBadGateway,
					ResponseBody:           []byte(`{"error":{"type":"upstream_error","message":"upstream response incomplete: agent_task_unavailable"}}`),
					RequestScopedTransient: true,
					Scope:                  GatewayFailureScopeRequest,
				},
			},
			{
				name: "503 upstream request body budget exhausted",
				err: newOpenAIUpstreamFailoverError(
					http.StatusServiceUnavailable,
					nil,
					[]byte(upstreamBodyBudgetBody),
					"Request body buffering capacity is exhausted; retry later",
					false,
				),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				require.True(t, tc.err.RequestScopedTransient)
				require.Equal(t, GatewayFailureScopeRequest, tc.err.Scope)
				gid := int64(31)
				cache := &failedAffinityCacheStub{}
				svc := &OpenAIGatewayService{cache: cache}
				ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(81)))

				svc.InvalidateUpstreamAffinity(ctx, nil, &gid, "sess-transient-fail", &Account{ID: 511, Platform: PlatformOpenAI}, tc.err)

				require.Len(t, cache.calls, 1, "transient request-scoped failures must still evict sticky binding and write upstream_failed_user")
				require.Equal(t, int64(81), cache.calls[0].userID)
				require.Equal(t, int64(511), cache.calls[0].accountID)
				state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
				require.True(t, ok)
				require.Contains(t, state.failed, int64(511))
				require.NotContains(t, requestScopedFailedAccounts(ctx), int64(511))
			})
		}
	})

	t.Run("non-transient global IP blacklist refusal still preserves affinity", func(t *testing.T) {
		gid := int64(32)
		cache := &failedAffinityCacheStub{}
		svc := &OpenAIGatewayService{cache: cache}
		ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(82)))
		err := newGlobalIPBlacklistFailoverError(
			http.StatusForbidden,
			nil,
			[]byte(`{"error":{"message":"blocked by global ip blacklist"}}`),
		)
		require.False(t, err.RequestScopedTransient)
		require.Equal(t, GatewayFailureScopeRequest, err.Scope)

		svc.InvalidateUpstreamAffinity(ctx, nil, &gid, "sess-ip-blacklist", &Account{ID: 512, Platform: PlatformGrok}, err)

		require.Empty(t, cache.calls)
		require.Contains(t, requestScopedFailedAccounts(ctx), int64(512))
	})
}

func TestOpenAIModelMissingFailureRejectsAccountScopedAndFinancialErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "deactivated_workspace plus model not found",
			body: `{"error":{"code":"deactivated_workspace","message":"workspace deactivated: model not found"}}`,
		},
		{
			name: "strong_session plus model not found",
			body: `{"error":{"code":"daybreak_red_strong_session_required","message":"model not found"}}`,
		},
		{
			name: "insufficient_quota plus model not found",
			body: `{"error":{"code":"insufficient_quota","message":"model not found"}}`,
		},
		{
			name: "billing frozen plus model not found",
			body: `{"error":{"code":"billing","ref_code":400901,"message":"计费账户已被冻结 model not found"}}`,
		},
		{
			name: "usage limit exhausted plus model not found",
			body: `{"error":{"ref_code":400001,"message":"已达到使用限制或余额不足 model not found"}}`,
		},
		{
			name: "invalid_api_key plus model not found",
			body: `{"error":{"code":"invalid_api_key","message":"model not found"}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.False(t, isOpenAIModelMissingFailure(http.StatusNotFound, []byte(tc.body)))
			for _, compat := range []bool{false, true} {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				rules := &ErrorPassthroughService{}
				rules.setLocalCache([]*model.ErrorPassthroughRule{{
					ID:              1,
					Enabled:         true,
					ErrorCodes:      []int{http.StatusNotFound},
					Keywords:        []string{"model not found"},
					MatchMode:       model.MatchModeAll,
					PassthroughCode: true,
					PassthroughBody: true,
				}})
				BindErrorPassthroughService(c, rules)
				account := &Account{ID: 141, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
				resp := &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(bytes.NewBufferString(tc.body)),
				}
				svc := &OpenAIGatewayService{cfg: &config.Config{}}
				var err error
				if compat {
					_, err = svc.handleCompatErrorResponse(resp, c, account, writeChatCompletionsError)
				} else {
					_, err = svc.handleErrorResponse(context.Background(), resp, c, account, nil)
				}
				require.Error(t, err)
				require.False(t, isOpsRequestScopedErrorForCurrentTurn(c), "compat=%v must not mark account/financial 404 as request-scoped", compat)
			}
		})
	}
}

func TestOpenAICopilotPassthroughAccountScoped400NotRequestScoped(t *testing.T) {
	gin.SetMode(gin.TestMode)
	account := &Account{
		ID:       611,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra:    map[string]any{"openai_copilot_sdk": true},
	}
	require.True(t, account.IsCopilotSDKEnabled())
	require.False(t, shouldFailoverOpenAIPassthroughResponse(account, http.StatusBadRequest, []byte(`{"error":{"code":"deactivated_workspace","message":"workspace deactivated"}}`)))

	for _, tc := range []struct {
		name              string
		body              string
		wantRequestScoped bool
	}{
		{name: "billing frozen", body: `{"error":{"code":"billing","ref_code":400901,"message":"计费账户已被冻结"}}`},
		{name: "deactivated workspace", body: `{"error":{"code":"deactivated_workspace","message":"workspace deactivated"}}`},
		{name: "usage limit exhausted", body: `{"error":{"ref_code":400001,"message":"已达到使用限制或余额不足"}}`},
		{name: "invalid api key", body: `{"error":{"code":"invalid_api_key","message":"bad api key"}}`},
		{name: "strong session required", body: `{"error":{"code":"daybreak_red_strong_session_required","message":"strong session required"}}`},
		{name: "ordinary invalid param stays request-scoped", body: `{"error":{"type":"invalid_request_error","message":"temperature out of range"}}`, wantRequestScoped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			resp := &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(tc.body)),
			}
			svc := &OpenAIGatewayService{cfg: &config.Config{}}
			_, _ = svc.handleErrorResponsePassthrough(c.Request.Context(), resp, c, account, []byte(`{"model":"auto","input":"hi"}`), []byte(tc.body))
			require.Equal(t, tc.wantRequestScoped, isOpsRequestScopedErrorForCurrentTurn(c))
		})
	}
}

func TestBindStickySessionUnlessReboundPreservesRequestScopedFailedBinding(t *testing.T) {
	gid := int64(78)

	t.Run("strips request-scoped failed accounts from replaceable list", func(t *testing.T) {
		cache := &casTestGatewayCache{}
		cache.sessionBindings = map[string]int64{"openai:sess-ws-cas": 101}
		svc := &OpenAIGatewayService{cache: cache}

		ctx := withUpstreamAttempts(context.Background())
		recordRequestScopedFailedAccount(ctx, &Account{ID: 101})
		require.NoError(t, svc.BindStickySessionUnlessRebound(ctx, &gid, "sess-ws-cas", 202, []int64{101, 202}))
		require.Equal(t, int64(101), cache.sessionBindings["openai:sess-ws-cas"])

		cache.sessionBindings["openai:sess-ws-cas"] = 202
		require.NoError(t, svc.BindStickySessionUnlessRebound(ctx, &gid, "sess-ws-cas", 303, []int64{101, 202}))
		require.Equal(t, int64(303), cache.sessionBindings["openai:sess-ws-cas"])
	})

	t.Run("concurrent gated and ungated binds preserve request-scoped binding without races", func(t *testing.T) {
		cache := &casTestGatewayCache{}
		cache.sessionBindings = map[string]int64{"openai:sess-race": 101}
		svc := &OpenAIGatewayService{cache: cache}

		ungatedCtx := withUpstreamAttempts(context.Background())
		recordRequestScopedFailedAccount(ungatedCtx, &Account{ID: 101})
		gatedCtx := context.WithValue(ungatedCtx, openAIProfitControlGateCtxKey{}, &openAIProfitControlGate{groupID: gid, platform: PlatformOpenAI, threshold: 1.0})

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			id := int64(200 + i)
			wg.Add(3)
			go func() {
				defer wg.Done()
				_ = svc.BindStickySessionUnlessRebound(ungatedCtx, &gid, "sess-race", id, []int64{101})
			}()
			go func() {
				defer wg.Done()
				_ = svc.BindStickySessionAfterProfitAdmission(ungatedCtx, &gid, "sess-race", id)
			}()
			go func() {
				defer wg.Done()
				_ = svc.BindStickySessionAfterProfitAdmission(gatedCtx, &gid, "sess-race", id)
			}()
		}
		wg.Wait()

		cache.mu.Lock()
		bound := cache.sessionBindings["openai:sess-race"]
		cache.mu.Unlock()
		require.Equal(t, int64(101), bound)
	})
}

func TestBindStickySessionDuringSelectionPreservesRequestScopedFailedBinding(t *testing.T) {
	gid := int64(77)
	cache := &casTestGatewayCache{}
	cache.sessionBindings = map[string]int64{"openai:sess-advanced": 101}
	svc := &OpenAIGatewayService{cache: cache}

	ctx := withUpstreamAttempts(context.Background())
	recordRequestScopedFailedAccount(ctx, &Account{ID: 101})
	require.NoError(t, svc.bindOpenAIStickySessionDuringSelection(ctx, &gid, "sess-advanced", 202))
	require.Equal(t, int64(101), cache.sessionBindings["openai:sess-advanced"],
		"advanced scheduling selection must not overwrite a request-scoped failed account's healthy binding")
	require.Equal(t, 1, cache.casRefused)

	ctx2 := withUpstreamAttempts(context.Background())
	require.NoError(t, svc.bindOpenAIStickySessionDuringSelection(ctx2, &gid, "sess-advanced", 202))
	require.Equal(t, int64(202), cache.sessionBindings["openai:sess-advanced"],
		"ordinary failover selection must still rebind the session")
}

func TestRequestScopedClient4xxSkipsAffinityInvalidationAndReleasesProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newProbingTracker := func(groupID int64, model string) (*RouteGroupHealthTracker, uint64) {
		tracker := NewRouteGroupHealthTracker()
		now := time.Unix(1_700_000_000, 0)
		tracker.now = func() time.Time { return now }
		for i := 0; i < routeHealthConsecutiveTrip; i++ {
			tracker.RecordFailure(groupID, model)
		}
		now = now.Add(routeHealthCooldownBase)
		st, _, probeGen := tracker.Evaluate(groupID, model)
		require.Equal(t, routeGroupHealthy, st)
		require.NotZero(t, probeGen)
		return tracker, probeGen
	}

	t.Run("OpenAIGatewayService preserves sticky and upstream_failed_user on MarkOpsRequestScopedError", func(t *testing.T) {
		gid := int64(11)
		tracker, probeGen := newProbingTracker(gid, "gpt-5.4")
		cache := &failedAffinityCacheStub{}
		svc := &OpenAIGatewayService{cache: cache}
		svc.SetRouteGroupHealthTracker(tracker)

		ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(77)))
		recordActiveRouteSelection(ctx, 1, "gpt-5.4", "sess-bad-param", gid, gid, tracker, probeGen)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		MarkOpsRequestScopedError(c, "invalid_request_error")

		svc.InvalidateUpstreamAffinity(ctx, c, &gid, "sess-bad-param", &Account{ID: 101, Platform: PlatformOpenAI}, errors.New("upstream error: 400 invalid temperature"))

		require.Empty(t, cache.calls, "request-scoped client 4xx must not invalidate session or write upstream_failed_user")
		state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
		require.True(t, ok)
		require.NotContains(t, state.failed, int64(101))
		require.Empty(t, state.failedGroups)

		// Half-open probe must be released immediately without tripping another cooldown.
		st, _, nextGen := tracker.Evaluate(gid, "gpt-5.4")
		require.Equal(t, routeGroupHealthy, st, "probe slot must be released on skipped invalidation")
		require.NotZero(t, nextGen)
		tracker.ReleaseProbe(gid, "gpt-5.4", nextGen)
	})

	t.Run("GatewayService preserves affinity on RequestScoped OpsStreamError and releases probe", func(t *testing.T) {
		gid := int64(12)
		tracker, probeGen := newProbingTracker(gid, "gemini-2.5-pro")
		cache := &failedAffinityCacheStub{}
		svc := &GatewayService{cache: cache}
		svc.SetRouteGroupHealthTracker(tracker)

		ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(88)))
		recordActiveRouteSelection(ctx, 2, "gemini-2.5-pro", "sess-gemini", gid, gid, tracker, probeGen)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		MarkOpsStreamErrorValue(c, OpsStreamError{
			ErrType:        "permission_error",
			Message:        GeminiCachedContentNotFoundMessage,
			IntendedStatus: http.StatusForbidden,
			RequestScoped:  true,
			NonStream:      true,
		})

		svc.InvalidateUpstreamAffinity(ctx, c, &gid, "sess-gemini", &Account{ID: 202, Platform: PlatformGemini}, errors.New("gemini cached content unavailable: 403"))

		require.Empty(t, cache.calls)
		state, ok := ctx.Value(upstreamAttemptContextKey{}).(*upstreamAttempts)
		require.True(t, ok)
		require.NotContains(t, state.failed, int64(202))

		st, _, nextGen := tracker.Evaluate(gid, "gemini-2.5-pro")
		require.Equal(t, routeGroupHealthy, st, "probe slot must be released on skipped invalidation")
		require.NotZero(t, nextGen)
		tracker.ReleaseProbe(gid, "gemini-2.5-pro", nextGen)
	})

	t.Run("upstream 502/503/429/401 failover errors still invalidate affinity even if context had stale mark", func(t *testing.T) {
		gid := int64(13)
		for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusUnauthorized} {
			cache := &failedAffinityCacheStub{}
			svc := &OpenAIGatewayService{cache: cache}
			ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(99)))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			MarkOpsRequestScopedError(c, "invalid_request_error")

			svc.InvalidateUpstreamAffinity(ctx, c, &gid, "sess-failover", &Account{ID: 303, Platform: PlatformOpenAI}, &UpstreamFailoverError{StatusCode: status})
			require.Len(t, cache.calls, 1, "UpstreamFailoverError status=%d must still invalidate affinity", status)
			require.Equal(t, int64(99), cache.calls[0].userID)
			require.Equal(t, int64(303), cache.calls[0].accountID)
		}
	})

	t.Run("non-failover upstream error without request-scoped mark still invalidates affinity", func(t *testing.T) {
		gid := int64(14)
		cache := &failedAffinityCacheStub{}
		svc := &GatewayService{cache: cache}
		ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(100)))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())

		svc.InvalidateUpstreamAffinity(ctx, c, &gid, "sess-502", &Account{ID: 404, Platform: PlatformAnthropic}, errors.New("upstream error: 502 bad gateway"))
		require.Len(t, cache.calls, 1)
		require.Equal(t, int64(100), cache.calls[0].userID)
		require.Equal(t, int64(404), cache.calls[0].accountID)
	})

	t.Run("WS multi-turn resets request-scoped marker on BeginOpsStreamTurn so next turn upstream failure invalidates", func(t *testing.T) {
		gid := int64(15)
		cache := &failedAffinityCacheStub{}
		svc := &OpenAIGatewayService{cache: cache}
		ctx := withUpstreamAttempts(context.WithValue(context.Background(), ctxkey.UserID, int64(101)))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		SetOpenAIClientTransport(c, OpenAIClientTransportWS)

		// Turn 1: client request-scoped 400 error.
		BeginOpsStreamTurn(c, 1)
		MarkOpsRequestScopedError(c, "invalid_request_error")
		MarkOpsStreamErrorValue(c, OpsStreamError{
			ErrType:        "invalid_request_error",
			Message:        "bad param",
			IntendedStatus: http.StatusBadRequest,
			RequestScoped:  true,
		})
		svc.InvalidateUpstreamAffinity(ctx, c, &gid, "sess-ws", &Account{ID: 505, Platform: PlatformOpenAI}, errors.New("upstream response failed: bad param"))
		require.Empty(t, cache.calls, "turn 1 client 400 must not invalidate affinity")

		// Turn 2: genuine upstream stream failure must invalidate affinity.
		BeginOpsStreamTurn(c, 2)
		svc.InvalidateUpstreamAffinity(ctx, c, &gid, "sess-ws", &Account{ID: 505, Platform: PlatformOpenAI}, errors.New("stream read error: unexpected EOF"))
		require.Len(t, cache.calls, 1, "turn 2 upstream failure must invalidate affinity")
		require.Equal(t, int64(101), cache.calls[0].userID)
		require.Equal(t, int64(505), cache.calls[0].accountID)
	})
}
