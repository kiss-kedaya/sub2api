//go:build unit

package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIssue802_ResolveOpenAIUpstreamEndpointInboundResponses(t *testing.T) {
	gin.SetMode(gin.TestMode)

	probeFalseAuto := &service.Account{
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesSupported: false,
		},
	}
	forceChat := &service.Account{
		Platform: service.PlatformOpenAI,
		Type:     service.AccountTypeAPIKey,
		Extra: map[string]any{
			openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions),
		},
	}

	tests := []struct {
		name    string
		inbound string
		rawPath string
		account *service.Account
		result  *service.OpenAIForwardResult
		want    string
	}{
		{
			name:    "inbound responses probe-false auto stays /v1/responses",
			inbound: EndpointResponses,
			rawPath: "/v1/responses",
			account: probeFalseAuto,
			want:    EndpointResponses,
		},
		{
			name:    "inbound responses compact probe-false auto stays /v1/responses/compact",
			inbound: EndpointResponsesCompact,
			rawPath: "/v1/responses/compact",
			account: probeFalseAuto,
			want:    EndpointResponsesCompact,
		},
		{
			name:    "inbound responses input_tokens never falls back to chat",
			inbound: EndpointResponsesInputTokens,
			rawPath: "/v1/responses/input_tokens",
			account: forceChat,
			want:    EndpointResponsesInputTokens,
		},
		{
			name:    "inbound responses force_chat_completions resolves to chat",
			inbound: EndpointResponses,
			rawPath: "/v1/responses",
			account: forceChat,
			want:    EndpointChatCompletions,
		},
		{
			name:    "inbound chat completions probe-false auto still resolves to chat",
			inbound: EndpointChatCompletions,
			rawPath: "/v1/chat/completions",
			account: probeFalseAuto,
			want:    EndpointChatCompletions,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, tt.rawPath, nil)
			c.Set(ctxKeyInboundEndpoint, tt.inbound)
			require.Equal(t, tt.want, resolveOpenAIUpstreamEndpoint(c, tt.account, tt.result))
		})
	}
}

type issue802ResponsesUpstream struct {
	wire         string
	lastEndpoint string
}

func (u *issue802ResponsesUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.lastEndpoint = req.URL.Path
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_issue802_stream"}},
		Body:       io.NopCloser(strings.NewReader(u.wire)),
	}, nil
}

func (u *issue802ResponsesUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func TestIssue802_OpenAIResponsesMidstreamFailureSkipsUsageLogAndSuccessRecordsResponsesEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runRequest := func(t *testing.T, wire string) (*httptest.ResponseRecorder, []*service.UsageLog, []*service.UsageBillingCommand, string) {
		t.Helper()
		groupID := int64(8020)
		account := service.Account{
			ID: 8021, Name: "openai-passthrough-probe-false",
			Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
			Status: service.StatusActive, Schedulable: true, GroupIDs: []int64{groupID},
			Credentials: map[string]any{"api_key": "synthetic-test-credential", "base_url": "https://upstream.example"},
			Extra: map[string]any{
				openai_compat.ExtraKeyResponsesSupported: false,
				"openai_passthrough":                     true,
			},
		}
		cfg := &config.Config{RunMode: config.RunModeStandard}
		cfg.Default.RateMultiplier = 1
		cfg.Gateway.MaxAccountSwitches = 1
		cfg.Gateway.MaxLineSize = 1024 * 1024
		admission := *cfg
		admission.RunMode = config.RunModeSimple
		billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, &admission, nil)
		t.Cleanup(billingCache.Stop)
		usage := &openAIWSFirstRefusalUsageRepo{}
		ledger := &openAIWSFirstRefusalBillingRepo{}
		upstream := &issue802ResponsesUpstream{wire: wire}
		gateway := service.NewOpenAIGatewayService(
			&openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{account}},
			usage, ledger, nil, nil, nil, nil, cfg, nil, nil,
			service.NewBillingService(cfg, nil), nil, billingCache, upstream,
			&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
		)
		t.Cleanup(gateway.StopOpenAICodexTicketHarvester)
		h := NewOpenAIGatewayHandler(
			gateway, service.NewConcurrencyService(nil), billingCache,
			service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
			nil, nil, nil, nil, cfg,
		)
		key := &service.APIKey{
			ID: 55, UserID: 77, GroupID: &groupID,
			User:  &service.User{ID: 77, Balance: 100, Status: service.StatusActive},
			Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5.4","stream":true,"input":"hello"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set(ctxKeyInboundEndpoint, EndpointResponses)
		c.Set(string(middleware.ContextKeyAPIKey), key)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 77})
		h.Responses(c)
		return rec, usage.snapshot(), ledger.snapshot(), upstream.lastEndpoint
	}

	t.Run("midstream response.failed after response.in_progress usage skips usage_logs", func(t *testing.T) {
		wire := "event: response.created\n" +
			"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_802_fail\",\"status\":\"in_progress\"}}\n\n" +
			"event: response.in_progress\n" +
			"data: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"resp_802_fail\",\"status\":\"in_progress\",\"usage\":{\"input_tokens\":212510,\"output_tokens\":0}}}\n\n" +
			"event: response.output_item.added\n" +
			"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"rs_802\",\"type\":\"reasoning\",\"summary\":[]}}\n\n" +
			"event: response.reasoning_summary_text.delta\n" +
			"data: {\"type\":\"response.reasoning_summary_text.delta\",\"item_id\":\"rs_802\",\"output_index\":0,\"summary_index\":0,\"delta\":\"thinking...\"}\n\n" +
			"event: response.failed\n" +
			"data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_802_fail\",\"status\":\"failed\",\"error\":{\"message\":\"The service is temporarily unavailable. Please retry later.\"},\"usage\":{\"input_tokens\":212510,\"output_tokens\":0}}}\n\n"
		_, logs, commands, upstreamPath := runRequest(t, wire)
		require.Equal(t, "/v1/responses", upstreamPath)
		require.Empty(t, logs, "non_billable_upstream_request_error must not pollute usage_logs with 212510 input_tokens")
		require.Len(t, commands, 1)
		require.Equal(t, 212510, commands[0].InputTokens)
		require.Zero(t, commands[0].BalanceCost)
	})

	t.Run("successful passthrough records /v1/responses as usage_logs.upstream_endpoint", func(t *testing.T) {
		wire := "event: response.completed\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_802_ok\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}],\"usage\":{\"input_tokens\":120,\"output_tokens\":15}}}\n\n"
		_, logs, commands, upstreamPath := runRequest(t, wire)
		require.Equal(t, "/v1/responses", upstreamPath)
		require.Len(t, logs, 1)
		require.Len(t, commands, 1)
		require.NotNil(t, logs[0].UpstreamEndpoint)
		require.Equal(t, "/v1/responses", *logs[0].UpstreamEndpoint, "usage_logs.upstream_endpoint must reflect /v1/responses, not /v1/chat/completions")
	})
}
