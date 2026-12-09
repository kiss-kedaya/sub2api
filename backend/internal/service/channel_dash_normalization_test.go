//go:build unit

package service

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeModelNameDashes(t *testing.T) {
	t.Run("normalizes all supported unicode dash variants and trims space", func(t *testing.T) {
		dashes := []rune{
			'\u2010', // HYPHEN
			'\u2011', // NON-BREAKING HYPHEN
			'\u2012', // FIGURE DASH
			'\u2013', // EN DASH
			'\u2014', // EM DASH
			'\u2015', // HORIZONTAL BAR
			'\u2212', // MINUS SIGN
			'\ufe58', // SMALL EM DASH
			'\ufe63', // SMALL HYPHEN-MINUS
			'\uff0d', // FULLWIDTH HYPHEN-MINUS
		}
		for _, d := range dashes {
			raw := " qwen3.8" + string(d) + "2.4t" + string(d) + "a95b "
			require.Equal(t, "qwen3.8-2.4t-a95b", NormalizeModelNameDashes(raw))
		}
	})

	t.Run("pure ASCII returns trimmed unchanged", func(t *testing.T) {
		require.Equal(t, "qwen3.8-2.4t-a95b", NormalizeModelNameDashes("  qwen3.8-2.4t-a95b  "))
		require.Equal(t, "", NormalizeModelNameDashes("   "))
	})
}

