//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

// #9264: GLM-5.4 / GLM-5.3-Flash allow native low reasoning effort.
func TestBatchD_GLMThreeTierForcedThinkingModels(t *testing.T) {
	for _, model := range []string{"glm-5.3", "glm-5.3-flash", "glm-5.3-flashx", "glm-5.4", "GLM-5.4-Turbo"} {
		require.True(t, isGLMThreeTierForcedThinkingModel(model), "expected %s to support 3-tier thinking", model)
		body := []byte(`{"model":"` + model + `","reasoning_effort":"LOW","messages":[]}`)
		rewritten, changed := NormalizeGLMOpenAIReasoningEffort(body, model)
		require.True(t, changed)
		require.Contains(t, string(rewritten), `"low"`)
	}
	require.False(t, isGLMThreeTierForcedThinkingModel("glm-5.2"))
}

// #9255: Grok [input_too_large] maps to context_length_exceeded and forwards X-Grok-Context-Window.
func TestBatchD_GrokInputTooLargeMapping(t *testing.T) {
	body := []byte(`{"code":"invalid-argument","error":"Failed to start sampling: [input_too_large] The prompt is too long for this model's context window (612345 tokens > 500000 tokens)"}`)
	exceeded, ok := detectGrokContextLengthExceeded(http.StatusBadRequest, body)
	require.True(t, ok)
	require.Equal(t, int64(500000), exceeded.Window)
	require.Contains(t, exceeded.Message, "612345 tokens > 500000 tokens")

	// Prefer explicit upstream X-Grok-Context-Window header over body number.
	hdr := http.Header{grokContextWindowHeader: []string{"256000"}}
	require.Equal(t, int64(256000), grokContextWindowForClient(hdr, exceeded.Window))
	require.Equal(t, int64(500000), grokContextWindowForClient(nil, exceeded.Window))

	// Generic invalid-argument without [input_too_large] must not match.
	_, ok = detectGrokContextLengthExceeded(http.StatusBadRequest, []byte(`{"code":"invalid-argument","error":"bad temperature"}`))
	require.False(t, ok)
}

type batchDBedrockRepo struct {
	AccountRepository
	modelRateLimits []string
	setErrorCalls   int
}

func (r *batchDBedrockRepo) SetModelRateLimit(_ context.Context, _ int64, scope string, _ time.Time, _ ...string) error {
	r.modelRateLimits = append(r.modelRateLimits, scope)
	return nil
}

func (r *batchDBedrockRepo) SetError(context.Context, int64, string) error {
	r.setErrorCalls++
	return nil
}

// #8675: Bedrock 429 throttles only the target model; blocked/use-case disables account; content filter detected.
func TestBatchD_BedrockErrorIsolation(t *testing.T) {
	repo := &batchDBedrockRepo{}
	rl := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	acc := &Account{ID: 501, Platform: PlatformAnthropic, Type: AccountTypeBedrock}

	handled, disable := rl.handleBedrockUpstreamError(context.Background(), acc, http.StatusTooManyRequests, "ThrottlingException", "claude-sonnet-4-6")
	require.True(t, handled)
	require.False(t, disable)
	require.Equal(t, []string{"claude-sonnet-4-6"}, repo.modelRateLimits)
	require.Zero(t, repo.setErrorCalls)

	handled, disable = rl.handleBedrockUpstreamError(context.Background(), acc, http.StatusBadRequest, "Operation not allowed.", "claude-sonnet-4-6")
	require.True(t, handled)
	require.True(t, disable)
	require.Equal(t, 1, repo.setErrorCalls)

	handled, disable = rl.handleBedrockUpstreamError(context.Background(), acc, http.StatusNotFound, "Model use case details have not been submitted for this account", "claude-sonnet-4-6")
	require.True(t, handled)
	require.True(t, disable)
	require.Equal(t, 2, repo.setErrorCalls)

	require.True(t, isBedrockContentFilterError(http.StatusInternalServerError, []byte(`{"message":"Output blocked by content filtering policy"}`)))
	require.False(t, isBedrockContentFilterError(http.StatusBadRequest, []byte(`{"message":"Output blocked by content filtering policy"}`)))
}

// #9160: Antigravity platform pricing list includes default-mapped Gemini models.
func TestBatchD_PricingServiceListModelNamesForAntigravity(t *testing.T) {
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"claude-sonnet-4-6": {LiteLLMProvider: "anthropic"},
			"gemini-3-flash":    {LiteLLMProvider: "google"},
			"gpt-5.4":           {LiteLLMProvider: "openai"},
		},
	}
	models := ps.ListModelNamesForPlatform(PlatformAntigravity, "anthropic")
	require.Contains(t, models, "claude-sonnet-4-6")
	require.Contains(t, models, "gemini-3-flash")
	require.NotContains(t, models, "gpt-5.4")
}

// #9205: Manual OpenAI quota reset picks the earliest-expiring reset credit.
func TestBatchD_EarliestOpenAIResetCreditID(t *testing.T) {
	two := 2
	details := &openAIRateLimitResetCreditDetails{
		AvailableCreditCount: 2,
		AvailableCount:       &two,
		AutoResetCandidates: []openAIAutoResetCreditCandidate{
			{ID: "cred-late", ExpiresAt: "2026-12-20T00:00:00Z"},
			{ID: "cred-early", ExpiresAt: "2026-12-10T00:00:00Z"},
		},
	}
	require.Equal(t, "cred-early", earliestOpenAIResetCreditID(details))

	// Incomplete candidate list falls back to empty string (untargeted reset).
	three := 3
	details.AvailableCount = &three
	require.Empty(t, earliestOpenAIResetCreditID(details))
}

// #8747: ChannelMonitorQuotaFetcher keeps snapshot healthy/degraded accurately and avoids false alarm on OpenAI quota_refresh_failed.
type batchDMonitorUsageStub struct {
	usage *UsageInfo
}

func (s batchDMonitorUsageStub) GetUsageForAccount(context.Context, *Account, ...bool) (*UsageInfo, error) {
	return s.usage, nil
}

type batchDMonitorAccountStub struct {
	account *Account
}

func (s batchDMonitorAccountStub) GetByID(context.Context, int64) (*Account, error) {
	return s.account, nil
}

func TestBatchD_ChannelMonitorQuotaRefreshFailedDoesNotTriggerFalseAlert(t *testing.T) {
	f := &ChannelMonitorQuotaFetcher{
		usage: batchDMonitorUsageStub{usage: &UsageInfo{
			Source:    "passive",
			ErrorCode: errorCodeQuotaRefreshFailed,
			Error:     "Unable to refresh OpenAI quota",
			FiveHour:  &UsageProgress{Utilization: 25},
		}},
		accounts: batchDMonitorAccountStub{account: &Account{
			ID:       502,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Status:   StatusActive,
		}},
		cache: make(map[int64]monitorQuotaCacheEntry),
	}
	snap := f.Fetch(context.Background(), 502)
	require.NotNil(t, snap)
	require.True(t, snap.Success, "cached OpenAI quota refresh failure must not flip channel monitor to failed")
}
