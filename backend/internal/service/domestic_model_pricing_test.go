//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type domesticPricingChannelRepoStub struct {
	channels       []Channel
	groupPlatforms map[int64]string
}

func (r *domesticPricingChannelRepoStub) Create(context.Context, *Channel) error { return nil }
func (r *domesticPricingChannelRepoStub) GetByID(context.Context, int64) (*Channel, error) {
	return nil, ErrChannelNotFound
}
func (r *domesticPricingChannelRepoStub) Update(context.Context, *Channel) error { return nil }
func (r *domesticPricingChannelRepoStub) Delete(context.Context, int64) error    { return nil }
func (r *domesticPricingChannelRepoStub) List(context.Context, pagination.PaginationParams, string, string) ([]Channel, *pagination.PaginationResult, error) {
	return r.channels, &pagination.PaginationResult{Total: int64(len(r.channels))}, nil
}
func (r *domesticPricingChannelRepoStub) ListAll(context.Context) ([]Channel, error) {
	out := make([]Channel, len(r.channels))
	for i := range r.channels {
		out[i] = *r.channels[i].Clone()
	}
	return out, nil
}
func (r *domesticPricingChannelRepoStub) ExistsByName(context.Context, string) (bool, error) {
	return false, nil
}
func (r *domesticPricingChannelRepoStub) ExistsByNameExcluding(context.Context, string, int64) (bool, error) {
	return false, nil
}
func (r *domesticPricingChannelRepoStub) GetGroupIDs(context.Context, int64) ([]int64, error) {
	return nil, nil
}
func (r *domesticPricingChannelRepoStub) SetGroupIDs(context.Context, int64, []int64) error {
	return nil
}
func (r *domesticPricingChannelRepoStub) GetChannelIDByGroupID(context.Context, int64) (int64, error) {
	return 0, nil
}
func (r *domesticPricingChannelRepoStub) GetGroupsInOtherChannels(context.Context, int64, []int64) ([]int64, error) {
	return nil, nil
}
func (r *domesticPricingChannelRepoStub) GetGroupPlatforms(context.Context, []int64) (map[int64]string, error) {
	return r.groupPlatforms, nil
}
func (r *domesticPricingChannelRepoStub) ListModelPricing(context.Context, int64) ([]ChannelModelPricing, error) {
	return nil, nil
}
func (r *domesticPricingChannelRepoStub) CreateModelPricing(context.Context, *ChannelModelPricing) error {
	return nil
}
func (r *domesticPricingChannelRepoStub) UpdateModelPricing(context.Context, *ChannelModelPricing) error {
	return nil
}
func (r *domesticPricingChannelRepoStub) DeleteModelPricing(context.Context, int64) error { return nil }
func (r *domesticPricingChannelRepoStub) ReplaceModelPricing(context.Context, int64, []ChannelModelPricing) error {
	return nil
}

func newDomesticPricingTestHarness(t *testing.T, ch Channel, groupPlatform string) (*BillingService, *ChannelService, *ModelPricingResolver, int64) {
	t.Helper()
	gid := int64(701)
	if len(ch.GroupIDs) == 0 {
		ch.GroupIDs = []int64{gid}
	} else {
		gid = ch.GroupIDs[0]
	}
	if ch.Status == "" {
		ch.Status = StatusActive
	}
	repo := &domesticPricingChannelRepoStub{
		channels:       []Channel{ch},
		groupPlatforms: map[int64]string{gid: groupPlatform},
	}
	cs := NewChannelService(repo, nil, nil, nil, nil)
	bs := NewBillingService(nil, nil)
	resolver := NewModelPricingResolver(cs, bs)
	return bs, cs, resolver, gid
}

func TestConvertCNYAmountToBalance_ExactDecimal(t *testing.T) {
	// 1:1 RMB site: exact zero drift.
	require.Equal(t, 12.345678, ConvertCNYAmountToBalance(12.345678, 1.0))

	// Standard 7.14 rate: ¥7.14 == $1.00 exact.
	require.Equal(t, 1.0, ConvertCNYAmountToBalance(7.14, 7.14))

	// Exact decimal division vs shopspring/decimal reference.
	expected := decimal.NewFromFloat(4.5e-6).Div(decimal.NewFromFloat(7.14)).InexactFloat64()
	require.Equal(t, expected, ConvertCNYAmountToBalance(4.5e-6, 7.14))

	// USD entry is left untouched; CNY conversion is idempotent.
	inPrice := 7.14e-6
	usdEntry := &ChannelModelPricing{PricingCurrency: PricingCurrencyUSD, InputPrice: &inPrice}
	require.Same(t, usdEntry, ConvertChannelPricingToBalanceUnits(usdEntry, nil))

	cnyEntry := &ChannelModelPricing{PricingCurrency: PricingCurrencyCNY, InputPrice: &inPrice}
	converted := ConvertChannelPricingToBalanceUnits(cnyEntry, nil)
	require.NotNil(t, converted)
	require.Equal(t, PricingCurrencyUSD, converted.PricingCurrency)
	require.InDelta(t, 1.0e-6, *converted.InputPrice, 1e-12)
	// Calling again is a no-op (never double-divides).
	second := ConvertChannelPricingToBalanceUnits(converted, nil)
	require.InDelta(t, 1.0e-6, *second.InputPrice, 1e-12)
}

