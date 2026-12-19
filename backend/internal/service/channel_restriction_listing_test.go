//go:build unit

package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFilterModelsAllowedByRestriction_DisabledOrNoChannelKeepsModels(t *testing.T) {
	t.Parallel()

	models := []string{"gpt-5", "gpt-6"}
	ch := Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{10},
		RestrictModels: false,
		ModelPricing:   []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-5"}}},
	}
	svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI}))
	require.Equal(t, models, svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI, models))

	svcNoChannel := newTestChannelService(makeStandardRepo(Channel{ID: 2, Status: StatusActive, GroupIDs: []int64{20}}, map[int64]string{20: PlatformOpenAI}))
	require.Equal(t, models, svcNoChannel.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI, models))
}

func TestFilterModelsAllowedByRestriction_FiltersByPricingAndWildcard(t *testing.T) {
	t.Parallel()

	ch := Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{10},
		RestrictModels: true,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-5.5", "gpt-6-*"}},
		},
	}
	svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI}))
	require.True(t, svc.ChannelRestrictsModels(context.Background(), 10))

	got := svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI,
		[]string{"gpt-5.5", "gpt-5.6", "gpt-6-mini", "gpt-6.2-sol"})
	require.Equal(t, []string{"gpt-5.5", "gpt-6-mini"}, got)
}

func TestFilterModelsAllowedByRestriction_BillingModelSourceMapping(t *testing.T) {
	t.Parallel()

	base := Channel{
		ID:                 1,
		Status:             StatusActive,
		GroupIDs:           []int64{10},
		RestrictModels:     true,
		BillingModelSource: BillingModelSourceChannelMapped,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"upstream-ok"}},
		},
		ModelMapping: map[string]map[string]string{
			PlatformOpenAI: {"alias-ok": "upstream-ok", "alias-blocked": "upstream-blocked"},
		},
	}
	svc := newTestChannelService(makeStandardRepo(base, map[int64]string{10: PlatformOpenAI}))
	require.Equal(t,
		[]string{"alias-ok", "upstream-ok"},
		svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI,
			[]string{"alias-ok", "alias-blocked", "upstream-ok"}))

	base.BillingModelSource = BillingModelSourceRequested
	svcRequested := newTestChannelService(makeStandardRepo(base, map[int64]string{10: PlatformOpenAI}))
	require.Equal(t,
		[]string{"upstream-ok"},
		svcRequested.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI,
			[]string{"alias-ok", "alias-blocked", "upstream-ok"}),
		"requested source checks the listed name itself, not the mapped target")
}

func TestFilterModelsAllowedByRestriction_DomesticDefaultFallback(t *testing.T) {
	t.Parallel()

	ch := Channel{
		ID:                            1,
		Status:                        StatusActive,
		GroupIDs:                      []int64{10},
		RestrictModels:                true,
		DomesticDefaultPricingEnabled: true,
	}
	svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformDeepseek}))
	got := svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformDeepseek,
		[]string{"deepseek-v4-pro", "not-a-domestic-model"})
	require.Equal(t, []string{"deepseek-v4-pro"}, got)
}

func TestFilterModelsAllowedByRestriction_NormalizesAliasAndExpandsCompositeMapping(t *testing.T) {
	t.Parallel()

	ch := Channel{
		ID:                 1,
		Status:             StatusActive,
		GroupIDs:           []int64{10, 11},
		RestrictModels:     true,
		BillingModelSource: BillingModelSourceChannelMapped,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-6"}},
		},
		ModelMapping: map[string]map[string]string{
			PlatformOpenAI: {"gpt-5": "gpt-6"},
		},
	}
	svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI, 11: PlatformComposite}))

	require.Equal(t,
		[]string{"gpt\u20105", "gpt-5"},
		svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI,
			[]string{"gpt\u20105", "gpt-5"}),
		"alias matching normalizes unicode dash variants like dispatch")
	require.Equal(t,
		[]string{"gpt-5"},
		svc.FilterModelsAllowedByRestriction(context.Background(), 11, PlatformComposite,
			[]string{"gpt-5"}),
		"composite platform lookup expands concrete-platform mappings")
}

