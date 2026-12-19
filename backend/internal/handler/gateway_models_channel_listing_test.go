package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Scenarios ported from upstream Wei-Shaw/sub2api#9561: client catalogs are
// the intersection of account candidates, the group allowlist and the
// channel restrict_models rules, for both /v1/models and the Codex manifest.

func channelListingHandlerForTest(groupID int64, platform string, ch service.Channel, accounts []service.Account) *GatewayHandler {
	channelSvc := service.NewChannelService(&gatewayModelsChannelRepoStub{
		channels:       []service.Channel{ch},
		groupPlatforms: map[int64]string{groupID: platform},
	}, nil, nil, nil, nil)
	return newGatewayModelsHandlerForTestWithChannelService(
		&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{groupID: accounts}}, channelSvc)
}

func listedModelIDsForTest(t *testing.T, h *GatewayHandler, group *service.Group, codex bool) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
	if codex {
		h.CodexModels(c)
		require.Equal(t, http.StatusOK, rec.Code)
		var got codexModelsResponseForTest
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		return codexModelSlugsForTest(got.Models)
	}
	h.Models(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var got gatewayModelsResponseForTest
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.NotNil(t, got.Data)
	return modelIDsForTest(got.Data)
}

func TestGatewayModels_ChannelRestrictionIntersectsCatalogs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 42
	const platform = service.PlatformDeepseek
	accounts := []service.Account{{ID: 1, Platform: platform, Type: service.AccountTypeAPIKey, Credentials: map[string]any{
		"model_mapping": map[string]any{"alias": "internal", "priced": "priced", "provider/unpriced": "unpriced"},
	}}}
	for _, tc := range []struct {
		name, source string
		unrestricted bool
		allowlist    []string
		want         []string
	}{
		{"channel_mapped hits wildcard pricing and keeps alias", service.BillingModelSourceChannelMapped, false, nil, []string{"alias", "priced"}},
		{"requested checks the public name, not the mapped target", service.BillingModelSourceRequested, false, nil, []string{"priced"}},
		{"response_model follows the dispatch pre-check", service.BillingModelSourceResponse, false, nil, []string{"alias", "priced"}},
		{"group allowlist intersects channel restriction", service.BillingModelSourceChannelMapped, false, []string{"provider/*", "alias"}, []string{"alias"}},
		{"empty intersection does not fall back to defaults", service.BillingModelSourceRequested, false, []string{"alias"}, []string{}},
		{"upstream source does not drop aliases by public name", service.BillingModelSourceUpstream, false, nil, []string{"alias", "priced", "provider/unpriced"}},
		{"restriction disabled keeps the catalog", service.BillingModelSourceChannelMapped, true, nil, []string{"alias", "priced", "provider/unpriced"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := service.Channel{
				ID: 1, Status: service.StatusActive, GroupIDs: []int64{groupID},
				RestrictModels: !tc.unrestricted, BillingModelSource: tc.source,
				ModelMapping: map[string]map[string]string{platform: {"alias": "public-target"}},
				ModelPricing: []service.ChannelModelPricing{{Platform: platform, Models: []string{"public-*", "priced"}}},
			}
			h := channelListingHandlerForTest(groupID, platform, ch, accounts)
			group := &service.Group{
				ID: groupID, Platform: platform,
				ModelAllowlist: service.GroupModelAllowlist{Enabled: tc.allowlist != nil, Models: tc.allowlist},
			}
			for _, codex := range []bool{false, true} {
				require.ElementsMatch(t, tc.want, listedModelIDsForTest(t, h, group, codex), "codex=%v", codex)
			}
		})
	}
}

func TestGatewayModels_ChannelEmptiedCatalogDoesNotFallBackToDefaults(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 43
	priced := openai.DefaultModels[0].ID
	ch := service.Channel{
		ID: 1, Status: service.StatusActive, GroupIDs: []int64{groupID}, RestrictModels: true,
		ModelPricing: []service.ChannelModelPricing{{Platform: service.PlatformOpenAI, Models: []string{priced}}},
	}
	// The only account serves an unpriced closed mapping, so it cannot serve
	// the priced static default either.
	accounts := []service.Account{{ID: 1, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Credentials: map[string]any{
		"model_mapping": map[string]any{"unpriced-only": "unpriced-only"},
	}}}
	h := channelListingHandlerForTest(groupID, service.PlatformOpenAI, ch, accounts)
	for _, allowlist := range [][]string{nil, {priced, "unpriced-only"}} {
		group := &service.Group{
			ID: groupID, Platform: service.PlatformOpenAI,
			ModelAllowlist: service.GroupModelAllowlist{Enabled: allowlist != nil, Models: allowlist},
		}
		for _, codex := range []bool{false, true} {
			require.Empty(t, listedModelIDsForTest(t, h, group, codex), "allowlist=%v codex=%v", allowlist, codex)
		}
	}

	// Without account models the priced static defaults remain the catalog.
	empty := channelListingHandlerForTest(groupID, service.PlatformOpenAI, ch, nil)
	group := &service.Group{ID: groupID, Platform: service.PlatformOpenAI}
	require.Equal(t, []string{priced}, listedModelIDsForTest(t, empty, group, false))
}

func TestGatewayModels_ChannelRestrictionRetrieveSingleModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 44
	ch := service.Channel{
		ID: 1, Status: service.StatusActive, GroupIDs: []int64{groupID}, RestrictModels: true,
		ModelPricing: []service.ChannelModelPricing{{Platform: service.PlatformDeepseek, Models: []string{"priced"}}},
	}
	accounts := []service.Account{{ID: 1, Platform: service.PlatformDeepseek, Type: service.AccountTypeAPIKey, Credentials: map[string]any{
		"model_mapping": map[string]any{"priced": "priced", "blocked": "blocked"},
	}}}
	h := channelListingHandlerForTest(groupID, service.PlatformDeepseek, ch, accounts)
	group := &service.Group{ID: groupID, Platform: service.PlatformDeepseek}
	retrieve := func(id string) int {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models/"+id, nil)
		c.Params = gin.Params{{Key: "model", Value: id}}
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group})
		h.Models(c)
		return rec.Code
	}
	require.Equal(t, http.StatusOK, retrieve("priced"))
	require.Equal(t, http.StatusNotFound, retrieve("blocked"))
}