func TestDomesticDefaultPricing_OptInIsolationAndOverrides(t *testing.T) {
	ctx := context.Background()
	shanghai := time.FixedZone("Asia/Shanghai", 8*3600)
	weekdayPeak := time.Date(2026, 12, 7, 10, 30, 0, 0, shanghai)    // Monday 10:30 CST (DeepSeek peak 2.0x)
	weekdayOffPeak := time.Date(2026, 12, 7, 21, 0, 0, 0, shanghai)  // Monday 21:00 CST (off-peak 1.0x)
	weekendMorning := time.Date(2026, 12, 6, 10, 30, 0, 0, shanghai) // Sunday 10:30 CST (off-peak 1.0x)

	t.Run("legacy channel (defaults disabled) returns nil for unconfigured model", func(t *testing.T) {
		_, cs, _, gid := newDomesticPricingTestHarness(t, Channel{
			ID:                            1,
			Name:                          "legacy-deepseek",
			DomesticDefaultPricingEnabled: false,
			DomesticOfficialPeakEnabled:   false,
		}, PlatformDeepseek)

		require.Nil(t, cs.GetChannelModelPricing(ctx, gid, "deepseek-v4-pro"))
	})

	t.Run("opt-in domestic CNY default + official peak applies exact CNY/rate and weekday peak", func(t *testing.T) {
		rate := 1.0 // 1:1 RMB deduction
		bs, _, resolver, gid := newDomesticPricingTestHarness(t, Channel{
			ID:                            2,
			Name:                          "cn-rmb-deepseek",
			DomesticDefaultPricingEnabled: true,
			DomesticCNYExchangeRate:       &rate,
			DomesticOfficialPeakEnabled:   true,
		}, PlatformDeepseek)

		tokens := UsageTokens{InputTokens: 1_000_000, OutputTokens: 1_000_000}

		// Off-peak: ¥4.5 + ¥13.5 = ¥18.00 exact.
		offPeakCost, err := bs.CalculateCostUnified(CostInput{
			Ctx:            ctx,
			Model:          "deepseek-v4-pro",
			GroupID:        &gid,
			Tokens:         tokens,
			RateMultiplier: 1.0,
			PricingAt:      weekdayOffPeak,
			Resolver:       resolver,
		})
		require.NoError(t, err)
		require.InDelta(t, 18.0, offPeakCost.TotalCost, 1e-9)
		require.InDelta(t, 18.0, offPeakCost.ActualCost, 1e-9)

		// Weekday peak (10:30 CST): 2.0x -> ¥36.00 exact.
		peakCost, err := bs.CalculateCostUnified(CostInput{
			Ctx:            ctx,
			Model:          "deepseek-v4-pro",
			GroupID:        &gid,
			Tokens:         tokens,
			RateMultiplier: 1.0,
			PricingAt:      weekdayPeak,
			Resolver:       resolver,
		})
		require.NoError(t, err)
		require.InDelta(t, 36.0, peakCost.TotalCost, 1e-9)

		// Weekend same hour: 1.0x -> ¥18.00 exact.
		weekendCost, err := bs.CalculateCostUnified(CostInput{
			Ctx:            ctx,
			Model:          "deepseek-v4-pro",
			GroupID:        &gid,
			Tokens:         tokens,
			RateMultiplier: 1.0,
			PricingAt:      weekendMorning,
			Resolver:       resolver,
		})
		require.NoError(t, err)
		require.InDelta(t, 18.0, weekendCost.TotalCost, 1e-9)

		// Issue #1422 regression guard: DeepSeek Flash uses off-peak base ¥1 / ¥4 / ¥0.02
		// and 2.0x weekday peak -> ¥2 / ¥8 / ¥0.04 (never double-multiplied to ¥4 / ¥16 / ¥0.08).
		issue1422Tokens := UsageTokens{
			InputTokens:     3801,
			OutputTokens:    335,
			CacheReadTokens: 209408,
		}
		for _, flashModel := range []string{
			"deepseek-flash",
			"deepseek-v4-flash",
			"deepseek-v4.1-flash-1214",
			"deepseek-v4-flash-0731",
			"deepseek-v4-flash-vision",
		} {
			flashOffPeak, err := bs.CalculateCostUnified(CostInput{
				Ctx:            ctx,
				Model:          flashModel,
				GroupID:        &gid,
				Tokens:         issue1422Tokens,
				RateMultiplier: 0.40,
				PricingAt:      weekdayOffPeak,
				Resolver:       resolver,
			})
			require.NoError(t, err, flashModel)
			// Off-peak: 3801*1e-6 + 335*4e-6 + 209408*0.02e-6 = 0.00932916; *0.40 = 0.003731664
			require.InDelta(t, 0.00932916, flashOffPeak.TotalCost, 1e-12, flashModel)
			require.InDelta(t, 0.003731664, flashOffPeak.ActualCost, 1e-12, flashModel)

			flashPeak, err := bs.CalculateCostUnified(CostInput{
				Ctx:            ctx,
				Model:          flashModel,
				GroupID:        &gid,
				Tokens:         issue1422Tokens,
				RateMultiplier: 0.40,
				PricingAt:      weekdayPeak,
				Resolver:       resolver,
			})
			require.NoError(t, err, flashModel)
			// Peak (2.0x): 3801*2e-6 + 335*8e-6 + 209408*0.04e-6 = 0.01865832; *0.40 = 0.007463328
			require.InDelta(t, 0.01865832, flashPeak.TotalCost, 1e-12, flashModel)
			require.InDelta(t, 0.007463328, flashPeak.ActualCost, 1e-12, flashModel)

			flashWeekend, err := bs.CalculateCostUnified(CostInput{
				Ctx:            ctx,
				Model:          flashModel,
				GroupID:        &gid,
				Tokens:         issue1422Tokens,
				RateMultiplier: 0.40,
				PricingAt:      weekendMorning,
				Resolver:       resolver,
			})
			require.NoError(t, err, flashModel)
			require.InDelta(t, 0.00932916, flashWeekend.TotalCost, 1e-12, flashModel)
		}

		// deepseek-v4-pro-0813 routes to Pro pricing (¥4.5 / ¥13.5 / ¥0.15 off-peak, 2.0x peak).
		pro0813OffPeak, err := bs.CalculateCostUnified(CostInput{
			Ctx:            ctx,
			Model:          "deepseek-v4-pro-0813",
			GroupID:        &gid,
			Tokens:         tokens,
			RateMultiplier: 1.0,
			PricingAt:      weekdayOffPeak,
			Resolver:       resolver,
		})
		require.NoError(t, err)
		require.InDelta(t, 18.0, pro0813OffPeak.TotalCost, 1e-9)

		pro0813Peak, err := bs.CalculateCostUnified(CostInput{
			Ctx:            ctx,
			Model:          "deepseek-v4-pro-0813",
			GroupID:        &gid,
			Tokens:         tokens,
			RateMultiplier: 1.0,
			PricingAt:      weekdayPeak,
			Resolver:       resolver,
		})
		require.NoError(t, err)
		require.InDelta(t, 36.0, pro0813Peak.TotalCost, 1e-9)
	})

	t.Run("explicit special-case rule overrides domestic default while inheriting official peak when time_pricing omitted", func(t *testing.T) {
		rate := 7.14
		customIn := 7.14e-6   // ¥7.14 / MTok -> $1.00 / MTok
		customOut := 14.28e-6 // ¥14.28 / MTok -> $2.00 / MTok
		bs, _, resolver, gid := newDomesticPricingTestHarness(t, Channel{
			ID:                            3,
			Name:                          "cn-special-override",
			DomesticDefaultPricingEnabled: true,
			DomesticCNYExchangeRate:       &rate,
			DomesticOfficialPeakEnabled:   true,
			ModelPricing: []ChannelModelPricing{{
				Platform:        PlatformDeepseek,
				Models:          []string{"deepseek-v4-pro"},
				BillingMode:     BillingModeToken,
				PricingCurrency: PricingCurrencyCNY,
				InputPrice:      &customIn,
				OutputPrice:     &customOut,
			}},
		}, PlatformDeepseek)

		tokens := UsageTokens{InputTokens: 1_000_000, OutputTokens: 1_000_000}

		// Off-peak uses explicit override ($1 + $2 = $3).
		offPeak, err := bs.CalculateCostUnified(CostInput{
			Ctx: ctx, Model: "deepseek-v4-pro", GroupID: &gid,
			Tokens: tokens, RateMultiplier: 1.0, PricingAt: weekdayOffPeak, Resolver: resolver,
		})
		require.NoError(t, err)
		require.InDelta(t, 3.0, offPeak.TotalCost, 1e-9)

		// Peak automatically applies official 2.0x ($6) because entry omitted time_pricing.
		peak, err := bs.CalculateCostUnified(CostInput{
			Ctx: ctx, Model: "deepseek-v4-pro", GroupID: &gid,
			Tokens: tokens, RateMultiplier: 1.0, PricingAt: weekdayPeak, Resolver: resolver,
		})
		require.NoError(t, err)
		require.InDelta(t, 6.0, peak.TotalCost, 1e-9)
	})

	t.Run("Zhipu GLM official peak/valley applies 0.5x overnight and 1.2x afternoon peak", func(t *testing.T) {
		rate := 1.0
		bs, _, resolver, gid := newDomesticPricingTestHarness(t, Channel{
			ID:                            4,
			Name:                          "cn-zhipu",
			DomesticDefaultPricingEnabled: true,
			DomesticCNYExchangeRate:       &rate,
			DomesticOfficialPeakEnabled:   true,
		}, PlatformZhipu)

		tokens := UsageTokens{InputTokens: 1_000_000, OutputTokens: 1_000_000} // base ¥4 + ¥18 = ¥22
		night := time.Date(2026, 12, 7, 3, 0, 0, 0, shanghai)
		afternoon := time.Date(2026, 12, 7, 15, 0, 0, 0, shanghai)

		nightCost, err := bs.CalculateCostUnified(CostInput{
			Ctx: ctx, Model: "glm-5", GroupID: &gid, Tokens: tokens,
			RateMultiplier: 1.0, PricingAt: night, Resolver: resolver,
		})
		require.NoError(t, err)
		require.InDelta(t, 11.0, nightCost.TotalCost, 1e-9)

		afternoonCost, err := bs.CalculateCostUnified(CostInput{
			Ctx: ctx, Model: "glm-5", GroupID: &gid, Tokens: tokens,
			RateMultiplier: 1.0, PricingAt: afternoon, Resolver: resolver,
		})
		require.NoError(t, err)
		require.InDelta(t, 26.4, afternoonCost.TotalCost, 1e-9)
	})
}