func TestFilterCodexManifestBodyByChannelRestriction(t *testing.T) {
	t.Parallel()

	ch := Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{10},
		RestrictModels: true,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-5.5"}},
		},
	}
	channelSvc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI}))
	svc := &OpenAIGatewayService{channelService: channelSvc}
	group := &Group{ID: 10, Platform: PlatformOpenAI}

	body := []byte(`{"models":[{"slug":"gpt-5.5"},{"slug":"gpt-6"}],"other":true}`)
	filtered, changed, err := svc.filterCodexManifestBodyByChannelRestriction(context.Background(), group, body)
	require.NoError(t, err)
	require.True(t, changed)
	require.Contains(t, string(filtered), `"slug":"gpt-5.5"`)
	require.NotContains(t, string(filtered), `"slug":"gpt-6"`)
	require.Contains(t, string(filtered), `"other":true`)

	unchanged, changed, err := svc.filterCodexManifestBodyByChannelRestriction(context.Background(), group,
		[]byte(`{"models":[{"slug":"gpt-5.5"}]}`))
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, `{"models":[{"slug":"gpt-5.5"}]}`, string(unchanged))
}

func TestFetchPinnedOpenAIModelsListFiltersByChannelRestriction(t *testing.T) {
	svc := newCodexModelsAPIKeyTestService(&codexModelsHTTPUpstreamStub{do: func(*http.Request, string, int64, int) (*http.Response, error) {
		return ordinaryModelsUpstreamResponse(`{"data":[{"id":"gpt-5.5"},{"id":"gpt-6"}]}`), nil
	}})
	account := newCodexModelsAPIKeyTestAccount("https://models.example/v1")
	account.Status, account.Schedulable = StatusActive, true
	svc.accountRepo = splitCodexModelsAccountRepo{all: map[int64][]Account{10: {*account}}}
	svc.channelService = newTestChannelService(makeStandardRepo(Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{10},
		RestrictModels: true,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-5.5"}},
		},
	}, map[int64]string{10: PlatformOpenAI}))
	group := &Group{
		ID:                        10,
		Platform:                  PlatformOpenAI,
		CodexModelsManifestConfig: GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{account.ID}},
		ModelAllowlist:            GroupModelAllowlist{},
	}
	response, _, err := svc.FetchPinnedOpenAIModelsList(context.Background(), group, 3, "")
	require.NoError(t, err)
	require.Contains(t, string(response.Body), `"id":"gpt-5.5"`)
	require.NotContains(t, string(response.Body), `"id":"gpt-6"`)
}

func TestFilterModelsAllowedByRestriction_AllFilteredReturnsNil(t *testing.T) {
	t.Parallel()

	ch := Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{10},
		RestrictModels: true,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-5.5"}},
		},
	}
	svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI}))
	got := svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI, []string{"gpt-6", "gpt-7"})
	require.Nil(t, got, "all-filtered result must be nil so callers checking models == nil do not treat it as a closed empty catalog")
}

func TestUpstreamPlatformForModel_UpstreamRestrictModelsPreservesAliasRouting(t *testing.T) {
	groupID := int64(10)
	ch := Channel{
		ID:                 1,
		Status:             StatusActive,
		GroupIDs:           []int64{groupID},
		RestrictModels:     true,
		BillingModelSource: BillingModelSourceUpstream,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-5.5"}},
		},
	}
	channelSvc := newTestChannelService(makeStandardRepo(ch, map[int64]string{groupID: PlatformOpenAI}))
	svc := &GatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				groupID: {{
					ID:       101,
					Platform: PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"public-alias": "gpt-5.5",
						},
					},
				}},
			},
		},
		channelService: channelSvc,
	}

	// upstream billing is checked per account after mapping, so the listing
	// keeps the public alias instead of hiding it by its unpriced public name.
	require.Equal(t, []string{"public-alias"}, svc.GetAvailableModels(context.Background(), &groupID, PlatformOpenAI))
	require.Equal(t, groupCatalogModelPresent, svc.groupCatalogHasRequestedModel(context.Background(), groupID, "public-alias"))

	key := &APIKey{GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, Status: StatusActive}}
	platform, ok := svc.UpstreamPlatformForModel(context.Background(), key, "public-alias")
	require.True(t, ok)
	require.Equal(t, PlatformOpenAI, platform)
}

