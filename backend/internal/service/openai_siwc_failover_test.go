//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const (
	siwcAgentMessage400Body = `{"error":{"code":"subscription_sharing_unsupported_capability","message":"input[190]: SIWC cannot preserve agent_message routing and opaque content","param":"input","type":"invalid_request_error"}}`
	siwcContentInput400Body = `{"error":{"code":"subscription_sharing_unsupported_capability","message":"User subscription sharing supports text, image, and file input. Remove unsupported content or use an API key instead.","param":"input","type":"invalid_request_error"}}`
	siwcSearchIncomplete424 = `{"error":{"code":"siwc_search_incomplete","message":"SIWC search did not finish all steps; prior or uncertain consumption was not replayed","retryable":false,"type":"upstream_error"}}`
	siwcHostedSearch424     = `{"error":{"code":"siwc_search_incomplete","message":"SIWC hosted search did not confirm all requested operations; it was not replayed","retryable":false,"type":"upstream_error"}}`
)

func TestIsOpenAISubscriptionSharingUnsupportedCapabilityError(t *testing.T) {
	require.True(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(siwcAgentMessage400Body)))
	require.True(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(siwcContentInput400Body)))
	require.True(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(`{"response":{"error":{"code":" SUBSCRIPTION_SHARING_UNSUPPORTED_CAPABILITY "}}}`)))
	require.True(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(`{"detail":{"code":"subscription_sharing_unsupported_capability"}}`)))
	require.True(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(`{"code":"subscription_sharing_unsupported_capability"}`)))

	// Anti-spoofing and status checks.
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusInternalServerError, []byte(siwcAgentMessage400Body)))
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusFailedDependency, []byte(siwcAgentMessage400Body)))
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(`{"error":{"code":"invalid_request_error","message":"subscription_sharing_unsupported_capability echoed in prompt"}}`)))
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(`subscription_sharing_unsupported_capability`)))
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, []byte(`{"error":{"code":{"nested":"subscription_sharing_unsupported_capability"}}}`)))
	require.False(t, IsOpenAISubscriptionSharingUnsupportedCapabilityError(http.StatusBadRequest, nil))
}

func TestIsOpenAISIWCSearchIncompleteError(t *testing.T) {
	require.True(t, isOpenAISIWCSearchIncompleteError(http.StatusFailedDependency, []byte(siwcSearchIncomplete424)))
	require.True(t, isOpenAISIWCSearchIncompleteError(http.StatusFailedDependency, []byte(siwcHostedSearch424)))
	require.True(t, isOpenAISIWCSearchIncompleteError(http.StatusFailedDependency, []byte(`{"response":{"error":{"code":" SIWC_SEARCH_INCOMPLETE "}}}`)))
	require.True(t, isOpenAISIWCSearchIncompleteError(http.StatusFailedDependency, []byte(`{"detail":{"code":"siwc_search_incomplete"}}`)))
	require.True(t, isOpenAISIWCSearchIncompleteError(http.StatusFailedDependency, []byte(`{"code":"siwc_search_incomplete"}`)))

	// Anti-spoofing and status checks.
	require.False(t, isOpenAISIWCSearchIncompleteError(http.StatusBadRequest, []byte(siwcSearchIncomplete424)))
	require.False(t, isOpenAISIWCSearchIncompleteError(http.StatusBadGateway, []byte(siwcSearchIncomplete424)))
	require.False(t, isOpenAISIWCSearchIncompleteError(http.StatusFailedDependency, []byte(`{"error":{"code":"upstream_error","message":"siwc_search_incomplete echoed in text"}}`)))
	require.False(t, isOpenAISIWCSearchIncompleteError(http.StatusFailedDependency, []byte(`siwc_search_incomplete`)))
	require.False(t, isOpenAISIWCSearchIncompleteError(http.StatusFailedDependency, nil))
}

