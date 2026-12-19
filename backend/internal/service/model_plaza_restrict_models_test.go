//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestListPlazaGroups_ChannelRestrictModelsFiltersChannelAndAccountModels(t *testing.T) {
	ch := plazaPricedChannel(1, "self-op", []int64{10}, PlatformOpenAI, "gpt-5.6", "gpt-5.5")
	ch.RestrictModels = true
	ch.BillingModelSource = BillingModelSourceChannelMapped
	ch.ModelMapping = map[string]map[string]string{
		PlatformOpenAI: {
			"alias-ok":      "gpt-5.6",
			"alias-blocked": "gpt-6",
		},
	}
	groups := []Group{{ID: 10, Name: "self-op", Platform: PlatformOpenAI, RateMultiplier: 1}}
	svc := newPlazaService([]Channel{ch}, groups, nil)
	svc.SetListedModelCatalog(stubPlazaListedModels{models: map[string][]string{
		PlatformOpenAI: {"gpt-5.6", "gpt-5.5", "gpt-6", "gpt-6-sol", "alias-ok", "alias-blocked"},
	}})

	out, err := svc.ListGroups(context.Background())
	require.NoError(t, err)
	require.Len(t, out, 1)
	names := make([]string, 0, len(out[0].Models))
	for _, model := range out[0].Models {
		names = append(names, model.Name)
	}
	require.Equal(t, []string{"alias-ok", "gpt-5.5", "gpt-5.6"}, names)
}