func TestChannelModelPricingUnicodeDashNormalization(t *testing.T) {
	const rawUnicodeModel = "qwen3.8\u20112.4t\u2011a95b"
	const asciiModel = "qwen3.8-2.4t-a95b"
	inputPrice := 0.001

	t.Run("validatePricingEntries normalizes models in place and detects unicode dash conflict", func(t *testing.T) {
		entries := []ChannelModelPricing{{
			Platform:   PlatformOpenAI,
			Models:     []string{" " + rawUnicodeModel + " "},
			InputPrice: &inputPrice,
		}}
		require.NoError(t, validatePricingEntries(entries))
		require.Equal(t, []string{asciiModel}, entries[0].Models)

		conflicting := []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{rawUnicodeModel}, InputPrice: &inputPrice},
			{Platform: PlatformOpenAI, Models: []string{asciiModel}, InputPrice: &inputPrice},
		}
		require.Error(t, validatePricingEntries(conflicting))
	})

	t.Run("normalizeChannelPricingModelName and cache lookup match unicode dash rows", func(t *testing.T) {
		require.Equal(t, asciiModel, normalizeChannelPricingModelName(rawUnicodeModel))
		ch := &Channel{
			ID:     6,
			Status: StatusActive,
			ModelPricing: []ChannelModelPricing{{
				Platform:   PlatformOpenAI,
				Models:     []string{rawUnicodeModel},
				InputPrice: &inputPrice,
			}},
			ModelMapping: map[string]map[string]string{
				PlatformOpenAI: {
					rawUnicodeModel: asciiModel,
				},
			},
		}
		cache := newEmptyChannelCache()
		expandPricingToCache(cache, ch, 10, PlatformOpenAI)
		expandMappingToCache(cache, ch, 10, PlatformOpenAI)

		gotPricing := lookupPricingAcrossPlatforms(cache, 10, PlatformOpenAI, asciiModel)
		require.NotNil(t, gotPricing)
		require.Equal(t, inputPrice, *gotPricing.InputPrice)

		gotMapped := lookupMappingAcrossPlatforms(cache, 10, PlatformOpenAI, asciiModel)
		require.Equal(t, asciiModel, gotMapped)
	})

	t.Run("Channel.GetModelPricing and findPricingForModel match unicode dash rows", func(t *testing.T) {
		ch := &Channel{
			ModelPricing: []ChannelModelPricing{{
				Platform:   PlatformOpenAI,
				Models:     []string{rawUnicodeModel},
				InputPrice: &inputPrice,
			}},
		}
		got := ch.GetModelPricing(asciiModel)
		require.NotNil(t, got)
		require.Equal(t, inputPrice, *got.InputPrice)

		gotFromUnicodeQuery := ch.GetModelPricing(rawUnicodeModel)
		require.NotNil(t, gotFromUnicodeQuery)

		matched := findPricingForModel(ch.ModelPricing, PlatformOpenAI, asciiModel)
		require.NotNil(t, matched)
		require.Equal(t, inputPrice, *matched.InputPrice)

		wildcardList := []ChannelModelPricing{{
			Platform:   PlatformOpenAI,
			Models:     []string{"qwen3.8\u20112.4t*"},
			InputPrice: &inputPrice,
		}}
		matchedWildcard := findPricingForModel(wildcardList, PlatformOpenAI, asciiModel)
		require.NotNil(t, matchedWildcard)
	})

	t.Run("validateNoConflictingMappings detects unicode vs ascii dash conflict and normalizes keys", func(t *testing.T) {
		err := validateNoConflictingMappings(map[string]map[string]string{
			PlatformOpenAI: {
				rawUnicodeModel: "target-a",
				asciiModel:      "target-b",
			},
		})
		require.Error(t, err)

		normalized := normalizeChannelModelMappingKeys(map[string]map[string]string{
			PlatformOpenAI: {
				rawUnicodeModel: asciiModel,
			},
		})
		require.Equal(t, asciiModel, normalized[PlatformOpenAI][asciiModel])
		_, hasUnicodeKey := normalized[PlatformOpenAI][rawUnicodeModel]
		require.False(t, hasUnicodeKey)
	})

	t.Run("expandMappingToCache resolves legacy unicode/ascii collisions deterministically favoring exact ASCII", func(t *testing.T) {
		ch := &Channel{
			ID:     7,
			Status: StatusActive,
			ModelMapping: map[string]map[string]string{
				PlatformOpenAI: {
					rawUnicodeModel:  "unicode-target",
					asciiModel:       "ascii-target",
					"qwen3.8\u2011*": "unicode-wildcard-target",
					"qwen3.8-*":      "ascii-wildcard-target",
				},
			},
		}
		for i := 0; i < 20; i++ {
			cache := newEmptyChannelCache()
			expandMappingToCache(cache, ch, 10, PlatformOpenAI)
			require.Equal(t, "ascii-target", lookupMappingAcrossPlatforms(cache, 10, PlatformOpenAI, asciiModel))
			require.Equal(t, "ascii-wildcard-target", lookupMappingAcrossPlatforms(cache, 10, PlatformOpenAI, "qwen3.8-other"))
			require.Len(t, cache.wildcardMappingByGP[channelGroupPlatformKey{groupID: 10, platform: PlatformOpenAI}], 1)
		}
	})

	t.Run("upstream time pricing sync merges identical normalized schedules and marks conflicting ones ambiguous", func(t *testing.T) {
		schedA := &ChannelTimePricing{
			Timezone: "Asia/Shanghai",
			Periods:  []ChannelTimePricingPeriod{{StartTime: "00:00:00", EndTime: "08:00:00", Multiplier: 0.5}},
		}
		schedB := &ChannelTimePricing{
			Timezone: "Asia/Shanghai",
			Periods:  []ChannelTimePricingPeriod{{StartTime: "00:00:00", EndTime: "08:00:00", Multiplier: 0.8}},
		}

		// Identical schedules in sanitizeUpstreamModelTimePricingWithConflicts merge into one.
		merged, mergedAmb := sanitizeUpstreamModelTimePricingWithConflicts(map[string]*ChannelTimePricing{
			rawUnicodeModel: schedA,
			asciiModel:      schedA,
		})
		require.Empty(t, mergedAmb)
		require.Len(t, merged, 1)
		require.NotNil(t, merged[asciiModel])

		// Conflicting schedules in sanitizeUpstreamModelTimePricingWithConflicts are dropped and flagged ambiguous.
		conflicted, confAmb := sanitizeUpstreamModelTimePricingWithConflicts(map[string]*ChannelTimePricing{
			rawUnicodeModel: schedA,
			asciiModel:      schedB,
		})
		require.Nil(t, conflicted)
		require.Equal(t, []string{asciiModel}, confAmb)

		// Within a single plaza group: identical merges, conflicting preserves ambiguity.
		groupsIdentical := []upstreamModelPlazaGroup{{
			Platform: PlatformOpenAI,
			Models: []upstreamModelPlazaModel{
				{Name: rawUnicodeModel, Platform: PlatformOpenAI, TimePricing: schedA},
				{Name: asciiModel, Platform: PlatformOpenAI, TimePricing: schedA},
			},
		}}
		matched, _, ambModels, _, _, isAmb := extractTimePricingFromPlazaGroups(groupsIdentical, PlatformOpenAI, 0, false, nil)
		require.False(t, isAmb)
		require.Empty(t, ambModels)
		require.Len(t, matched, 1)
		require.NotNil(t, matched[asciiModel])

		groupsConflicting := []upstreamModelPlazaGroup{{
			Platform: PlatformOpenAI,
			Models: []upstreamModelPlazaModel{
				{Name: rawUnicodeModel, Platform: PlatformOpenAI, TimePricing: schedA},
				{Name: asciiModel, Platform: PlatformOpenAI, TimePricing: schedB},
			},
		}}
		matched2, _, ambModels2, _, _, isAmb2 := extractTimePricingFromPlazaGroups(groupsConflicting, PlatformOpenAI, 0, false, nil)
		require.True(t, isAmb2)
		require.Equal(t, []string{asciiModel}, ambModels2)
		require.Empty(t, matched2)

		// Both billing parsers preserve exact-model conflicts into ambiguous_time_pricing_models
		// alongside surviving wildcard entries so a wildcard cannot silently override conflicts.
		billingPayload := []byte(`{
			"object":"sub2api.key_billing",
			"schema_version":1,
			"billing_scope":"token",
			"group_rate_multiplier":1.0,
			"resolved_rate_multiplier":1.0,
			"effective_rate_multiplier":1.0,
			"peak_rate_enabled":false,
			"observed_at":"2026-12-09T12:00:00Z",
			"model_time_pricing":{
				"qwen3.8-*":{"timezone":"Asia/Shanghai","weekdays_only":false,"periods":[{"start_time":"00:00:00","end_time":"08:00:00","multiplier":0.6}]},
				"qwen3.8-2.4t-a95b":{"timezone":"Asia/Shanghai","weekdays_only":false,"periods":[{"start_time":"00:00:00","end_time":"08:00:00","multiplier":0.5}]},
				"qwen3.8\u20112.4t\u2011a95b":{"timezone":"Asia/Shanghai","weekdays_only":false,"periods":[{"start_time":"00:00:00","end_time":"08:00:00","multiplier":0.8}]}
			}
		}`)
		syncData, err := parseUpstreamBillingSyncResponse(billingPayload)
		require.NoError(t, err)
		require.Equal(t, []string{asciiModel}, decodeAmbiguousModelsFromAny(syncData["ambiguous_time_pricing_models"]))
		syncTP, _ := decodeModelTimePricingWithConflictsFromMap(syncData["model_time_pricing"])
		require.Contains(t, syncTP, "qwen3.8-*")
		require.NotContains(t, syncTP, asciiModel)

		probeData, err := parseUpstreamBillingProbeResponse(billingPayload)
		require.NoError(t, err)
		require.Equal(t, []string{asciiModel}, decodeAmbiguousModelsFromAny(probeData["ambiguous_time_pricing_models"]))
		probeTP, _ := decodeModelTimePricingWithConflictsFromMap(probeData["model_time_pricing"])
		require.Contains(t, probeTP, "qwen3.8-*")
		require.NotContains(t, probeTP, asciiModel)

		// Conflicts beyond maxBillingInfoModelTimePricingEntries (100) must still be detected and returned.
		overCap := make(map[string]*ChannelTimePricing, maxBillingInfoModelTimePricingEntries+5)
		for i := 0; i < maxBillingInfoModelTimePricingEntries+2; i++ {
			overCap[fmt.Sprintf("aaa-model-%03d", i)] = schedA
		}
		overCap["zzz-late-conflict"] = schedA
		overCap["zzz\u2011late\u2011conflict"] = schedB
		cappedOut, overCapAmb := sanitizeUpstreamModelTimePricingWithConflicts(overCap)
		require.Len(t, cappedOut, maxBillingInfoModelTimePricingEntries)
		require.Equal(t, []string{"zzz-late-conflict"}, overCapAmb)
	})
}