func TestShouldFailoverOpenAIUpstreamResponse_SIWC(t *testing.T) {
	managedSvc := &OpenAIGatewayService{accountRepo: &accountRepoStub{}}
	bareSvc := &OpenAIGatewayService{}
	openAIAPIKey := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	openAIOAuth := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	grokAccount := &Account{ID: 3, Platform: PlatformGrok, Type: AccountTypeAPIKey}

	require.True(t, managedSvc.shouldFailoverOpenAIUpstreamResponse(openAIAPIKey, http.StatusBadRequest, "", []byte(siwcAgentMessage400Body)))
	require.True(t, managedSvc.shouldFailoverOpenAIUpstreamResponse(openAIOAuth, http.StatusBadRequest, "", []byte(siwcContentInput400Body)))
	require.True(t, managedSvc.shouldFailoverOpenAIUpstreamResponse(openAIAPIKey, http.StatusFailedDependency, "", []byte(siwcSearchIncomplete424)))
	require.False(t, managedSvc.shouldFailoverOpenAIUpstreamResponse(grokAccount, http.StatusBadRequest, "", []byte(siwcAgentMessage400Body)))
	require.False(t, managedSvc.shouldFailoverOpenAIUpstreamResponse(grokAccount, http.StatusFailedDependency, "", []byte(siwcSearchIncomplete424)))

	// Bare callers without accountRepo preserve the direct upstream error.
	require.False(t, bareSvc.shouldFailoverOpenAIUpstreamResponse(openAIAPIKey, http.StatusBadRequest, "", []byte(siwcAgentMessage400Body)))
	require.False(t, bareSvc.shouldFailoverOpenAIUpstreamResponse(openAIAPIKey, http.StatusFailedDependency, "", []byte(siwcSearchIncomplete424)))

	// Spoofed message without structured error code must not fail over.
	spoofed400 := []byte(`{"error":{"code":"invalid_request_error","message":"SIWC cannot preserve agent_message"}}`)
	require.False(t, managedSvc.shouldFailoverOpenAIUpstreamResponse(openAIAPIKey, http.StatusBadRequest, "SIWC cannot preserve agent_message", spoofed400))
}

func TestShouldFailoverOpenAIPassthroughResponse_SIWC(t *testing.T) {
	openAIAPIKey := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	grokAccount := &Account{ID: 2, Platform: PlatformGrok, Type: AccountTypeAPIKey}
	copilotAccount := &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Extra: map[string]any{"openai_copilot_sdk": true}}

	require.True(t, shouldFailoverOpenAIPassthroughResponse(openAIAPIKey, http.StatusBadRequest, []byte(siwcAgentMessage400Body)))
	require.True(t, shouldFailoverOpenAIPassthroughResponse(openAIAPIKey, http.StatusFailedDependency, []byte(siwcSearchIncomplete424)))
	require.False(t, shouldFailoverOpenAIPassthroughResponse(grokAccount, http.StatusBadRequest, []byte(siwcAgentMessage400Body)))
	require.False(t, shouldFailoverOpenAIPassthroughResponse(copilotAccount, http.StatusBadRequest, []byte(siwcAgentMessage400Body)))
	require.False(t, shouldFailoverOpenAIPassthroughResponse(openAIAPIKey, http.StatusBadRequest, []byte(`{"error":{"message":"subscription_sharing_unsupported_capability"}}`)))
}

