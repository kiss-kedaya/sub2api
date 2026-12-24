//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestV2458_GPT63Batch1AndIssue9379(t *testing.T) {
	t.Run("supportsOpenAIReasoningEffortMax covers all GPT-6 via isOpenAIGPT6Model without global default flip", func(t *testing.T) {
		for _, m := range []string{
			"gpt-6.3-astra",
			"gpt-6.3-astra-2026-12-11",
			"gpt-6.2-sol",
			"gpt-6.2-astra",
			"gpt-6.1-sol",
			"gpt-6.1-terra",
			"gpt-6-astra",
			"minimax-m4",
			"deepseek-v4.1-flash",
		} {
			require.True(t, supportsOpenAIReasoningEffortMax(m), m)
			require.Equal(t, "max", normalizeOpenAIReasoningEffortForModel("max", m), m)
		}
		for _, m := range []string{"gpt-5.4", "gpt-5.2", "gpt-4o", "o3"} {
			require.False(t, supportsOpenAIReasoningEffortMax(m), m)
			require.Equal(t, "xhigh", normalizeOpenAIReasoningEffortForModel("max", m), m)
		}
	})

	t.Run("normalizeGPT63ResponsesRequest validates effort and strips sampling params", func(t *testing.T) {
		for _, badEffort := range []string{"none", "minimal"} {
			body := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"` + badEffort + `"}}`)
			_, err := normalizeGPT63ResponsesRequest(body, "gpt-6.3-astra")
			require.Error(t, err, badEffort)
		}

		raw := []byte(`{"model":"gpt-6.3-astra-2026-12-11","reasoning":{"effort":"high"},"temperature":0.7,"top_p":0.9,"logprobs":true,"top_logprobs":5,"include":["reasoning.encrypted_content","message.output_text.logprobs"]}`)
		out, err := normalizeGPT63ResponsesRequest(raw, "gpt-6.3-astra-2026-12-11")
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(out, "temperature").Exists())
		require.False(t, gjson.GetBytes(out, "top_p").Exists())
		require.False(t, gjson.GetBytes(out, "logprobs").Exists())
		require.False(t, gjson.GetBytes(out, "top_logprobs").Exists())
		require.Equal(t, []string{"reasoning.encrypted_content"}, func() []string {
			var res []string
			for _, item := range gjson.GetBytes(out, "include").Array() {
				res = append(res, item.String())
			}
			return res
		}())
	})

	t.Run("compat model normalization preserves dated snapshot and strips effort suffixes", func(t *testing.T) {
		require.Equal(t, "gpt-6.3-astra-2026-12-11", NormalizeOpenAICompatRequestedModel("gpt-6.3-astra-2026-12-11"))
		require.Equal(t, "gpt-6.3-astra-2026-12-11", NormalizeOpenAICompatRequestedModel("openai/gpt-6.3-astra-2026-12-11"))
		require.Equal(t, "gpt-6.3-astra", NormalizeOpenAICompatRequestedModel("gpt-6.3-astra-max"))
		require.Equal(t, "gpt-6.3-astra", NormalizeOpenAICompatRequestedModel("gpt-6.3-astra-openai-compact"))
		require.Equal(t, "gpt-6.3-astra-2026-12-11", normalizeOpenAIModelForUpstream(nil, "gpt-6.3-astra-2026-12-11"))
		require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-6.3-astra"))
		require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-6.3-astra-2026-12-11"))
		require.True(t, shouldAutoInjectPromptCacheKeyForCompat("gpt-6.2-sol"))
	})

	t.Run("AnthropicToResponses preserves max effort and strips sampling for GPT-6.2/6.3", func(t *testing.T) {
		temp := 0.5
		topP := 0.9
		for _, model := range []string{"gpt-6.3-astra", "openai/gpt-6.3-astra-2026-12-11", "gpt-6.2-sol"} {
			resp, err := apicompat.AnthropicToResponses(&apicompat.AnthropicRequest{
				Model:       model,
				MaxTokens:   1024,
				Temperature: &temp,
				TopP:        &topP,
				OutputConfig: &apicompat.AnthropicOutputConfig{
					Effort: "max",
				},
				Messages: []apicompat.AnthropicMessage{
					{Role: "user", Content: json.RawMessage(`"hello"`)},
				},
			})
			require.NoError(t, err, model)
			require.Equal(t, "max", resp.Reasoning.Effort, model)
			require.Nil(t, resp.Temperature, model)
			require.Nil(t, resp.TopP, model)
		}

		_, err := apicompat.AnthropicToResponses(&apicompat.AnthropicRequest{
			Model:    "gpt-6.3-astra",
			Thinking: &apicompat.AnthropicThinking{Type: "disabled"},
			Messages: []apicompat.AnthropicMessage{
				{Role: "user", Content: json.RawMessage(`"hello"`)},
			},
		})
		require.Error(t, err)
	})

	t.Run("Codex metadata, persistent reasoning level, and CacheCreationPriceExplicit", func(t *testing.T) {
		require.Contains(t, apiKeyCodexModelsWithoutResponsesLite, "gpt-6.3-astra")
		require.Equal(t, "Keep working on long-running tasks", configuredCodexReasoningLevelDescription("persistent"))
		require.Equal(t, "persistent", normalizeReasoningLevel("persistent"))
		require.False(t, openAIModelSupportsUltrafast("gpt-6.3-astra"))

		ps := &PricingService{
			pricingData: map[string]*LiteLLMModelPricing{
				"gpt-6.3-astra": {
					InputCostPerToken:                   8e-6,
					OutputCostPerToken:                  40e-6,
					CacheCreationInputTokenCost:         10e-6,
					CacheCreationInputTokenCostExplicit: true,
					CacheReadInputTokenCost:             0.4e-6,
					LiteLLMProvider:                     "openai",
				},
				"gpt-6.2-sol": {
					InputCostPerToken:                   1e-6,
					OutputCostPerToken:                  5e-6,
					CacheCreationInputTokenCost:         1.25e-6,
					CacheCreationInputTokenCostExplicit: true,
					CacheReadInputTokenCost:             0.05e-6,
					LiteLLMProvider:                     "openai",
				},
			},
		}
		bs := NewBillingService(nil, ps)
		for _, model := range []string{"gpt-6.3-astra", "gpt-6.3-astra-2026-12-11", "gpt-6.2-sol"} {
			p, err := bs.GetModelPricing(model)
			require.NoError(t, err, model)
			require.True(t, p.CacheCreationPriceExplicit, model)
		}
		require.NotNil(t, ps.matchOpenAIModel("gpt-6.3-astra-2026-12-11"))
		require.Equal(t, "gpt-6.3-astra", openai.GPT63ModelID("gpt-6.3-astra-2026-12-11"))
	})
}

func TestIssue1056_DomesticOfficialPricingOrderingAndRates(t *testing.T) {
	cases := []struct {
		model     string
		vendor    string
		inMTok    float64
		outMTok   float64
		cacheMTok float64
	}{
		// Zhipu GLM (specific before coarse)
		{model: "glm-5.3-flashx", vendor: "zhipu", inMTok: 2.0, outMTok: 7.0, cacheMTok: 0.5},
		{model: "glm-5.3-flash", vendor: "zhipu", inMTok: 0.8, outMTok: 2.8, cacheMTok: 0.23},
		{model: "glm-5.1", vendor: "zhipu", inMTok: 8.0, outMTok: 28.0, cacheMTok: 2.0},
		{model: "glm-5.2", vendor: "zhipu", inMTok: 8.0, outMTok: 28.0, cacheMTok: 2.0},
		{model: "glm-5.3", vendor: "zhipu", inMTok: 8.0, outMTok: 28.0, cacheMTok: 2.0},
		{model: "glm-5.4", vendor: "zhipu", inMTok: 8.0, outMTok: 28.0, cacheMTok: 2.0},
		{model: "glm-5", vendor: "zhipu", inMTok: 4.0, outMTok: 18.0, cacheMTok: 1.0},
		// Kimi / Moonshot
		{model: "kimi-k3", vendor: "kimi", inMTok: 20.0, outMTok: 100.0, cacheMTok: 2.0},
		{model: "kimi-k2.7-code", vendor: "kimi", inMTok: 6.5, outMTok: 27.0, cacheMTok: 1.3},
		{model: "kimi-k2.6", vendor: "kimi", inMTok: 6.5, outMTok: 27.0, cacheMTok: 1.1},
		{model: "kimi-for-coding", vendor: "kimi", inMTok: 6.5, outMTok: 27.0, cacheMTok: 1.1},
		{model: "kimi-k2.5", vendor: "kimi", inMTok: 4.0, outMTok: 21.0, cacheMTok: 0.7},
		{model: "kimi-k2-0905-preview", vendor: "kimi", inMTok: 4.0, outMTok: 16.0, cacheMTok: 1.0},
		// MiniMax
		{model: "minimax-m4", vendor: "minimax", inMTok: 5.0, outMTok: 20.0, cacheMTok: 0.30},
		{model: "minimax-m3.1-flash", vendor: "minimax", inMTok: 1.0, outMTok: 4.0, cacheMTok: 0.10},
		{model: "minimax-m3", vendor: "minimax", inMTok: 4.2, outMTok: 16.8, cacheMTok: 0.84},
		{model: "minimax-m2.7-highspeed", vendor: "minimax", inMTok: 4.2, outMTok: 16.8, cacheMTok: 0.84},
		{model: "minimax-m2.5", vendor: "minimax", inMTok: 2.1, outMTok: 8.4, cacheMTok: 0.42},
		// DeepSeek Flash (off-peak CNY base: ¥1.0 / ¥4.0 / ¥0.02 + 2.0x weekday peak -> ¥2.0 / ¥8.0 / ¥0.04)
		{model: "deepseek-flash", vendor: "deepseek", inMTok: 1.0, outMTok: 4.0, cacheMTok: 0.02},
		{model: "deepseek-v4-flash", vendor: "deepseek", inMTok: 1.0, outMTok: 4.0, cacheMTok: 0.02},
		{model: "deepseek-v4.1-flash", vendor: "deepseek", inMTok: 1.0, outMTok: 4.0, cacheMTok: 0.02},
		{model: "deepseek-v4.1-flash-1214", vendor: "deepseek", inMTok: 1.0, outMTok: 4.0, cacheMTok: 0.02},
		{model: "deepseek-v4-flash-0731", vendor: "deepseek", inMTok: 1.0, outMTok: 4.0, cacheMTok: 0.02},
		{model: "deepseek-v4-flash-vision", vendor: "deepseek", inMTok: 1.0, outMTok: 4.0, cacheMTok: 0.02},
		// DeepSeek Pro (off-peak CNY base: ¥4.5 / ¥13.5 / ¥0.15 + 2.0x weekday peak)
		{model: "deepseek-v4-pro", vendor: "deepseek", inMTok: 4.5, outMTok: 13.5, cacheMTok: 0.15},
		{model: "deepseek-v4-pro-0813", vendor: "deepseek", inMTok: 4.5, outMTok: 13.5, cacheMTok: 0.15},
		// DeepSeek non-Flash legacy/other branches remain unchanged
		{model: "deepseek-reasoner", vendor: "deepseek", inMTok: 4.0, outMTok: 16.0, cacheMTok: 1.0},
		{model: "deepseek-r1", vendor: "deepseek", inMTok: 4.0, outMTok: 16.0, cacheMTok: 1.0},
		{model: "deepseek-chat", vendor: "deepseek", inMTok: 2.0, outMTok: 8.0, cacheMTok: 0.2},
		{model: "deepseek-v3", vendor: "deepseek", inMTok: 2.0, outMTok: 8.0, cacheMTok: 0.2},
		{model: "deepseek-coder", vendor: "deepseek", inMTok: 1.5, outMTok: 4.5, cacheMTok: 0.05},
	}

	for _, tc := range cases {
		spec, ok := LookupDomesticOfficialPricing(tc.model)
		require.True(t, ok, tc.model)
		require.NotNil(t, spec, tc.model)
		require.Equal(t, tc.vendor, spec.Vendor, tc.model)
		require.Equal(t, PricingCurrencyCNY, spec.Currency, tc.model)
		require.NotNil(t, spec.InputPrice, tc.model)
		require.NotNil(t, spec.OutputPrice, tc.model)
		require.NotNil(t, spec.CacheReadPrice, tc.model)
		require.Nil(t, spec.CacheWritePrice, tc.model)
		require.InDelta(t, tc.inMTok*1e-6, *spec.InputPrice, 1e-12, tc.model)
		require.InDelta(t, tc.outMTok*1e-6, *spec.OutputPrice, 1e-12, tc.model)
		require.InDelta(t, tc.cacheMTok*1e-6, *spec.CacheReadPrice, 1e-12, tc.model)
		if tc.vendor == PlatformDeepseek {
			require.NotNil(t, spec.OfficialTimePricing, tc.model)
			require.Equal(t, "Asia/Shanghai", spec.OfficialTimePricing.Timezone, tc.model)
			require.True(t, spec.OfficialTimePricing.WeekdaysOnly, tc.model)
			require.Len(t, spec.OfficialTimePricing.Periods, 2, tc.model)
			for _, period := range spec.OfficialTimePricing.Periods {
				require.InDelta(t, 2.0, period.Multiplier, 1e-12, tc.model)
			}
		}
	}

	// k3.1-pro* is USD-priced and must NOT be in the CNY catalog.
	_, ok := LookupDomesticOfficialPricing("k3.1-pro")
	require.False(t, ok)

	// Unrelated models containing "deepseek-flash" without a slash boundary must not match.
	_, ok = LookupDomesticOfficialPricing("not-deepseek-flash")
	require.False(t, ok)
	// Non-Flash deepseek-* names sharing a prefix without delimiter must not be captured by Flash.
	flashXSpec, ok := LookupDomesticOfficialPricing("deepseek-flashx")
	require.True(t, ok)
	require.InDelta(t, 1.5e-6, *flashXSpec.InputPrice, 1e-12)
}

func TestIssue1056_ChannelSupportedModelsConvertsCNYToBalanceUnits(t *testing.T) {
	rate := 7.14
	inCNY := 7.14e-6
	outCNY := 14.28e-6
	usdIn := 3e-6

	ch := &Channel{
		DomesticCNYExchangeRate: &rate,
		ModelPricing: []ChannelModelPricing{
			{
				ID:              1,
				Platform:        PlatformZhipu,
				Models:          []string{"glm-5.3"},
				BillingMode:     BillingModeToken,
				PricingCurrency: PricingCurrencyCNY,
				InputPrice:      &inCNY,
				OutputPrice:     &outCNY,
			},
			{
				ID:              2,
				Platform:        PlatformAnthropic,
				Models:          []string{"claude-opus-4-6"},
				BillingMode:     BillingModeToken,
				PricingCurrency: PricingCurrencyUSD,
				InputPrice:      &usdIn,
			},
		},
	}

	supported := ch.SupportedModels()
	require.Len(t, supported, 2)

	byName := make(map[string]SupportedModel, len(supported))
	for _, m := range supported {
		byName[m.Name] = m
	}

	glm := byName["glm-5.3"]
	require.NotNil(t, glm.Pricing)
	require.Equal(t, PricingCurrencyUSD, glm.Pricing.PricingCurrency)
	require.Nil(t, glm.Pricing.CNYExchangeRate)
	require.InDelta(t, 1.0e-6, *glm.Pricing.InputPrice, 1e-12)
	require.InDelta(t, 2.0e-6, *glm.Pricing.OutputPrice, 1e-12)

	claudeModel := byName["claude-opus-4-6"]
	require.NotNil(t, claudeModel.Pricing)
	require.Equal(t, PricingCurrencyUSD, claudeModel.Pricing.PricingCurrency)
	require.InDelta(t, 3e-6, *claudeModel.Pricing.InputPrice, 1e-12)
}

// --- Issue #1055 + #1056 ChannelService test doubles ---

type v2458ChannelRepoStub struct {
	mu                sync.Mutex
	channels          map[int64]*Channel
	groupToChannel    map[int64]int64
	groupPlatforms    map[int64]string
	nextPricingID     int64
	createdPricings   []ChannelModelPricing
	createPricingHook func(*ChannelModelPricing) error
}

func newV2458ChannelRepoStub() *v2458ChannelRepoStub {
	return &v2458ChannelRepoStub{
		channels:       make(map[int64]*Channel),
		groupToChannel: make(map[int64]int64),
		groupPlatforms: make(map[int64]string),
		nextPricingID:  1000,
	}
}

func (r *v2458ChannelRepoStub) addChannel(ch *Channel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := ch.Clone()
	r.channels[cp.ID] = cp
	for _, gid := range cp.GroupIDs {
		r.groupToChannel[gid] = cp.ID
	}
}

func (r *v2458ChannelRepoStub) Create(_ context.Context, ch *Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch.ID == 0 {
		ch.ID = int64(len(r.channels) + 1)
	}
	cp := ch.Clone()
	r.channels[cp.ID] = cp
	for _, gid := range cp.GroupIDs {
		r.groupToChannel[gid] = cp.ID
	}
	return nil
}

func (r *v2458ChannelRepoStub) GetByID(_ context.Context, id int64) (*Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok {
		return nil, ErrChannelNotFound
	}
	return ch.Clone(), nil
}

func (r *v2458ChannelRepoStub) GetByIDForScope(_ context.Context, id int64, subsiteID *int64) (*Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok || !channelSubsiteIDEqual(ch.SubsiteID, subsiteID) {
		return nil, ErrChannelNotFound
	}
	return ch.Clone(), nil
}

func (r *v2458ChannelRepoStub) ListByScope(_ context.Context, subsiteID *int64, _ pagination.PaginationParams, _, _ string) ([]Channel, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Channel, 0)
	for _, ch := range r.channels {
		if channelSubsiteIDEqual(ch.SubsiteID, subsiteID) {
			out = append(out, *ch.Clone())
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out))}, nil
}

func (r *v2458ChannelRepoStub) ExistsByNameInScope(_ context.Context, subsiteID *int64, name string, excludeID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.channels {
		if ch.ID != excludeID && channelSubsiteIDEqual(ch.SubsiteID, subsiteID) && ch.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *v2458ChannelRepoStub) UpdateStatusForScope(_ context.Context, id int64, subsiteID *int64, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok || !channelSubsiteIDEqual(ch.SubsiteID, subsiteID) {
		return ErrChannelNotFound
	}
	ch.Status = status
	return nil
}

func (r *v2458ChannelRepoStub) DeleteForScope(_ context.Context, id int64, subsiteID *int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[id]
	if !ok || !channelSubsiteIDEqual(ch.SubsiteID, subsiteID) {
		return ErrChannelNotFound
	}
	delete(r.channels, id)
	return nil
}

func (r *v2458ChannelRepoStub) Update(_ context.Context, ch *Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.channels[ch.ID] = ch.Clone()
	return nil
}
func (r *v2458ChannelRepoStub) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.channels, id)
	return nil
}
func (r *v2458ChannelRepoStub) List(_ context.Context, _ pagination.PaginationParams, _, _ string) ([]Channel, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}
func (r *v2458ChannelRepoStub) ListAll(_ context.Context) ([]Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Channel, 0, len(r.channels))
	for _, ch := range r.channels {
		out = append(out, *ch.Clone())
	}
	return out, nil
}
func (r *v2458ChannelRepoStub) ExistsByName(_ context.Context, _ string) (bool, error) {
	return false, nil
}
func (r *v2458ChannelRepoStub) ExistsByNameExcluding(_ context.Context, _ string, _ int64) (bool, error) {
	return false, nil
}
func (r *v2458ChannelRepoStub) GetGroupIDs(_ context.Context, channelID int64) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		return append([]int64(nil), ch.GroupIDs...), nil
	}
	return nil, nil
}
func (r *v2458ChannelRepoStub) SetGroupIDs(_ context.Context, _ int64, _ []int64) error { return nil }
func (r *v2458ChannelRepoStub) GetChannelIDByGroupID(_ context.Context, groupID int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.groupToChannel[groupID], nil
}
func (r *v2458ChannelRepoStub) GetGroupsInOtherChannels(_ context.Context, _ int64, _ []int64) ([]int64, error) {
	return nil, nil
}
func (r *v2458ChannelRepoStub) GetGroupPlatforms(_ context.Context, _ []int64) (map[int64]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make(map[int64]string, len(r.groupPlatforms))
	for k, v := range r.groupPlatforms {
		cp[k] = v
	}
	return cp, nil
}
func (r *v2458ChannelRepoStub) ListModelPricing(_ context.Context, channelID int64) ([]ChannelModelPricing, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch, ok := r.channels[channelID]
	if !ok {
		return nil, nil
	}
	out := make([]ChannelModelPricing, len(ch.ModelPricing))
	for i := range ch.ModelPricing {
		out[i] = ch.ModelPricing[i].Clone()
	}
	return out, nil
}
func (r *v2458ChannelRepoStub) CreateModelPricing(_ context.Context, pricing *ChannelModelPricing) error {
	if r.createPricingHook != nil {
		if err := r.createPricingHook(pricing); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextPricingID++
	pricing.ID = r.nextPricingID
	cp := pricing.Clone()
	r.createdPricings = append(r.createdPricings, cp)
	if ch, ok := r.channels[pricing.ChannelID]; ok {
		ch.ModelPricing = append(ch.ModelPricing, cp)
	}
	return nil
}
func (r *v2458ChannelRepoStub) UpdateModelPricing(_ context.Context, _ *ChannelModelPricing) error {
	return nil
}
func (r *v2458ChannelRepoStub) DeleteModelPricing(_ context.Context, _ int64) error { return nil }
func (r *v2458ChannelRepoStub) ReplaceModelPricing(_ context.Context, _ int64, _ []ChannelModelPricing) error {
	return nil
}

type v2458AccountRepoStub struct {
	accountRepoStub
	byGroup map[int64][]Account
}

func (r *v2458AccountRepoStub) ListByGroup(_ context.Context, groupID int64) ([]Account, error) {
	return r.byGroup[groupID], nil
}

func TestIssue1055And1056_BatchPreviewHybridAndExchangeRateInheritance(t *testing.T) {
	ctx := context.Background()
	subID := int64(42)
	otherSubID := int64(99)

	chRepo := newV2458ChannelRepoStub()
	grpRepo := &groupRepoStubForAdmin{
		getByIDByID: map[int64]*Group{
			10: {ID: 10, Platform: PlatformComposite, SubsiteID: &subID},
		},
	}
	rateLimitedUntil := time.Now().Add(time.Hour)
	accRepo := &v2458AccountRepoStub{
		byGroup: map[int64][]Account{
			10: {
				{
					// Active but temporarily rate-limited: MUST still be included!
					ID:               1,
					Platform:         PlatformZhipu,
					Status:           StatusActive,
					SubsiteID:        &subID,
					RateLimitResetAt: &rateLimitedUntil,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"glm-5.3": "glm-5.3"},
					},
					Extra: map[string]any{
						UpstreamModelMetadataExtraKey: map[string]any{
							"models": map[string]any{
								"glm-5.3-flash": map[string]any{"display_name": "GLM 5.3 Flash"},
							},
						},
					},
				},
				{
					// OpenAI active account with exact official USD model + unknown model
					ID:        2,
					Platform:  PlatformOpenAI,
					Status:    StatusActive,
					SubsiteID: &subID,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"gpt-6.3-astra":          "gpt-6.3-astra",
							"claude-totally-fake-99": "claude-totally-fake-99",
							"mystery-custom-model":   "mystery-custom-model",
						},
					},
				},
				{
					// Cross-tenant account in same group: MUST be excluded!
					ID:        3,
					Platform:  PlatformMiniMax,
					Status:    StatusActive,
					SubsiteID: &otherSubID,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"minimax-m4": "minimax-m4"},
					},
				},
				{
					// Disabled account: MUST be excluded!
					ID:        4,
					Platform:  PlatformKimi,
					Status:    StatusDisabled,
					SubsiteID: &subID,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"kimi-k3": "kimi-k3"},
					},
				},
			},
		},
	}

	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"gpt-6.3-astra": {
				InputCostPerToken:                   8e-6,
				OutputCostPerToken:                  40e-6,
				CacheCreationInputTokenCost:         10e-6,
				CacheCreationInputTokenCostExplicit: true,
				CacheReadInputTokenCost:             0.4e-6,
				LiteLLMProvider:                     "openai",
			},
		},
	}
	bs := NewBillingService(nil, ps)

	svc := NewChannelService(chRepo, grpRepo, nil, ps, nil)
	svc.SetAccountRepository(accRepo)
	svc.SetBillingService(bs)

	// 1. Omitted cnyExchangeRate -> CNY entries have CNYExchangeRate == nil (inherit channel rate!)
	res, err := svc.PreviewDomesticOfficialPricingBatch(ctx, &subID, []int64{10}, nil)
	require.NoError(t, err)
	require.Equal(t, DefaultDomesticCNYExchangeRate, res.ExchangeRate)

	byModel := make(map[string]DomesticOfficialPricingBatchEntry)
	for _, entry := range res.Entries {
		byModel[entry.SourceModel] = entry
	}

	// Domestic models from both model_mapping and metadata snapshot are matched with CNY + nil exchange rate.
	glm53, ok := byModel["glm-5.3"]
	require.True(t, ok)
	require.Equal(t, PlatformZhipu, glm53.Pricing.Platform)
	require.Equal(t, PricingCurrencyCNY, glm53.Pricing.PricingCurrency)
	require.Nil(t, glm53.Pricing.CNYExchangeRate, "CNY entry must inherit channel rate when request omits custom rate")
	require.InDelta(t, 8.0e-6, *glm53.Pricing.InputPrice, 1e-12)

	glmFlash, ok := byModel["glm-5.3-flash"]
	require.True(t, ok)
	require.Equal(t, PlatformZhipu, glmFlash.Pricing.Platform)
	require.Nil(t, glmFlash.Pricing.CNYExchangeRate)
	require.InDelta(t, 0.8e-6, *glmFlash.Pricing.InputPrice, 1e-12)

	// Exact official USD model matched with USD currency + nil CNYExchangeRate + positive rates.
	gpt63, ok := byModel["gpt-6.3-astra"]
	require.True(t, ok)
	require.Equal(t, PlatformOpenAI, gpt63.Pricing.Platform)
	require.Equal(t, PricingCurrencyUSD, gpt63.Pricing.PricingCurrency)
	require.Nil(t, gpt63.Pricing.CNYExchangeRate)
	require.InDelta(t, 8e-6, *gpt63.Pricing.InputPrice, 1e-12)
	require.InDelta(t, 40e-6, *gpt63.Pricing.OutputPrice, 1e-12)

	// Cross-tenant & disabled account models must NOT leak in.
	require.NotContains(t, byModel, "minimax-m4")
	require.NotContains(t, byModel, "kimi-k3")

	// Fuzzy-only fake claude name & unknown model must NOT match (no fuzzy guessing, no $0 rows!).
	require.NotContains(t, byModel, "claude-totally-fake-99")
	require.NotContains(t, byModel, "mystery-custom-model")
	require.Contains(t, res.UnmatchedModels, "claude-totally-fake-99")
	require.Contains(t, res.UnmatchedModels, "mystery-custom-model")

	// 2. Explicit custom rate -> CNY entry carries explicit rate, USD stays nil.
	customRate := 1.0
	resCustom, err := svc.PreviewDomesticOfficialPricingBatch(ctx, &subID, []int64{10}, &customRate)
	require.NoError(t, err)
	for _, entry := range resCustom.Entries {
		if entry.Pricing.PricingCurrency == PricingCurrencyCNY {
			require.NotNil(t, entry.Pricing.CNYExchangeRate)
			require.Equal(t, 1.0, *entry.Pricing.CNYExchangeRate)
		} else {
			require.Nil(t, entry.Pricing.CNYExchangeRate)
		}
	}
}

func TestPreviewDomesticOfficialPricingBatch_PreservesSameModelAcrossPlatforms(t *testing.T) {
	ctx := context.Background()
	chRepo := newV2458ChannelRepoStub()
	grpRepo := &groupRepoStubForAdmin{
		getByIDByID: map[int64]*Group{
			101: {ID: 101, Platform: PlatformDeepseek},
			102: {ID: 102, Platform: PlatformOpenAI},
		},
	}
	accRepo := &v2458AccountRepoStub{
		byGroup: map[int64][]Account{
			101: {
				{
					ID:          1,
					Platform:    PlatformDeepseek,
					Status:      StatusActive,
					Schedulable: true,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"deepseek-chat": "deepseek-chat",
							"DEEPSEEK-CHAT": "deepseek-chat",
						},
					},
				},
			},
			102: {
				{
					ID:          2,
					Platform:    PlatformOpenAI,
					Status:      StatusActive,
					Schedulable: true,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"deepseek-chat": "deepseek-chat",
						},
					},
				},
			},
		},
	}

	svc := NewChannelService(chRepo, grpRepo, nil, nil, nil)
	svc.SetAccountRepository(accRepo)

	res, err := svc.PreviewDomesticOfficialPricingBatch(ctx, nil, []int64{101, 102}, nil)
	require.NoError(t, err)
	require.Equal(t, 2, res.MatchedCount, "same model on distinct platforms must both be preserved, while same-platform case duplicates are deduplicated")

	platforms := make([]string, 0, len(res.Entries))
	for _, entry := range res.Entries {
		require.Equal(t, "deepseek-chat", strings.ToLower(entry.SourceModel))
		platforms = append(platforms, entry.Pricing.Platform)
	}
	require.ElementsMatch(t, []string{PlatformDeepseek, PlatformOpenAI}, platforms)
}

func TestIssue1055_SubsiteFeaturesConfigWhitelistIsolation(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	chRepo := newV2458ChannelRepoStub()
	grpRepo := &groupRepoStubForAdmin{
		getByIDByID: map[int64]*Group{
			70: {ID: 70, Platform: PlatformZhipu, SubsiteID: &subID},
		},
	}
	svc := NewChannelService(chRepo, grpRepo, nil, nil, nil)

	// CreateForSubsite strips privileged main-site keys and keeps only auto_sync_group_models_pricing.
	created, err := svc.CreateForSubsite(ctx, subID, &CreateChannelInput{
		SubsiteID: &subID,
		Name:      "subsite-ch",
		GroupIDs:  []int64{70},
		FeaturesConfig: map[string]any{
			featureKeyAutoSyncGroupModelsPricing: true,
			featureKeyWebSearchEmulation:         map[string]any{"anthropic": true},
			featureKeyBedrockCCCompat:            true,
			featureKeyExposeResponseModel:        true,
		},
	})
	require.NoError(t, err)
	require.True(t, created.IsAutoSyncGroupModelsPricingEnabled())
	require.Equal(t, map[string]any{featureKeyAutoSyncGroupModelsPricing: true}, created.FeaturesConfig)

	// Simulate an existing main-site key in DB and ensure subsite update cannot overwrite or erase it,
	// while still toggling auto_sync_group_models_pricing off and back on.
	chRepo.mu.Lock()
	chRepo.channels[created.ID].FeaturesConfig[featureKeyBedrockCCCompat] = true
	chRepo.mu.Unlock()

	updatedOff, err := svc.UpdateForSubsite(ctx, subID, created.ID, &UpdateChannelInput{
		FeaturesConfig: map[string]any{
			featureKeyAutoSyncGroupModelsPricing: false,
			featureKeyBedrockCCCompat:            false,
			featureKeyWebSearchEmulation:         map[string]any{"openai": true},
		},
	})
	require.NoError(t, err)
	require.False(t, updatedOff.IsAutoSyncGroupModelsPricingEnabled())
	// Main-site key was untouched (not overwritten to false) and no new main-site keys were added.
	require.Equal(t, true, updatedOff.FeaturesConfig[featureKeyBedrockCCCompat])
	require.NotContains(t, updatedOff.FeaturesConfig, featureKeyWebSearchEmulation)
	// Subsite response projection hides main-site keys completely.
	require.Nil(t, SanitizeSubsiteFeaturesConfig(updatedOff.FeaturesConfig))

	// Duplicate for subsite preserves only whitelisted key.
	chRepo.mu.Lock()
	chRepo.channels[created.ID].FeaturesConfig[featureKeyAutoSyncGroupModelsPricing] = true
	chRepo.mu.Unlock()
	dup, err := svc.DuplicateChannel(ctx, created.ID, &subID, "subsite-ch-copy")
	require.NoError(t, err)
	require.Equal(t, map[string]any{featureKeyAutoSyncGroupModelsPricing: true}, dup.FeaturesConfig)
}

func TestIssue1055_SyncGroupModelsToChannelPricing(t *testing.T) {
	ctx := context.Background()
	subID := int64(55)
	otherSubID := int64(88)
	manualPrice := 99e-6

	chRepo := newV2458ChannelRepoStub()
	chRepo.groupPlatforms[501] = PlatformComposite
	chRepo.groupPlatforms[502] = PlatformZhipu
	chRepo.groupPlatforms[503] = PlatformOpenAI

	// Channel 1: active + opt-in enabled, has manual pricing for glm-5.3 and wildcard deepseek-v4-pro*
	chRepo.addChannel(&Channel{
		ID:                          1,
		SubsiteID:                   &subID,
		Name:                        "auto-sync-on",
		Status:                      StatusActive,
		GroupIDs:                    []int64{501},
		DomesticOfficialPeakEnabled: false,
		FeaturesConfig:              map[string]any{featureKeyAutoSyncGroupModelsPricing: true},
		ModelPricing: []ChannelModelPricing{
			{
				ID:              10,
				ChannelID:       1,
				Platform:        PlatformZhipu,
				Models:          []string{"glm-5.3"},
				BillingMode:     BillingModeToken,
				PricingCurrency: PricingCurrencyCNY,
				InputPrice:      &manualPrice,
			},
			{
				ID:              11,
				ChannelID:       1,
				Platform:        PlatformDeepseek,
				Models:          []string{"deepseek-v4-pro*"},
				BillingMode:     BillingModeToken,
				PricingCurrency: PricingCurrencyCNY,
				InputPrice:      &manualPrice,
			},
		},
	})
	// Channel 2: active + opt-in OFF (default)
	chRepo.addChannel(&Channel{
		ID:        2,
		SubsiteID: &subID,
		Name:      "auto-sync-off",
		Status:    StatusActive,
		GroupIDs:  []int64{502},
	})
	// Channel 3: cross-tenant mismatch (fail-closed)
	chRepo.addChannel(&Channel{
		ID:             3,
		SubsiteID:      &subID,
		Name:           "tenant-mismatch",
		Status:         StatusActive,
		GroupIDs:       []int64{503},
		FeaturesConfig: map[string]any{featureKeyAutoSyncGroupModelsPricing: true},
	})

	grpRepo := &groupRepoStubForAdmin{
		getByIDByID: map[int64]*Group{
			501: {ID: 501, Platform: PlatformComposite, SubsiteID: &subID},
			502: {ID: 502, Platform: PlatformZhipu, SubsiteID: &subID},
			503: {ID: 503, Platform: PlatformOpenAI, SubsiteID: &otherSubID},
		},
	}
	accRepo := &v2458AccountRepoStub{
		byGroup: map[int64][]Account{
			501: {
				{
					ID:        101,
					Platform:  PlatformZhipu,
					Status:    StatusActive,
					SubsiteID: &subID,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"glm-5.3":       "glm-5.3",       // already covered exact
							"glm-5.3-flash": "glm-5.3-flash", // new domestic CNY
						},
					},
				},
				{
					ID:        102,
					Platform:  PlatformDeepseek,
					Status:    StatusActive,
					SubsiteID: &subID,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"deepseek-v4-pro-0813": "deepseek-v4-pro-0813", // covered by deepseek-v4-pro*
						},
					},
				},
				{
					ID:        103,
					Platform:  PlatformOpenAI,
					Status:    StatusActive,
					SubsiteID: &subID,
					Extra: map[string]any{
						UpstreamModelMetadataExtraKey: map[string]any{
							"models": map[string]any{
								"gpt-6.3-astra":      map[string]any{},
								"unknown-vendor-999": map[string]any{},
							},
						},
					},
				},
			},
			502: {
				{
					ID:        201,
					Platform:  PlatformZhipu,
					Status:    StatusActive,
					SubsiteID: &subID,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"glm-5.3": "glm-5.3"},
					},
				},
			},
		},
	}

	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"gpt-6.3-astra": {
				InputCostPerToken:                   8e-6,
				OutputCostPerToken:                  40e-6,
				CacheCreationInputTokenCost:         10e-6,
				CacheCreationInputTokenCostExplicit: true,
				CacheReadInputTokenCost:             0.4e-6,
				LiteLLMProvider:                     "openai",
			},
		},
	}
	bs := NewBillingService(nil, ps)

	svc := NewChannelService(chRepo, grpRepo, nil, ps, nil)
	svc.SetAccountRepository(accRepo)
	svc.SetBillingService(bs)

	invalidatedCount := 0
	svc.OnCacheInvalidate(func() { invalidatedCount++ })

	// 1. Opt-in OFF channel does nothing.
	added, err := svc.SyncGroupModelsToChannelPricing(ctx, 502)
	require.NoError(t, err)
	require.Equal(t, 0, added)
	require.Equal(t, 0, invalidatedCount)

	// 2. Cross-tenant mismatch fails closed.
	added, err = svc.SyncGroupModelsToChannelPricing(ctx, 503)
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
	require.Equal(t, 0, added)

	// 3. Opt-in ON channel appends ONLY uncovered exact official CNY & USD models.
	added, err = svc.SyncGroupModelsToChannelPricing(ctx, 501)
	require.NoError(t, err)
	require.Equal(t, 2, added)
	require.Equal(t, 1, invalidatedCount)

	ch1, err := chRepo.GetByID(ctx, 1)
	require.NoError(t, err)
	require.Len(t, ch1.ModelPricing, 4)
	// Existing manual rules untouched!
	require.Equal(t, manualPrice, *ch1.ModelPricing[0].InputPrice)
	require.Equal(t, manualPrice, *ch1.ModelPricing[1].InputPrice)

	appendedByModel := make(map[string]ChannelModelPricing)
	for _, p := range ch1.ModelPricing[2:] {
		require.Len(t, p.Models, 1)
		appendedByModel[p.Models[0]] = p
	}
	require.Contains(t, appendedByModel, "glm-5.3-flash")
	require.Equal(t, PricingCurrencyCNY, appendedByModel["glm-5.3-flash"].PricingCurrency)
	require.Nil(t, appendedByModel["glm-5.3-flash"].CNYExchangeRate)
	require.Nil(t, appendedByModel["glm-5.3-flash"].TimePricing, "peak pricing stays nil when DomesticOfficialPeakEnabled=false")

	require.Contains(t, appendedByModel, "gpt-6.3-astra")
	require.Equal(t, PricingCurrencyUSD, appendedByModel["gpt-6.3-astra"].PricingCurrency)
	require.Nil(t, appendedByModel["gpt-6.3-astra"].CNYExchangeRate)
	require.InDelta(t, 8e-6, *appendedByModel["gpt-6.3-astra"].InputPrice, 1e-12)

	// 4. Second run is strictly idempotent (0 added, no extra invalidation).
	added2, err := svc.SyncGroupModelsToChannelPricing(ctx, 501)
	require.NoError(t, err)
	require.Equal(t, 0, added2)
	require.Equal(t, 1, invalidatedCount)
}

type fakeChannelPricingSyncer struct {
	mu      sync.Mutex
	calls   []int64
	failErr error
}

func (f *fakeChannelPricingSyncer) SyncGroupModelsToChannelPricing(_ context.Context, groupID int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, groupID)
	if f.failErr != nil {
		return 0, f.failErr
	}
	return 1, nil
}

func TestIssue1055_WhitelistAutoSyncHookBestEffort(t *testing.T) {
	require.True(t, hasNewWhitelistModels(map[string]string{"a": "a"}, map[string]string{"a": "a", "b": "b"}))
	require.False(t, hasNewWhitelistModels(map[string]string{"a": "a", "b": "b"}, map[string]string{"A": "A"}))

	syncer := &fakeChannelPricingSyncer{failErr: errors.New("db hiccup")}
	runner := NewModelWhitelistAutoSyncService(nil, nil)
	runner.SetChannelService(syncer)

	// Best-effort hook calls each bound group once and swallows errors without panicking.
	runner.syncChannelPricingAfterWhitelistSync(context.Background(), &Account{
		ID:       9,
		GroupIDs: []int64{10, 20, 10},
	})
	require.Equal(t, []int64{10, 20}, syncer.calls)
}

type v2458AuthCacheInvalidatorStub struct {
	APIKeyAuthCacheInvalidator
	mu       sync.Mutex
	groupIDs []int64
}

func (f *v2458AuthCacheInvalidatorStub) InvalidateAuthCacheByGroupID(ctx context.Context, groupID int64) {
	if ctx != nil && ctx.Err() != nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groupIDs = append(f.groupIDs, groupID)
}

func TestIssue1055_WildcardAccountMappingsSkippedAndPartialFailureInvalidatesCache(t *testing.T) {
	ctx := context.Background()
	chRepo := newV2458ChannelRepoStub()
	chRepo.groupPlatforms[601] = PlatformZhipu
	chRepo.addChannel(&Channel{
		ID:             61,
		Name:           "zhipu-wildcard-guard",
		Status:         StatusActive,
		GroupIDs:       []int64{601},
		FeaturesConfig: map[string]any{featureKeyAutoSyncGroupModelsPricing: true},
	})

	grpRepo := &groupRepoStubForAdmin{
		getByIDByID: map[int64]*Group{
			601: {ID: 601, Platform: PlatformZhipu},
		},
	}
	accRepo := &v2458AccountRepoStub{
		byGroup: map[int64][]Account{
			601: {
				{
					ID:       6011,
					Platform: PlatformZhipu,
					Status:   StatusActive,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"glm-*":         "glm-*",
							"*":             "*",
							"glm-5.3":       "glm-5.3",
							"glm-5.3-flash": "glm-5.3-flash",
						},
					},
					Extra: map[string]any{
						UpstreamModelMetadataExtraKey: map[string]any{
							"models": map[string]any{
								"glm-*": map[string]any{},
							},
						},
					},
				},
			},
		},
	}

	authInvalidator := &v2458AuthCacheInvalidatorStub{}
	svc := NewChannelService(chRepo, grpRepo, authInvalidator, nil, nil)
	svc.SetAccountRepository(accRepo)

	// 1. Direct defensive guard on buildOfficialModelPricingEntry rejects wildcard candidates.
	_, _, matchedWild := svc.buildOfficialModelPricingEntry(groupModelCandidate{Model: "glm-*", Platform: PlatformZhipu}, nil, false)
	require.False(t, matchedWild)

	// 2. PreviewDomesticOfficialPricingBatch never produces wildcard drafts (only concrete models).
	preview, err := svc.PreviewDomesticOfficialPricingBatch(ctx, nil, []int64{601}, nil)
	require.NoError(t, err)
	for _, entry := range preview.Entries {
		require.NotContains(t, entry.SourceModel, "*")
		for _, m := range entry.Pricing.Models {
			require.NotContains(t, m, "*")
		}
	}
	require.Equal(t, 2, preview.MatchedCount)

	// 3. Partial write failure (2nd CreateModelPricing fails after 1st succeeds) still invalidates
	// channel cache and auth cache (using context.WithoutCancel), and never writes wildcard "glm-*".
	callNum := 0
	chRepo.createPricingHook = func(p *ChannelModelPricing) error {
		callNum++
		if callNum == 2 {
			return errors.New("simulated db write error on second entry")
		}
		return nil
	}
	invalidated := 0
	svc.OnCacheInvalidate(func() { invalidated++ })

	added, syncErr := svc.SyncGroupModelsToChannelPricing(ctx, 601)
	require.Error(t, syncErr)
	require.Equal(t, 1, added)
	require.Equal(t, 1, invalidated, "channel cache must invalidate even on partial write failure")
	require.Equal(t, []int64{601}, authInvalidator.groupIDs, "auth cache must invalidate even on partial write failure")

	ch61, err := chRepo.GetByID(ctx, 61)
	require.NoError(t, err)
	require.Len(t, ch61.ModelPricing, 1)
	require.Equal(t, []string{"glm-5.3"}, ch61.ModelPricing[0].Models)
	require.InDelta(t, 8.0e-6, *ch61.ModelPricing[0].InputPrice, 1e-12)
}

func TestGPT63RelayManifestTemplate(t *testing.T) {
	const model = "gpt-6.3-astra"
	legacy := openai.CodexBaseInstructionsForModel("gpt-5.5")
	official := openai.CodexBaseInstructionsForModel(model)
	require.NotEqual(t, legacy, official)

	for _, tc := range []struct{ name, slug, target, input, want string }{
		{"旧模板", model, model, legacy, official},
		{"公开别名", "public", model, legacy, official},
		{"别名缺少模板", "public", model, "", official},
		{"保留自定义模板", model, model, legacy + " 自定义", legacy + " 自定义"},
		{"其他型号", "gpt-5.5", "gpt-5.5", legacy, legacy},
		{"映射到旧型号", model, "gpt-5.5", legacy, legacy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Credentials: map[string]any{
					"base_url":      "https://relay.example/v1",
					"model_mapping": map[string]any{tc.slug: tc.target},
				},
			}
			messages := map[string]any{"custom": true}
			if tc.input != "" {
				messages["instructions_template"] = tc.input
			}
			body, err := json.Marshal(map[string]any{"models": []any{map[string]any{"slug": tc.slug, "model_messages": messages}}})
			require.NoError(t, err)
			response := &OpenAIModelsResponse{Body: body}
			require.NoError(t, (&OpenAIGatewayService{}).CompleteAPIKeyCodexModelsManifestForClient(response, account))

			var decoded struct {
				Models []map[string]any `json:"models"`
			}
			require.NoError(t, json.Unmarshal(response.Body, &decoded))
			require.Len(t, decoded.Models, 1)
			entry := decoded.Models[0]
			require.Equal(t, tc.slug, entry["slug"])
			got := mustType[map[string]any](t, entry["model_messages"])
			require.Equal(t, true, got["custom"])
			require.Equal(t, tc.want, got["instructions_template"], "清单模板不符")
			require.Equal(t, CodexModelsManifestETag(response.Body), response.ETag)
		})
	}
}