func TestFilterModelsAllowedByRestriction_MatchesChannelCacheRules(t *testing.T) {
	t.Parallel()

	t.Run("wildcard mapping follows channelCache lexicographic first-match", func(t *testing.T) {
		ch := Channel{
			ID:                 1,
			Status:             StatusActive,
			GroupIDs:           []int64{10},
			RestrictModels:     true,
			BillingModelSource: BillingModelSourceChannelMapped,
			ModelPricing: []ChannelModelPricing{
				{Platform: PlatformOpenAI, Models: []string{"gpt-allowed"}},
			},
			ModelMapping: map[string]map[string]string{
				PlatformOpenAI: {
					"gpt-*":  "gpt-allowed",
					"gpt-5*": "gpt-blocked",
				},
			},
		}
		svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI}))
		resolved := svc.ResolveChannelMapping(context.Background(), 10, "gpt-5-mini")
		require.Equal(t, "gpt-allowed", resolved.MappedModel)
		require.False(t, svc.IsModelRestricted(context.Background(), 10, resolved.MappedModel))
		require.Equal(t, []string{"gpt-5-mini"},
			svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI, []string{"gpt-5-mini"}))
	})

	t.Run("composite checks exact match across all platforms before wildcard", func(t *testing.T) {
		ch := Channel{
			ID:                 2,
			Status:             StatusActive,
			GroupIDs:           []int64{11},
			RestrictModels:     true,
			BillingModelSource: BillingModelSourceChannelMapped,
			ModelPricing: []ChannelModelPricing{
				{Platform: PlatformOpenAI, Models: []string{"gpt-allowed"}},
			},
			ModelMapping: map[string]map[string]string{
				PlatformOpenAI:    {"gpt-*": "gpt-blocked"},
				PlatformAnthropic: {"gpt-5": "gpt-allowed"},
			},
		}
		svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{11: PlatformComposite}))
		resolved := svc.ResolveChannelMapping(context.Background(), 11, "gpt-5")
		require.Equal(t, "gpt-allowed", resolved.MappedModel)
		require.False(t, svc.IsModelRestricted(context.Background(), 11, resolved.MappedModel))
		require.Equal(t, []string{"gpt-5"},
			svc.FilterModelsAllowedByRestriction(context.Background(), 11, PlatformComposite, []string{"gpt-5"}))
	})

	t.Run("unicode dash and case collision honors preferMappingSourceKey", func(t *testing.T) {
		ch := Channel{
			ID:                 3,
			Status:             StatusActive,
			GroupIDs:           []int64{12},
			RestrictModels:     true,
			BillingModelSource: BillingModelSourceChannelMapped,
			ModelPricing: []ChannelModelPricing{
				{Platform: PlatformOpenAI, Models: []string{"allowed-target"}},
			},
			ModelMapping: map[string]map[string]string{
				PlatformOpenAI: {
					"qwen3.8\u2011foo": "blocked-target",
					"QWEN3.8-FOO":      "blocked-case-target",
					"qwen3.8-foo":      "allowed-target",
				},
			},
		}
		svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{12: PlatformOpenAI}))
		resolved := svc.ResolveChannelMapping(context.Background(), 12, "qwen3.8\u2011foo")
		require.Equal(t, "allowed-target", resolved.MappedModel)
		require.Equal(t, []string{"qwen3.8\u2011foo"},
			svc.FilterModelsAllowedByRestriction(context.Background(), 12, PlatformOpenAI, []string{"qwen3.8\u2011foo"}))
	})

	t.Run("wildcard pricing matches expandPricingToCache untrimmed HasSuffix", func(t *testing.T) {
		ch := Channel{
			ID:                 4,
			Status:             StatusActive,
			GroupIDs:           []int64{13},
			RestrictModels:     true,
			BillingModelSource: BillingModelSourceRequested,
			ModelPricing: []ChannelModelPricing{
				{Platform: PlatformOpenAI, Models: []string{"gpt-5* "}},
			},
		}
		svc := newTestChannelService(makeStandardRepo(ch, map[int64]string{13: PlatformOpenAI}))
		require.True(t, svc.IsModelRestricted(context.Background(), 13, "gpt-5-mini"))
		require.Nil(t, svc.FilterModelsAllowedByRestriction(context.Background(), 13, PlatformOpenAI, []string{"gpt-5-mini"}))
	})
}

func TestChannelMappedTargetForPlaza_CollisionAndCompositeOrder(t *testing.T) {
	t.Parallel()

	ch := &Channel{
		ModelMapping: map[string]map[string]string{
			PlatformOpenAI: {
				"gpt-*":            "openai-wild",
				"qwen3.8\u2011foo": "unicode-target",
				"QWEN3.8-FOO":      "upper-target",
				"qwen3.8-foo":      "ascii-target",
			},
			PlatformAnthropic: {
				"gpt-5": "anthropic-exact",
			},
		},
	}
	require.Equal(t, "ascii-target", channelMappedTargetForPlaza(ch, PlatformOpenAI, "qwen3.8\u2011foo"))
	require.Equal(t, "anthropic-exact", channelMappedTargetForPlaza(ch, PlatformComposite, "gpt-5"))
	require.Equal(t, "openai-wild", channelMappedTargetForPlaza(ch, PlatformComposite, "gpt-6"))
}