func TestChannelVideoPricing_ExactDecimalModesAndAudio(t *testing.T) {
	ctx := context.Background()
	rate := 7.14
	p720 := 0.714     // ¥0.714/s -> $0.10/s
	p1080 := 1.428    // ¥1.428/s -> $0.20/s
	audioAdd := 0.357 // ¥0.357/s -> $0.05/s
	audioMult := 2.0
	noAudio := false
	yesAudio := true

	bs, _, resolver, gid := newDomesticPricingTestHarness(t, Channel{
		ID:                      10,
		Name:                    "domestic-video",
		DomesticCNYExchangeRate: &rate,
		ModelPricing: []ChannelModelPricing{
			{
				Platform:        PlatformOpenAI,
				Models:          []string{"kling-v2"},
				BillingMode:     BillingModeVideo,
				PricingCurrency: PricingCurrencyCNY,
				PerRequestPrice: &p720,
				Intervals: []PricingInterval{
					{TierLabel: "720p", PerRequestPrice: &p720, SortOrder: 0},
					{TierLabel: "1080p", PerRequestPrice: &p1080, SortOrder: 1},
				},
				VideoPricing: &ChannelVideoPricing{
					Unit:            ChannelVideoUnitPerSecond,
					AudioMultiplier: &audioMult,
					DurationTiers: []ChannelVideoDurationTier{
						{Resolution: "720p", DurationSeconds: 5, WithAudio: &noAudio, Price: 2.142, Unit: ChannelVideoUnitPerRequest},  // $0.30 flat
						{Resolution: "720p", DurationSeconds: 5, WithAudio: &yesAudio, Price: 4.284, Unit: ChannelVideoUnitPerRequest}, // $0.60 flat
						{Resolution: "1080p", DurationSeconds: 10, Price: 7.14, Unit: ChannelVideoUnitPerRequest},                      // $1.00 flat (wildcard audio -> 2x if audio)
					},
				},
			},
			{
				Platform:        PlatformOpenAI,
				Models:          []string{"wan2.1-t2v"},
				BillingMode:     BillingModeVideo,
				PricingCurrency: PricingCurrencyCNY,
				PerRequestPrice: &p720,
				VideoPricing: &ChannelVideoPricing{
					Unit:       ChannelVideoUnitPerSecond,
					AudioPrice: &audioAdd,
				},
			},
		},
	}, PlatformOpenAI)

	// 1. Exact duration_tier match (720p, 5s, no audio) -> $0.30 exact.
	c1, err := bs.CalculateCostUnified(CostInput{
		Ctx: ctx, Model: "kling-v2", GroupID: &gid,
		RequestCount: 1, SizeTier: "720p", VideoDurationSeconds: 5, VideoWithAudio: false,
		RateMultiplier: 1.5, Resolver: resolver,
	})
	require.NoError(t, err)
	require.Equal(t, string(BillingModeVideo), c1.BillingMode)
	require.InDelta(t, 0.30, c1.TotalCost, 1e-9)
	require.InDelta(t, 0.45, c1.ActualCost, 1e-9)

	// 2. Exact duration_tier match with explicit WithAudio=true -> $0.60 (NOT multiplied by 2.0x again!).
	c2, err := bs.CalculateCostUnified(CostInput{
		Ctx: ctx, Model: "kling-v2", GroupID: &gid,
		RequestCount: 1, SizeTier: "720p", VideoDurationSeconds: 5, VideoWithAudio: true,
		RateMultiplier: 1.0, Resolver: resolver,
	})
	require.NoError(t, err)
	require.InDelta(t, 0.60, c2.TotalCost, 1e-9)

	// 3. Wildcard-audio duration_tier (1080p, 10s) WITH audio -> $1.00 * 2.0x = $2.00.
	c3, err := bs.CalculateCostUnified(CostInput{
		Ctx: ctx, Model: "kling-v2", GroupID: &gid,
		RequestCount: 1, SizeTier: "1080p", VideoDurationSeconds: 10, VideoWithAudio: true,
		RateMultiplier: 1.0, Resolver: resolver,
	})
	require.NoError(t, err)
	require.InDelta(t, 2.00, c3.TotalCost, 1e-9)

	// 4. Resolution-interval fallback per_second (1080p, 8s, with audio) -> $0.20 * 2.0 * 8 = $3.20.
	c4, err := bs.CalculateCostUnified(CostInput{
		Ctx: ctx, Model: "kling-v2", GroupID: &gid,
		RequestCount: 1, SizeTier: "1080p", VideoDurationSeconds: 8, VideoWithAudio: true,
		RateMultiplier: 1.0, Resolver: resolver,
	})
	require.NoError(t, err)
	require.InDelta(t, 3.20, c4.TotalCost, 1e-9)

	// 5. Additive AudioPrice per_second (wan2.1-t2v, 6s, with audio) -> ($0.10 + $0.05) * 6 = $0.90.
	c5, err := bs.CalculateCostUnified(CostInput{
		Ctx: ctx, Model: "wan2.1-t2v", GroupID: &gid,
		RequestCount: 1, SizeTier: "720p", VideoDurationSeconds: 6, VideoWithAudio: true,
		RateMultiplier: 1.0, Resolver: resolver,
	})
	require.NoError(t, err)
	require.InDelta(t, 0.90, c5.TotalCost, 1e-9)

	// 6. Explicit zero price on a matched resolution tier must stay free ($0), not fall back to default.
	zero := 0.0
	one := 1.0
	bsFree, _, resolverFree, gidFree := newDomesticPricingTestHarness(t, Channel{
		ID:   11,
		Name: "free-tier-video",
		ModelPricing: []ChannelModelPricing{{
			Platform:        PlatformOpenAI,
			Models:          []string{"kling-v2"},
			BillingMode:     BillingModeVideo,
			PricingCurrency: PricingCurrencyUSD,
			PerRequestPrice: &one,
			Intervals:       []PricingInterval{{TierLabel: "720p", PerRequestPrice: &zero, SortOrder: 0}},
			VideoPricing:    &ChannelVideoPricing{Unit: ChannelVideoUnitPerSecond},
		}},
	}, PlatformOpenAI)
	cFree, err := bsFree.CalculateCostUnified(CostInput{
		Ctx: ctx, Model: "kling-v2", GroupID: &gidFree,
		RequestCount: 1, SizeTier: "720p", VideoDurationSeconds: 5,
		RateMultiplier: 1.0, Resolver: resolverFree,
	})
	require.NoError(t, err)
	require.Equal(t, 0.0, cFree.TotalCost)
}

