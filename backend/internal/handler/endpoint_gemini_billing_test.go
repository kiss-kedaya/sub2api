package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type geminiBridgeUsageRepo struct {
	service.UsageLogRepository
	last *service.UsageLog
}

func TestGeminiBridgeUpstreamEndpointUsesActualProtocol(t *testing.T) {
	for _, endpoint := range []string{EndpointChatCompletions, EndpointResponses} {
		c, _ := gin.CreateTestContext(nil)
		service.SetActualOpenAIUpstreamEndpoint(c, endpoint)
		require.Equal(t, endpoint, GetUpstreamEndpoint(c, service.PlatformGemini))
	}
}

func (r *geminiBridgeUsageRepo) Create(_ context.Context, log *service.UsageLog) (bool, error) {
	r.last = log
	return true, nil
}

type geminiBridgeBillingRepo struct {
	service.UsageBillingRepository
	last *service.UsageBillingCommand
}

func (r *geminiBridgeBillingRepo) Apply(_ context.Context, cmd *service.UsageBillingCommand) (*service.UsageBillingApplyResult, error) {
	r.last = cmd
	return &service.UsageBillingApplyResult{Applied: true}, nil
}

func TestGeminiBridgeGatewayBillingUsesExclusiveInputBuckets(t *testing.T) {
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	billing := service.NewBillingService(cfg, nil)
	logs, repo := &geminiBridgeUsageRepo{}, &geminiBridgeBillingRepo{}
	gateway := service.NewGatewayService(nil, nil, logs, repo, nil, nil, nil, nil, cfg,
		nil, nil, billing, nil, &service.BillingCacheService{}, nil, nil, &service.DeferredService{},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	upstream := &service.OpenAIForwardResult{RequestID: "gemini-bridge-billing", Model: "gpt-5.1",
		Usage: service.OpenAIUsage{InputTokens: 1000, CacheReadInputTokens: 600, CacheCreationInputTokens: 100, OutputTokens: 50}}
	original := *upstream
	converted := openAIForwardResultAsGateway(upstream)
	require.NoError(t, gateway.RecordUsage(context.Background(), &service.RecordUsageInput{
		Result: converted, APIKey: &service.APIKey{ID: 7}, User: &service.User{ID: 42},
		Account: &service.Account{ID: 9, Platform: service.PlatformGemini},
	}))
	expected, err := billing.CalculateCost("gpt-5.1", service.UsageTokens{
		InputTokens: 300, CacheReadTokens: 600, CacheCreationTokens: 100, OutputTokens: 50,
	}, 1)
	require.NoError(t, err)
	require.NotNil(t, logs.last)
	require.NotNil(t, repo.last)
	require.Equal(t, 300, logs.last.InputTokens)
	require.Equal(t, 600, logs.last.CacheReadTokens)
	require.Equal(t, 100, logs.last.CacheCreationTokens)
	require.InDelta(t, expected.ActualCost, logs.last.ActualCost, 1e-12)
	require.InDelta(t, expected.ActualCost, repo.last.BalanceCost, 1e-12)
	require.Equal(t, original, *upstream, "dedicated OpenAI billing must still receive total input")
}

func TestGeminiBridgeCacheCreationSplitBilling(t *testing.T) {
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	logs, repo := &geminiBridgeUsageRepo{}, &geminiBridgeBillingRepo{}
	billing := service.NewBillingService(cfg, nil)
	gateway := service.NewGatewayService(nil, nil, logs, repo, nil, nil, nil, nil, cfg,
		nil, nil, billing, nil, &service.BillingCacheService{}, nil, nil, &service.DeferredService{},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	upstream := &service.OpenAIForwardResult{Model: "claude-sonnet-5-5", Usage: service.OpenAIUsage{
		InputTokens: 1000, OutputTokens: 10, CacheCreationInputTokens: 200, CacheCreation5mTokens: 80, CacheCreation1hTokens: 120,
	}}
	converted := openAIForwardResultAsGateway(upstream)
	require.NoError(t, gateway.RecordUsage(context.Background(), &service.RecordUsageInput{
		Result: converted, APIKey: &service.APIKey{ID: 2}, User: &service.User{ID: 1},
		Account: &service.Account{ID: 3, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey},
	}))
	want, err := billing.CalculateCost("claude-sonnet-5-5", service.UsageTokens{
		InputTokens: 800, OutputTokens: 10, CacheCreationTokens: 200, CacheCreation5mTokens: 80, CacheCreation1hTokens: 120,
	}, 1)
	require.NoError(t, err)
	require.NotNil(t, logs.last)
	t.Logf("bridge cache cost=%.8f expected=%.8f", logs.last.CacheCreationCost, want.CacheCreationCost)
	require.InDelta(t, want.CacheCreationCost, logs.last.CacheCreationCost, 1e-12)
	require.Equal(t, 80, logs.last.CacheCreation5mTokens)
	require.Equal(t, 120, logs.last.CacheCreation1hTokens)
}

func TestGeminiBridgeCacheCreationSplitAuthoritativeZero(t *testing.T) {
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	logs, repo := &geminiBridgeUsageRepo{}, &geminiBridgeBillingRepo{}
	gateway := service.NewGatewayService(nil, nil, logs, repo, nil, nil, nil, nil, cfg,
		nil, nil, service.NewBillingService(cfg, nil), nil, &service.BillingCacheService{}, nil, nil, &service.DeferredService{},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	converted := openAIForwardResultAsGateway(&service.OpenAIForwardResult{
		Model: "claude-sonnet-5-5", Usage: service.OpenAIUsage{InputTokens: 1000, OutputTokens: 10, CacheCreation1hTokens: 200},
	})
	require.NoError(t, gateway.RecordUsage(context.Background(), &service.RecordUsageInput{
		Result: converted, APIKey: &service.APIKey{ID: 2}, User: &service.User{ID: 1},
		Account: &service.Account{ID: 3, Platform: service.PlatformGemini, Type: service.AccountTypeAPIKey},
	}))
	require.NotNil(t, logs.last)
	require.Zero(t, logs.last.CacheCreationCost, "the bridge must not turn a zero OpenAI aggregate into a 1h charge")
	require.Zero(t, logs.last.CacheCreation1hTokens)
}

func TestGeminiBridgeGatewayConversionPreservesMetadataAndClampsInput(t *testing.T) {
	require.Nil(t, openAIForwardResultAsGateway(nil))
	headers := http.Header{"X-Request-Id": {"upstream-id"}}
	effort := "high"
	result := openAIForwardResultAsGateway(&service.OpenAIForwardResult{
		Usage:           service.OpenAIUsage{InputTokens: 5, CacheReadInputTokens: 6, CacheCreationInputTokens: 2, OutputTokens: 8, ImageOutputTokens: 3},
		UpstreamHeaders: headers, RequestedReasoningEffort: &effort, SearchCount: 2,
		AudioUsage: &service.AudioUsage{Mode: "tts", DurationOrUnits: 1},
	})
	require.Equal(t, service.ClaudeUsage{CacheReadInputTokens: 6, CacheCreationInputTokens: 2, OutputTokens: 8, ImageOutputTokens: 3}, result.Usage)
	require.Equal(t, headers, result.UpstreamHeaders)
	require.Equal(t, &effort, result.RequestedReasoningEffort)
	require.Equal(t, 2, result.SearchCount)
	require.Equal(t, 1.0, result.AudioUsage.DurationOrUnits)
}

// A cache read estimated from the request body (no usage frame arrived) must keep its
// mark through the conversion, or a model without a cache read price would bill that
// share as free instead of at the input price.
func TestGeminiBridgeGatewayConversionKeepsEstimatedCacheReadMark(t *testing.T) {
	estimated := openAIForwardResultAsGateway(&service.OpenAIForwardResult{
		Usage: service.OpenAIUsage{InputTokens: 100, CacheReadInputTokens: 95, CacheReadEstimated: true},
	})
	require.True(t, estimated.Usage.CacheReadEstimated)
	require.Equal(t, 5, estimated.Usage.InputTokens)
	require.Equal(t, 95, estimated.Usage.CacheReadInputTokens)

	reported := openAIForwardResultAsGateway(&service.OpenAIForwardResult{
		Usage: service.OpenAIUsage{InputTokens: 100, CacheReadInputTokens: 95},
	})
	require.False(t, reported.Usage.CacheReadEstimated, "a reported cache read is never marked as estimated")
}

func TestGeminiBridgeGatewayNonBillableFlagPreservesUsage(t *testing.T) {
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	logs, repo := &geminiBridgeUsageRepo{}, &geminiBridgeBillingRepo{}
	gateway := service.NewGatewayService(nil, nil, logs, repo, nil, nil, nil, nil, cfg,
		nil, nil, service.NewBillingService(cfg, nil), nil, &service.BillingCacheService{}, nil, nil, &service.DeferredService{},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	upstream := &service.OpenAIForwardResult{RequestID: "gemini-rejected-request", Model: "gpt-5.1",
		Usage: service.OpenAIUsage{InputTokens: 1000}, NonBillableUpstreamError: true}
	converted := openAIForwardResultAsGateway(upstream)
	require.True(t, converted.NonBillableUpstreamError)
	require.NoError(t, gateway.RecordUsage(context.Background(), &service.RecordUsageInput{
		Result: converted, APIKey: &service.APIKey{ID: 7}, User: &service.User{ID: 42},
		Account: &service.Account{ID: 9, Platform: service.PlatformGemini},
	}))
	require.Nil(t, logs.last, "non-billable upstream errors must not pollute usage_logs")
	require.NotNil(t, repo.last)
	require.Equal(t, 1000, repo.last.InputTokens)
	require.Zero(t, repo.last.OutputTokens)
	require.Zero(t, repo.last.BalanceCost)
	require.Equal(t, 1000, converted.Usage.InputTokens)
	require.Equal(t, 1000, upstream.Usage.InputTokens)
}

func TestGeminiBridgeGatewayConversionPreservesRefusalOverUpstreamZeroOutput(t *testing.T) {
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	logs, repo := &geminiBridgeUsageRepo{}, &geminiBridgeBillingRepo{}
	gateway := service.NewGatewayService(nil, nil, logs, repo, nil, nil, nil, nil, cfg,
		nil, nil, service.NewBillingService(cfg, nil), nil, &service.BillingCacheService{}, nil, nil, &service.DeferredService{},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	headers := http.Header{"X-Oneapi-Request-Id": {"oneapi-refusal-bridge-1"}}
	upstream := &service.OpenAIForwardResult{
		RequestID:       "gemini-anthropic-refusal",
		UpstreamHeaders: headers,
		Model:           "claude-sonnet-4",
		Usage: service.OpenAIUsage{
			InputTokens:  500,
			OutputTokens: 0,
			Refusal:      true,
		},
	}
	converted := openAIForwardResultAsGateway(upstream)
	require.True(t, converted.Usage.Refusal, "Refusal 必须在桥接转换后保留，防止 type=6 被 type=7 覆盖")
	require.Equal(t, headers, converted.UpstreamHeaders)

	account := &service.Account{
		ID:       9,
		Platform: service.PlatformGemini,
		Type:     service.AccountTypeAPIKey,
		Extra:    map[string]any{service.AccountExtraUpstreamRequestIDHeader: "X-Oneapi-Request-Id"},
	}
	require.NoError(t, gateway.RecordUsage(context.Background(), &service.RecordUsageInput{
		Result:  converted,
		APIKey:  &service.APIKey{ID: 7},
		User:    &service.User{ID: 42},
		Account: account,
	}))
	require.NotNil(t, logs.last)
	require.Equal(t, service.RequestTypeClaudeRefusal, logs.last.RequestType, "拒答优先级必须高于上游零输出")
	require.NotNil(t, logs.last.UpstreamRequestID)
	require.Equal(t, "oneapi-refusal-bridge-1", *logs.last.UpstreamRequestID)
}