func TestFilterCodexManifestBodyByChannelRestriction_PreservesEmptyAndMalformedEntries(t *testing.T) {
	t.Parallel()

	ch := Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{10},
		RestrictModels: true,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-5.5"}},
		},
	}
	channelSvc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI}))
	svc := &OpenAIGatewayService{channelService: channelSvc}
	group := &Group{ID: 10, Platform: PlatformOpenAI}

	body := []byte(`{"models":[{"slug":"gpt-5.5"},{"slug":""},{"slug":"gpt-6"},"not-an-object"]}`)
	filtered, changed, err := svc.filterCodexManifestBodyByChannelRestriction(context.Background(), group, body)
	require.NoError(t, err)
	require.True(t, changed)
	require.Contains(t, string(filtered), `"slug":"gpt-5.5"`)
	require.Contains(t, string(filtered), `"slug":""`)
	require.Contains(t, string(filtered), `"not-an-object"`)
	require.NotContains(t, string(filtered), `"slug":"gpt-6"`)
}

func TestCodexGroupModelsETagCacheKey_TracksChannelCacheVersion(t *testing.T) {
	ch := Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{10},
		RestrictModels: true,
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-5.5"}},
		},
	}
	channelSvc := newTestChannelService(makeStandardRepo(ch, map[int64]string{10: PlatformOpenAI}))
	svc := &OpenAIGatewayService{channelService: channelSvc}
	group := &Group{ID: 10, Platform: PlatformOpenAI}

	_, err := channelSvc.buildCache(context.Background())
	require.NoError(t, err)
	svc.RememberGroupCodexModelsETag(group, `"etag-v1"`)
	require.Equal(t, `"etag-v1"`, svc.CachedGroupCodexModelsETag(group))

	channelSvc.clearCache()
	require.Empty(t, svc.CachedGroupCodexModelsETag(group))
}

// Ported scenarios from upstream Wei-Shaw/sub2api#9561.
func TestFilterModelsAllowedByRestriction_UpstreamSourceKeepsAliasesAndAnthropicLongContext(t *testing.T) {
	t.Parallel()

	upstreamCh := Channel{
		ID:                 1,
		Status:             StatusActive,
		GroupIDs:           []int64{10},
		RestrictModels:     true,
		BillingModelSource: BillingModelSourceUpstream,
		ModelPricing:       []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"priced"}}},
	}
	svc := newTestChannelService(makeStandardRepo(upstreamCh, map[int64]string{10: PlatformOpenAI}))
	models := []string{"alias", "priced", "provider/unpriced"}
	require.Equal(t, models, svc.FilterModelsAllowedByRestriction(context.Background(), 10, PlatformOpenAI, models),
		"upstream billing is decided per account after mapping; listings must not drop aliases by public name")

	anthropicCh := Channel{
		ID:                 2,
		Status:             StatusActive,
		GroupIDs:           []int64{20},
		RestrictModels:     true,
		BillingModelSource: BillingModelSourceRequested,
		ModelPricing:       []ChannelModelPricing{{Platform: PlatformAnthropic, Models: []string{"claude-sonnet-4-6"}}},
	}
	anthropicSvc := newTestChannelService(makeStandardRepo(anthropicCh, map[int64]string{20: PlatformAnthropic}))
	require.Equal(t, []string{"claude-sonnet-4-6[1m]", "claude-sonnet-4-6"},
		anthropicSvc.FilterModelsAllowedByRestriction(context.Background(), 20, PlatformAnthropic,
			[]string{"claude-sonnet-4-6[1m]", "claude-sonnet-4-6", "claude-opus-4-6[1m]"}),
		"anthropic dispatch strips the [1m] selector before the restriction check")
}

func TestGetAvailableModelsForListing_ReportsChannelEmptiedCatalog(t *testing.T) {
	groupID := int64(10)
	ch := Channel{
		ID:             1,
		Status:         StatusActive,
		GroupIDs:       []int64{groupID},
		RestrictModels: true,
		ModelPricing:   []ChannelModelPricing{{Platform: PlatformOpenAI, Models: []string{"gpt-5.5"}}},
	}
	svc := &GatewayService{
		accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{groupID: {{
			ID:          101,
			Platform:    PlatformOpenAI,
			Credentials: map[string]any{"model_mapping": map[string]any{"unpriced-only": "unpriced-only"}},
		}}}},
		channelService: newTestChannelService(makeStandardRepo(ch, map[int64]string{groupID: PlatformOpenAI})),
	}
	models, emptied := svc.GetAvailableModelsForListing(context.Background(), &groupID, PlatformOpenAI)
	require.Empty(t, models)
	require.True(t, emptied)

	otherGroup := int64(11)
	models, emptied = svc.GetAvailableModelsForListing(context.Background(), &otherGroup, PlatformOpenAI)
	require.Empty(t, models)
	require.False(t, emptied, "an empty raw catalog is not a channel-emptied catalog")
}