func TestNormalizeVideoModelPrices_DomesticFamiliesPreserveGrokRules(t *testing.T) {
	normalized := NormalizeVideoModelPrices(map[string]map[string]float64{
		"grok-imagine-video":      {"720p": 0.07, "4k": 9.99},
		"kling-v2":                {"720p": 0.06, "1080p": 0.10, "request_5s": 0.28},
		"hailuo-02":               {"768p": 0.05, "1080p": 0.09, "per_second": 0.05},
		"doubao-seedance-1-0-pro": {"480p": 0.03, "720p": 0.07, "1080p": 0.13},
		"wan2.1-t2v":              {"540p": 0.04, "720p": 0.055},
		"cogvideox-3":             {"720p": 0.07, "per_request": 0.14},
	})

	// Grok still drops unknown "4k" tier.
	require.Equal(t, map[string]float64{"720p": 0.07}, normalized["grok-imagine-video"])
	// Domestic families preserve billed resolution + per_second keys and drop unused per_request/request_Ns keys.
	require.Equal(t, map[string]float64{"720p": 0.06, "1080p": 0.10}, normalized["kling-v2"])
	require.Equal(t, map[string]float64{"768p": 0.05, "1080p": 0.09, "per_second": 0.05}, normalized["hailuo-02"])
	require.Equal(t, map[string]float64{"480p": 0.03, "720p": 0.07, "1080p": 0.13}, normalized["doubao-seedance-1-0-pro"])
	require.Equal(t, map[string]float64{"540p": 0.04, "720p": 0.055}, normalized["wan2.1-t2v"])
	require.Equal(t, map[string]float64{"720p": 0.07}, normalized["cogvideox-3"])

	// Lookup hits 768p directly for hailuo-02 and falls back to per_second for unlisted resolution.
	p768 := LookupVideoModelPrice(normalized, "hailuo-02", "768p")
	require.NotNil(t, p768)
	require.Equal(t, 0.05, *p768)
	pFallback := LookupVideoModelPrice(normalized, "hailuo-02", "480p")
	require.NotNil(t, pFallback)
	require.Equal(t, 0.05, *pFallback)
}