func TestNewOpenAIUpstreamFailoverError_SIWC(t *testing.T) {
	t.Run("400_subscription_sharing_unsupported_capability", func(t *testing.T) {
		err := newOpenAIUpstreamFailoverError(
			http.StatusBadRequest,
			http.Header{"X-Request-Id": []string{"req-siwc-400"}},
			[]byte(siwcAgentMessage400Body),
			"input[190]: SIWC cannot preserve agent_message routing and opaque content",
			true, // must be forced false to avoid same-account replay
		)
		require.Equal(t, http.StatusBadRequest, err.StatusCode)
		require.False(t, err.RetryableOnSameAccount)
		require.False(t, err.RequestScopedTransient)
		require.Equal(t, GatewayFailureStageRequestCompatibility, err.Stage)
		require.Equal(t, GatewayFailureScopeRequest, err.Scope)
		require.Equal(t, OpenAISubscriptionSharingUnsupportedCapabilityReason, err.Reason)
		require.Equal(t, NextAccountRetry, err.NextAccountAction)
		require.Equal(t, http.StatusBadRequest, err.ClientStatusCode)
		require.Contains(t, err.ClientMessage, "SIWC cannot preserve agent_message")
		require.True(t, err.ShouldRetryNextAccount())
		require.False(t, err.ShouldReportAccountScheduleFailure())
		require.False(t, err.IsCredentialFailure())
		_, _, healthFailure := classifyOpenAIAPIKeyHealthFailure(err)
		require.False(t, healthFailure)
	})

	t.Run("424_siwc_search_incomplete", func(t *testing.T) {
		err := newOpenAIUpstreamFailoverError(
			http.StatusFailedDependency,
			http.Header{"X-Request-Id": []string{"req-siwc-424"}},
			[]byte(siwcSearchIncomplete424),
			"SIWC search did not finish all steps; prior or uncertain consumption was not replayed",
			true,
		)
		require.Equal(t, http.StatusFailedDependency, err.StatusCode)
		require.False(t, err.RetryableOnSameAccount)
		require.False(t, err.RequestScopedTransient)
		require.Equal(t, GatewayFailureStageRequestCompatibility, err.Stage)
		require.Equal(t, GatewayFailureScopeRequest, err.Scope)
		require.Equal(t, OpenAISIWCSearchIncompleteReason, err.Reason)
		require.Equal(t, NextAccountRetry, err.NextAccountAction)
		require.Equal(t, http.StatusFailedDependency, err.ClientStatusCode)
		require.Contains(t, err.ClientMessage, "SIWC search did not finish all steps")
		require.True(t, err.ShouldRetryNextAccount())
		require.False(t, err.ShouldReportAccountScheduleFailure())
		require.False(t, err.IsCredentialFailure())
		_, _, healthFailure := classifyOpenAIAPIKeyHealthFailure(err)
		require.False(t, healthFailure)
	})
}

func TestHandleOpenAIAccountUpstreamError_SIWCDoesNotPenalizeAccount(t *testing.T) {
	repo := &alphaSearchAccountStateRepo{}
	cfg := &config.Config{}
	svc := &OpenAIGatewayService{
		cfg:              cfg,
		accountRepo:      repo,
		rateLimitService: NewRateLimitService(repo, nil, cfg, nil, nil),
	}
	account := &Account{
		ID:       101,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Status:   StatusActive,
	}

	require.False(t, svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusBadRequest, http.Header{}, []byte(siwcAgentMessage400Body), "gpt-6.3-astra"))
	require.False(t, svc.handleOpenAIAccountUpstreamError(context.Background(), account, http.StatusFailedDependency, http.Header{}, []byte(siwcSearchIncomplete424), "gpt-6.3-astra"))
	require.Zero(t, repo.setErrorCalls)
	require.Empty(t, repo.lastError)
	require.False(t, shouldApplyOpenAIAlphaSearchAccountErrorSideEffects(http.StatusBadRequest, "", []byte(siwcAgentMessage400Body)))
	require.False(t, shouldApplyOpenAIAlphaSearchAccountErrorSideEffects(http.StatusFailedDependency, "", []byte(siwcSearchIncomplete424)))
}

