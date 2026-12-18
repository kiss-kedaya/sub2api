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