func TestParseVideoWithAudioFlag(t *testing.T) {
	info, err := ParseSeedanceRequest([]byte(`{"model":"doubao-seedance-1-0-pro","resolution":"720p","duration":5,"generate_audio":true,"content":[{"type":"text","text":"cat"}]}`))
	require.NoError(t, err)
	require.True(t, info.WithAudio)

	infoNoAudio, err := ParseSeedanceRequest([]byte(`{"model":"doubao-seedance-1-0-pro","resolution":"720p","duration":5,"generate_audio":false,"content":[{"type":"text","text":"cat"}]}`))
	require.NoError(t, err)
	require.False(t, infoNoAudio.WithAudio)

	// Omitted generate_audio on audio-by-default Seedance 1.5 Pro / 2.0 defaults to true; explicit false wins.
	info15Default, err := ParseSeedanceRequest([]byte(`{"model":"doubao-seedance-1-5-pro","resolution":"720p","duration":5,"content":[{"type":"text","text":"cat"}]}`))
	require.NoError(t, err)
	require.True(t, info15Default.WithAudio)

	info15ExplicitOff, err := ParseSeedanceRequest([]byte(`{"model":"doubao-seedance-1-5-pro","resolution":"720p","duration":5,"generate_audio":false,"content":[{"type":"text","text":"cat"}]}`))
	require.NoError(t, err)
	require.False(t, info15ExplicitOff.WithAudio)

	// Legacy Seedance 1.0 omits audio by default.
	info10Default, err := ParseSeedanceRequest([]byte(`{"model":"doubao-seedance-1-0-pro","resolution":"720p","duration":5,"content":[{"type":"text","text":"cat"}]}`))
	require.NoError(t, err)
	require.False(t, info10Default.WithAudio)

	grokInfo := ParseGrokMediaRequest("application/json", []byte(`{"model":"kling-v2","prompt":"sunset","resolution":"1080p","duration":5,"sound":"on"}`))
	require.True(t, grokInfo.WithAudio)

	// Grok Imagine Video strips generate_audio before forwarding, so WithAudio stays false.
	xaiInfo := ParseGrokMediaRequest("application/json", []byte(`{"model":"grok-imagine-video","prompt":"sunset","resolution":"720p","duration":6,"generate_audio":true}`))
	require.False(t, xaiInfo.WithAudio)
}

func TestValidatePricingCurrencyAndVideo(t *testing.T) {
	p := 0.5
	badRate := -1.0
	require.Error(t, validatePricingEntries([]ChannelModelPricing{{
		Platform: PlatformDeepseek, Models: []string{"deepseek-v4-pro"},
		BillingMode: BillingModeToken, PricingCurrency: "EUR", InputPrice: &p,
	}}))
	require.Error(t, validatePricingEntries([]ChannelModelPricing{{
		Platform: PlatformDeepseek, Models: []string{"deepseek-v4-pro"},
		BillingMode: BillingModeToken, PricingCurrency: "CNY", CNYExchangeRate: &badRate, InputPrice: &p,
	}}))
	require.Error(t, validatePricingEntries([]ChannelModelPricing{{
		Platform: PlatformOpenAI, Models: []string{"gpt-5"},
		BillingMode: BillingModeToken, InputPrice: &p,
		VideoPricing: &ChannelVideoPricing{Unit: ChannelVideoUnitPerRequest},
	}}))
	// BillingModeVideo with ONLY narrow duration_tiers and no fallback/catch-all is rejected.
	require.Error(t, validatePricingEntries([]ChannelModelPricing{{
		Platform: PlatformOpenAI, Models: []string{"kling-v2"},
		BillingMode: BillingModeVideo, PricingCurrency: "CNY",
		VideoPricing: &ChannelVideoPricing{
			Unit: ChannelVideoUnitPerRequest,
			DurationTiers: []ChannelVideoDurationTier{
				{Resolution: "720p", DurationSeconds: 5, Price: 2.0},
			},
		},
	}}))
	// BillingModeVideo with a catch-all wildcard duration_tier is accepted.
	require.NoError(t, validatePricingEntries([]ChannelModelPricing{{
		Platform: PlatformOpenAI, Models: []string{"kling-v2"},
		BillingMode: BillingModeVideo, PricingCurrency: "CNY",
		VideoPricing: &ChannelVideoPricing{
			Unit: ChannelVideoUnitPerRequest,
			DurationTiers: []ChannelVideoDurationTier{
				{Resolution: "720p", DurationSeconds: 5, Price: 2.0},
				{Price: 3.0},
			},
		},
	}}))

	// ChannelVideoDurationTier JSON decoding rejects omitted/null price while keeping explicit 0 valid.
	var omittedTier ChannelVideoDurationTier
	require.Error(t, json.Unmarshal([]byte(`{}`), &omittedTier))
	require.Error(t, json.Unmarshal([]byte(`{"price":null}`), &omittedTier))
	var freeTier ChannelVideoDurationTier
	require.NoError(t, json.Unmarshal([]byte(`{"resolution":"720p","price":0}`), &freeTier))
	require.Equal(t, 0.0, freeTier.Price)

	// Provider-prefixed official schedule lookup normalizes prefixes; native minimax-h3 is omitted from channel presets.
	require.NotNil(t, LookupDomesticOfficialTimePricing("deepseek/deepseek-v4-pro", ""))
	_, hasMiniMaxH3 := LookupDomesticOfficialPricing("minimax-h3")
	require.False(t, hasMiniMaxH3)
}

func TestValidateAccountStatsPricingRules_RejectsCNYAndVideoPricing(t *testing.T) {
	p := 0.5
	rate := 7.14

	// Rejects CNY currency.
	require.Error(t, validateAccountStatsPricingRules([]AccountStatsPricingRule{{
		Name: "cny-rule",
		Pricing: []ChannelModelPricing{{
			Platform: PlatformDeepseek, Models: []string{"deepseek-v4-pro"},
			BillingMode: BillingModeToken, PricingCurrency: PricingCurrencyCNY, InputPrice: &p,
		}},
	}}))

	// Rejects CNY exchange rate even if currency omitted.
	require.Error(t, validateAccountStatsPricingRules([]AccountStatsPricingRule{{
		Name: "rate-rule",
		Pricing: []ChannelModelPricing{{
			Platform: PlatformDeepseek, Models: []string{"deepseek-v4-pro"},
			BillingMode: BillingModeToken, CNYExchangeRate: &rate, InputPrice: &p,
		}},
	}}))

	// Rejects video billing mode.
	require.Error(t, validateAccountStatsPricingRules([]AccountStatsPricingRule{{
		Name: "video-mode-rule",
		Pricing: []ChannelModelPricing{{
			Platform: PlatformOpenAI, Models: []string{"kling-v2"},
			BillingMode: BillingModeVideo, PerRequestPrice: &p,
		}},
	}}))

	// Rejects non-empty video_pricing.
	require.Error(t, validateAccountStatsPricingRules([]AccountStatsPricingRule{{
		Name: "video-pricing-rule",
		Pricing: []ChannelModelPricing{{
			Platform: PlatformOpenAI, Models: []string{"kling-v2"},
			BillingMode: BillingModePerRequest, PerRequestPrice: &p,
			VideoPricing: &ChannelVideoPricing{Unit: ChannelVideoUnitPerRequest},
		}},
	}}))

	// USD token rule remains accepted.
	require.NoError(t, validateAccountStatsPricingRules([]AccountStatsPricingRule{{
		Name: "usd-token-rule",
		Pricing: []ChannelModelPricing{{
			Platform: PlatformOpenAI, Models: []string{"gpt-5"},
			BillingMode: BillingModeToken, PricingCurrency: PricingCurrencyUSD, InputPrice: &p,
		}},
	}}))
}