func TestForwardAlphaSearch_SIWCFailoverAndAntiSpoofing(t *testing.T) {
	searchReqBody := []byte(`{"id":"search-session","model":"gpt-6.3-astra","commands":{"search_query":[{"q":"latest news"}]}}`)

	t.Run("direct_424_siwc_search_incomplete_fails_over_without_penalty", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", bytes.NewReader(searchReqBody))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusFailedDependency,
			Header:     http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"req-424"}},
			Body:       io.NopCloser(strings.NewReader(siwcSearchIncomplete424)),
		}}
		repo := &alphaSearchAccountStateRepo{}
		cfg := &config.Config{}
		svc := &OpenAIGatewayService{
			cfg:              cfg,
			httpUpstream:     upstream,
			accountRepo:      repo,
			rateLimitService: NewRateLimitService(repo, nil, cfg, nil, nil),
		}
		account := &Account{
			ID:       101,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://relay.example",
			},
		}

		res, err := svc.ForwardAlphaSearch(context.Background(), c, account, searchReqBody)
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusFailedDependency, failoverErr.StatusCode)
		require.Equal(t, OpenAIAlphaSearchRejectedReason, failoverErr.Reason)
		require.Equal(t, GatewayFailureStageRequestCompatibility, failoverErr.Stage)
		require.Equal(t, GatewayFailureScopeRequest, failoverErr.Scope)
		require.False(t, failoverErr.RetryableOnSameAccount)
		require.False(t, failoverErr.ShouldReportAccountScheduleFailure())
		require.True(t, failoverErr.ShouldRetryNextAccount())
		require.Zero(t, repo.setErrorCalls)
		require.False(t, c.Writer.Written())
	})

	t.Run("pat_responses_fallback_424_siwc_search_incomplete_fails_over", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", bytes.NewReader(searchReqBody))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusFailedDependency,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(siwcHostedSearch424)),
		}}
		repo := &alphaSearchAccountStateRepo{}
		cfg := &config.Config{}
		svc := &OpenAIGatewayService{
			cfg:              cfg,
			httpUpstream:     upstream,
			accountRepo:      repo,
			rateLimitService: NewRateLimitService(repo, nil, cfg, nil, nil),
		}
		account := &Account{
			ID:       46,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"access_token":       "at-test-token",
				"auth_mode":          OpenAIAuthModePersonalAccessToken,
				"chatgpt_account_id": "chatgpt-account",
			},
		}

		res, err := svc.ForwardAlphaSearch(context.Background(), c, account, searchReqBody)
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusFailedDependency, failoverErr.StatusCode)
		require.Equal(t, OpenAIAlphaSearchRejectedReason, failoverErr.Reason)
		require.False(t, failoverErr.RetryableOnSameAccount)
		require.False(t, failoverErr.ShouldReportAccountScheduleFailure())
		require.Zero(t, repo.setErrorCalls)
		require.False(t, c.Writer.Written())
	})

	t.Run("direct_400_siwc_capability_fails_over_without_penalty", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", bytes.NewReader(searchReqBody))

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(siwcAgentMessage400Body)),
		}}
		repo := &alphaSearchAccountStateRepo{}
		cfg := &config.Config{}
		svc := &OpenAIGatewayService{
			cfg:              cfg,
			httpUpstream:     upstream,
			accountRepo:      repo,
			rateLimitService: NewRateLimitService(repo, nil, cfg, nil, nil),
		}
		account := &Account{
			ID:       101,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://relay.example",
			},
		}

		res, err := svc.ForwardAlphaSearch(context.Background(), c, account, searchReqBody)
		require.Nil(t, res)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr)
		require.Equal(t, http.StatusBadRequest, failoverErr.StatusCode)
		require.Equal(t, OpenAISubscriptionSharingUnsupportedCapabilityReason, failoverErr.Reason)
		require.False(t, failoverErr.RetryableOnSameAccount)
		require.False(t, failoverErr.ShouldReportAccountScheduleFailure())
		require.Zero(t, repo.setErrorCalls)
		require.False(t, c.Writer.Written())
	})

	t.Run("direct_424_without_structured_code_passes_through", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", bytes.NewReader(searchReqBody))

		spoofed424 := `{"error":{"code":"other_dependency_error","message":"siwc_search_incomplete mentioned in text"}}`
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusFailedDependency,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(spoofed424)),
		}}
		repo := &alphaSearchAccountStateRepo{}
		cfg := &config.Config{}
		svc := &OpenAIGatewayService{
			cfg:              cfg,
			httpUpstream:     upstream,
			accountRepo:      repo,
			rateLimitService: NewRateLimitService(repo, nil, cfg, nil, nil),
		}
		account := &Account{
			ID:       101,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":  "test-key",
				"base_url": "https://relay.example",
			},
		}

		res, err := svc.ForwardAlphaSearch(context.Background(), c, account, searchReqBody)
		require.NoError(t, err)
		require.Nil(t, res)
		require.Equal(t, http.StatusFailedDependency, rec.Code)
		require.JSONEq(t, spoofed424, rec.Body.String())
		require.Zero(t, repo.setErrorCalls)
	})
}

