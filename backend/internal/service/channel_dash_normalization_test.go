//go:build unit

package service

import (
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
}