func TestLookupDomesticOfficialPricing_DeepSeekHyphenAndPrefixedVariants(t *testing.T) {
	for _, model := range []string{
		"deepseek-flash",
		"deepseek/deepseek-flash",
		"workbuddy/deepseek-flash",
		"deepseek-v4-flash",
		"deepseek/deepseek-v4-flash",
		"workbuddy/deepseek-v4-flash",
		"deepseek-v4-flash-0731",
		"deepseek-v4-flash-vision",
		"deepseek-v4-flash-vision-exp",
		"deepseek-v4.1-flash",
		"deepseek-v4.1-flash-1214",
		"deepseek-v4-1-flash",
		"deepseek-v4-1-flash-1017",
		"workbuddy/deepseek-v4.1-flash",
		"deepseek\u2011v4.1\u2011flash",
	} {
		spec, ok := LookupDomesticOfficialPricing(model)
		require.True(t, ok, "expected domestic spec for %q", model)
		require.Equal(t, PlatformDeepseek, spec.Vendor, "model=%q", model)
		require.NotNil(t, spec.InputPrice, "model=%q", model)
		require.InDelta(t, 1.0e-6, *spec.InputPrice, 1e-12, "model=%q", model)
		require.NotNil(t, spec.OutputPrice, "model=%q", model)
		require.InDelta(t, 4.0e-6, *spec.OutputPrice, 1e-12, "model=%q", model)
		require.NotNil(t, spec.CacheReadPrice, "model=%q", model)
		require.InDelta(t, 0.02e-6, *spec.CacheReadPrice, 1e-12, "model=%q", model)
		require.Nil(t, spec.CacheWritePrice, "model=%q", model)
		require.NotNil(t, spec.OfficialTimePricing, "official time pricing for %q", model)
		require.Equal(t, "Asia/Shanghai", spec.OfficialTimePricing.Timezone, "model=%q", model)
		require.True(t, spec.OfficialTimePricing.WeekdaysOnly, "model=%q", model)
		require.Len(t, spec.OfficialTimePricing.Periods, 2, "model=%q", model)
		require.NotNil(t, LookupDomesticOfficialTimePricing(model, PlatformDeepseek), "time pricing for %q", model)
	}

	for _, proModel := range []string{
		"deepseek-v4-pro",
		"deepseek-v4-pro-0813",
		"workbuddy/deepseek-v4-pro",
		"workbuddy/deepseek-v4-pro-0813",
	} {
		proSpec, ok := LookupDomesticOfficialPricing(proModel)
		require.True(t, ok, "model=%q", proModel)
		require.Equal(t, PlatformDeepseek, proSpec.Vendor, "model=%q", proModel)
		require.NotNil(t, proSpec.InputPrice, "model=%q", proModel)
		require.InDelta(t, 4.5e-6, *proSpec.InputPrice, 1e-12, "model=%q", proModel)
		require.NotNil(t, proSpec.OutputPrice, "model=%q", proModel)
		require.InDelta(t, 13.5e-6, *proSpec.OutputPrice, 1e-12, "model=%q", proModel)
		require.NotNil(t, proSpec.CacheReadPrice, "model=%q", proModel)
		require.InDelta(t, 0.15e-6, *proSpec.CacheReadPrice, 1e-12, "model=%q", proModel)
		require.Nil(t, proSpec.CacheWritePrice, "model=%q", proModel)
		require.NotNil(t, proSpec.OfficialTimePricing, "model=%q", proModel)
		require.NotNil(t, LookupDomesticOfficialTimePricing(proModel, PlatformDeepseek), "model=%q", proModel)
	}
}

func TestCheckRestricted_DomesticDefaultPricingFallback(t *testing.T) {
	ctx := context.Background()

	t.Run("domestic default enabled + empty explicit pricing allows matching vendor models only", func(t *testing.T) {
		rate := 1.0
		_, cs, _, gid := newDomesticPricingTestHarness(t, Channel{
			ID:                            201,
			Name:                          "ds-default-restricted",
			RestrictModels:                true,
			DomesticDefaultPricingEnabled: true,
			DomesticCNYExchangeRate:       &rate,
		}, PlatformDeepseek)

		for _, allowed := range []string{
			"deepseek-v4.1-flash",
			"deepseek-v4-1-flash",
			"deepseek-v4.1-flash-1017",
			"deepseek-v4-pro",
			"workbuddy/deepseek-v4.1-flash",
		} {
			require.False(t, cs.IsModelRestricted(ctx, gid, allowed), "expected %q allowed", allowed)
			p := cs.GetChannelModelPricing(ctx, gid, allowed)
			require.NotNil(t, p, "expected domestic fallback pricing for %q", allowed)
		}

		// Cross-vendor domestic and foreign models remain restricted on a DeepSeek group.
		for _, blocked := range []string{"glm-5", "kimi-k2.5", "gpt-5", "claude-sonnet-4"} {
			require.True(t, cs.IsModelRestricted(ctx, gid, blocked), "expected %q restricted", blocked)
			require.Nil(t, cs.GetChannelModelPricing(ctx, gid, blocked), "expected nil pricing for %q on deepseek group", blocked)
		}
	})

	t.Run("explicit pricing rules preserve strict allowlist even when domestic default is enabled", func(t *testing.T) {
		inPrice := 2.0e-6
		outPrice := 8.0e-6
		_, cs, _, gid := newDomesticPricingTestHarness(t, Channel{
			ID:                            202,
			Name:                          "ds-explicit-allowlist",
			RestrictModels:                true,
			DomesticDefaultPricingEnabled: true,
			ModelPricing: []ChannelModelPricing{{
				Platform:        PlatformDeepseek,
				Models:          []string{"deepseek-v4.1-flash"},
				BillingMode:     BillingModeToken,
				PricingCurrency: PricingCurrencyCNY,
				InputPrice:      &inPrice,
				OutputPrice:     &outPrice,
			}},
		}, PlatformDeepseek)

		require.False(t, cs.IsModelRestricted(ctx, gid, "deepseek-v4.1-flash"))
		require.True(t, cs.IsModelRestricted(ctx, gid, "deepseek-v4-pro"))
	})

	t.Run("unrelated foreign platform is not opened by domestic default pricing", func(t *testing.T) {
		_, cs, _, gid := newDomesticPricingTestHarness(t, Channel{
			ID:                            203,
			Name:                          "gemini-restricted",
			RestrictModels:                true,
			DomesticDefaultPricingEnabled: true,
		}, PlatformGemini)

		require.True(t, cs.IsModelRestricted(ctx, gid, "deepseek-v4.1-flash"))
		require.Nil(t, cs.GetChannelModelPricing(ctx, gid, "deepseek-v4.1-flash"))
	})

	t.Run("domestic default disabled with empty pricing stays restricted", func(t *testing.T) {
		_, cs, _, gid := newDomesticPricingTestHarness(t, Channel{
			ID:                            204,
			Name:                          "ds-no-default",
			RestrictModels:                true,
			DomesticDefaultPricingEnabled: false,
		}, PlatformDeepseek)

		require.True(t, cs.IsModelRestricted(ctx, gid, "deepseek-v4.1-flash"))
	})
}