type closeTrackingReadCloser struct {
	io.Reader
	closed int
}

func (c *closeTrackingReadCloser) Close() error {
	c.closed++
	return nil
}

func TestForwardAlphaSearch_ClosesOriginalBodyOnSIWCFailover(t *testing.T) {
	searchReqBody := []byte(`{"id":"search-session","model":"gpt-6.3-astra","commands":{"search_query":[{"q":"latest news"}]}}`)
	cases := []struct {
		name    string
		account *Account
	}{
		{
			name: "direct_search",
			account: &Account{
				ID:       101,
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Credentials: map[string]any{
					"api_key":  "test-key",
					"base_url": "https://relay.example",
				},
			},
		},
		{
			name: "pat_responses_fallback",
			account: &Account{
				ID:       102,
				Platform: PlatformOpenAI,
				Type:     AccountTypeOAuth,
				Credentials: map[string]any{
					"access_token":       "at-test-token",
					"auth_mode":          OpenAIAuthModePersonalAccessToken,
					"chatgpt_account_id": "chatgpt-account",
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", bytes.NewReader(searchReqBody))

			origBody := &closeTrackingReadCloser{Reader: strings.NewReader(siwcSearchIncomplete424)}
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusFailedDependency,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       origBody,
			}}
			repo := &alphaSearchAccountStateRepo{}
			cfg := &config.Config{}
			svc := &OpenAIGatewayService{
				cfg:              cfg,
				httpUpstream:     upstream,
				accountRepo:      repo,
				rateLimitService: NewRateLimitService(repo, nil, cfg, nil, nil),
			}

			res, err := svc.ForwardAlphaSearch(context.Background(), c, tc.account, searchReqBody)
			require.Nil(t, res)
			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr)
			require.Equal(t, 1, origBody.closed, "original upstream response body must be closed even after NopCloser replacement")
		})
	}
}

func TestNormalizeOpenAISIWCClientErrorBody(t *testing.T) {
	// Standard envelope passes through untouched.
	standard := []byte(siwcAgentMessage400Body)
	require.Equal(t, standard, NormalizeOpenAISIWCClientErrorBody(standard, "subscription_sharing_unsupported_capability", "invalid_request_error"))

	// response.error envelope is normalized cleanly.
	wrapped := []byte(`{"response":{"error":{"code":"subscription_sharing_unsupported_capability","type":"invalid_request_error","param":"input","message":"SIWC response envelope"}}}`)
	normalized := NormalizeOpenAISIWCClientErrorBody(wrapped, "subscription_sharing_unsupported_capability", "invalid_request_error")
	require.JSONEq(t, `{"error":{"code":"subscription_sharing_unsupported_capability","type":"invalid_request_error","param":"input","message":"SIWC response envelope"}}`, string(normalized))
	require.Equal(t, "SIWC response envelope", ExtractOpenAISIWCUpstreamErrorMessage(wrapped))

	// detail envelope is normalized cleanly.
	detail := []byte(`{"detail":{"code":"siwc_search_incomplete","message":"SIWC detail envelope"}}`)
	normalizedDetail := NormalizeOpenAISIWCClientErrorBody(detail, "siwc_search_incomplete", "upstream_error")
	require.JSONEq(t, `{"error":{"code":"siwc_search_incomplete","type":"upstream_error","message":"SIWC detail envelope"}}`, string(normalizedDetail))
}