func TestValidateChannelRestrictionConfig(t *testing.T) {
	ctx := context.Background()

	// Rejects active channel with RestrictModels=true, empty ModelPricing, DomesticDefaultPricingEnabled=false.
	repo := &mockChannelRepository{
		createFn: func(_ context.Context, ch *Channel) error {
			ch.ID = 10
			return nil
		},
		getByIDFn: func(_ context.Context, id int64) (*Channel, error) {
			return &Channel{
				ID:             id,
				Name:           "legacy-ch",
				Status:         StatusActive,
				RestrictModels: true,
			}, nil
		},
	}
	svc := newTestChannelService(repo)

	_, err := svc.Create(ctx, &CreateChannelInput{
		Name:                          "dead-channel",
		RestrictModels:                true,
		DomesticDefaultPricingEnabled: false,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "CHANNEL_RESTRICT_MODELS_EMPTY_PRICING")

	// Allows active channel with RestrictModels=true when DomesticDefaultPricingEnabled=true.
	repo.getByIDFn = func(_ context.Context, id int64) (*Channel, error) {
		return &Channel{
			ID:                            id,
			Name:                          "domestic-ok",
			Status:                        StatusActive,
			RestrictModels:                true,
			DomesticDefaultPricingEnabled: true,
		}, nil
	}
	created, err := svc.Create(ctx, &CreateChannelInput{
		Name:                          "domestic-ok",
		RestrictModels:                true,
		DomesticDefaultPricingEnabled: true,
	})
	require.NoError(t, err)
	require.NotNil(t, created)

	// Allows disabling an existing misconfigured channel without blocking cleanup.
	repo.getByIDFn = func(_ context.Context, id int64) (*Channel, error) {
		return &Channel{
			ID:                            id,
			Name:                          "legacy-broken",
			Status:                        StatusActive,
			RestrictModels:                true,
			DomesticDefaultPricingEnabled: false,
		}, nil
	}
	_, err = svc.Update(ctx, 10, &UpdateChannelInput{
		Status: StatusDisabled,
	})
	require.NoError(t, err)

	// Rejects activating a channel that still has RestrictModels=true without pricing or domestic defaults.
	repo.getByIDFn = func(_ context.Context, id int64) (*Channel, error) {
		return &Channel{
			ID:                            id,
			Name:                          "legacy-disabled",
			Status:                        StatusDisabled,
			RestrictModels:                true,
			DomesticDefaultPricingEnabled: false,
		}, nil
	}
	_, err = svc.Update(ctx, 10, &UpdateChannelInput{
		Status: StatusActive,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "CHANNEL_RESTRICT_MODELS_EMPTY_PRICING")
}

func TestFillChannelGlobalPricingFallback_PrefersDomesticDefault(t *testing.T) {
	rate := 1.0
	ch := &Channel{
		ID:                            301,
		DomesticDefaultPricingEnabled: true,
		DomesticCNYExchangeRate:       &rate,
		DomesticOfficialPeakEnabled:   true,
	}
	models := []SupportedModel{
		{Name: "deepseek-v4.1-flash", Platform: PlatformDeepseek},
	}
	fillChannelGlobalPricingFallback(ch, nil, models)
	require.NotNil(t, models[0].Pricing)
	require.NotNil(t, models[0].Pricing.InputPrice)
	require.InDelta(t, 1.0e-6, *models[0].Pricing.InputPrice, 1e-12)
	require.NotNil(t, models[0].Pricing.OutputPrice)
	require.InDelta(t, 4.0e-6, *models[0].Pricing.OutputPrice, 1e-12)
	require.NotNil(t, models[0].Pricing.CacheReadPrice)
	require.InDelta(t, 0.02e-6, *models[0].Pricing.CacheReadPrice, 1e-12)
	require.NotNil(t, models[0].Pricing.TimePricing)
	require.Equal(t, PricingCurrencyCNY, models[0].Pricing.DisplayPricingCurrency())
}

func TestCreateChannel_DomesticDefaultCNYExchangeRateOneAndLegacyCompat(t *testing.T) {
	ctx := context.Background()
	subA := int64(77)

	grpRepo := newR1R2GroupRepo()
	grpRepo.groups[1] = &Group{ID: 1, Name: "Main-DS", Platform: PlatformDeepseek, Status: StatusActive}
	grpRepo.groups[2] = &Group{ID: 2, Name: "Main-OpenAI", Platform: PlatformOpenAI, Status: StatusActive}
	grpRepo.groups[3] = &Group{ID: 3, Name: "Main-GLM", Platform: PlatformZhipu, Status: StatusActive}
	grpRepo.groups[4] = &Group{ID: 4, Name: "Main-DS-ExplicitFX", Platform: PlatformDeepseek, Status: StatusActive}
	grpRepo.groups[5] = &Group{ID: 5, Name: "Main-OpenAI-CNY", Platform: PlatformOpenAI, Status: StatusActive}
	grpRepo.groups[101] = &Group{ID: 101, Name: "SubA-DS", Platform: PlatformDeepseek, Status: StatusActive, SubsiteID: &subA}
	grpRepo.groups[102] = &Group{ID: 102, Name: "SubA-OpenAI", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subA}
	grpRepo.groups[103] = &Group{ID: 103, Name: "SubA-DS-FX", Platform: PlatformDeepseek, Status: StatusActive, SubsiteID: &subA}

	chRepo := newM2ScopedChannelRepo()
	svc := NewChannelService(chRepo, grpRepo, nil, nil, nil)

	// 1. New domestic default channel with omitted exchange rate persists 1.0 (1:1 RMB, no USD conversion).
	chNewDS, err := svc.Create(ctx, &CreateChannelInput{
		Name:                          "new-ds-default",
		GroupIDs:                      []int64{1},
		DomesticDefaultPricingEnabled: true,
		DomesticOfficialPeakEnabled:   true,
	})
	require.NoError(t, err)
	require.NotNil(t, chNewDS.DomesticCNYExchangeRate)
	require.InDelta(t, NewDomesticChannelCNYExchangeRate, *chNewDS.DomesticCNYExchangeRate, 1e-12)

	// 2. New channel bound to domestic platform group (even without toggle) defaults rate to 1.0.
	chNewGLM, err := svc.Create(ctx, &CreateChannelInput{
		Name:     "new-glm-group",
		GroupIDs: []int64{3},
	})
	require.NoError(t, err)
	require.NotNil(t, chNewGLM.DomesticCNYExchangeRate)
	require.InDelta(t, 1.0, *chNewGLM.DomesticCNYExchangeRate, 1e-12)

	// 3. New channel with explicit CNY pricing rule on OpenAI platform defaults rate to 1.0.
	inCNY := 2.0e-6
	chOpenAICNY, err := svc.Create(ctx, &CreateChannelInput{
		Name:     "new-openai-cny",
		GroupIDs: []int64{5},
		ModelPricing: []ChannelModelPricing{{
			Platform:        PlatformOpenAI,
			Models:          []string{"qwen3-max"},
			BillingMode:     BillingModeToken,
			PricingCurrency: PricingCurrencyCNY,
			InputPrice:      &inCNY,
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, chOpenAICNY.DomesticCNYExchangeRate)
	require.InDelta(t, 1.0, *chOpenAICNY.DomesticCNYExchangeRate, 1e-12)

	// 4. Explicit custom exchange rate (e.g. 7.14) on new domestic channel is respected verbatim.
	explicitRate := 7.14
	chExplicitFX, err := svc.Create(ctx, &CreateChannelInput{
		Name:                          "new-ds-explicit-714",
		GroupIDs:                      []int64{4},
		DomesticDefaultPricingEnabled: true,
		DomesticCNYExchangeRate:       &explicitRate,
	})
	require.NoError(t, err)
	require.NotNil(t, chExplicitFX.DomesticCNYExchangeRate)
	require.InDelta(t, 7.14, *chExplicitFX.DomesticCNYExchangeRate, 1e-12)

	// 5. Pure USD non-domestic channel leaves DomesticCNYExchangeRate nil.
	inUSD := 3.0e-6
	chUSD, err := svc.Create(ctx, &CreateChannelInput{
		Name:     "new-openai-usd",
		GroupIDs: []int64{2},
		ModelPricing: []ChannelModelPricing{{
			Platform:        PlatformOpenAI,
			Models:          []string{"gpt-5.4"},
			BillingMode:     BillingModeToken,
			PricingCurrency: PricingCurrencyUSD,
			InputPrice:      &inUSD,
		}},
	})
	require.NoError(t, err)
	require.Nil(t, chUSD.DomesticCNYExchangeRate)

	// 6. Subsite self-operated domestic channel follows the exact same 1.0 default & explicit override contract.
	subDS, err := svc.CreateForSubsite(ctx, subA, &CreateChannelInput{
		Name:                          "sub-ds-default",
		GroupIDs:                      []int64{101},
		DomesticDefaultPricingEnabled: true,
	})
	require.NoError(t, err)
	require.NotNil(t, subDS.DomesticCNYExchangeRate)
	require.InDelta(t, 1.0, *subDS.DomesticCNYExchangeRate, 1e-12)

	subDSFX, err := svc.CreateForSubsite(ctx, subA, &CreateChannelInput{
		Name:                          "sub-ds-714",
		GroupIDs:                      []int64{103},
		DomesticDefaultPricingEnabled: true,
		DomesticCNYExchangeRate:       &explicitRate,
	})
	require.NoError(t, err)
	require.NotNil(t, subDSFX.DomesticCNYExchangeRate)
	require.InDelta(t, 7.14, *subDSFX.DomesticCNYExchangeRate, 1e-12)

	subUSD, err := svc.CreateForSubsite(ctx, subA, &CreateChannelInput{
		Name:     "sub-openai-usd",
		GroupIDs: []int64{102},
	})
	require.NoError(t, err)
	require.Nil(t, subUSD.DomesticCNYExchangeRate)

	// 7. Existing legacy channel with NULL domestic_cny_exchange_rate MUST keep 7.14 billing
	// on lookup, partial update, and duplicate (zero billing jump for production rows).
	legacyCh := &Channel{
		Name:                          "legacy-null-ds",
		Status:                        StatusActive,
		DomesticDefaultPricingEnabled: true,
		DomesticCNYExchangeRate:       nil,
	}
	require.NoError(t, chRepo.Create(ctx, legacyCh))
	require.Nil(t, legacyCh.DomesticCNYExchangeRate)

	// Legacy lookup divides ¥1/M by 7.14 instead of 1.0.
	_, legacyCS, _, legacyGID := newDomesticPricingTestHarness(t, *legacyCh, PlatformDeepseek)
	legacyPricing := legacyCS.GetChannelModelPricing(ctx, legacyGID, "deepseek-v4.1-flash")
	require.NotNil(t, legacyPricing)
	require.InDelta(t, ConvertCNYAmountToBalance(1.0e-6, DefaultDomesticCNYExchangeRate), *legacyPricing.InputPrice, 1e-12)
	require.Equal(t, PricingCurrencyUSD, legacyPricing.DisplayPricingCurrency())

	// Partial update of legacy channel preserves NULL rate.
	updatedLegacy, err := svc.Update(ctx, legacyCh.ID, &UpdateChannelInput{
		Name: "legacy-null-ds-renamed",
	})
	require.NoError(t, err)
	require.Nil(t, updatedLegacy.DomesticCNYExchangeRate)

	// Duplicating legacy channel preserves NULL rate.
	dupLegacy, err := svc.DuplicateChannel(ctx, legacyCh.ID, nil, "legacy-null-ds-copy")
	require.NoError(t, err)
	require.Nil(t, dupLegacy.DomesticCNYExchangeRate)
}
