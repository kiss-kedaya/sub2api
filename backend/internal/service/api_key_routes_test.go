package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCandidateGroupIDs(t *testing.T) {
	id := int64(7)
	key := &APIKey{GroupID: &id, RouteGroupIDs: []int64{7, 8, 8, 0, 9}}
	require.Equal(t, []int64{7, 8, 9}, key.CandidateGroupIDs())

	plain := &APIKey{GroupID: &id}
	require.Equal(t, []int64{7}, plain.CandidateGroupIDs())
}

// 管理端「智能路由 / 单分组」徽章与网关选路共用同一判定：
// 去重后的候选分组多于一个才算智能路由，绝不能前端自己数 group_ids。
func TestAPIKeyRouteMode(t *testing.T) {
	require.Equal(t, APIKeyRouteModeNone, (*APIKey)(nil).RouteMode())
	require.Equal(t, 0, (*APIKey)(nil).RouteGroupCount())
	require.False(t, (*APIKey)(nil).IsSmartRouting())

	id := int64(7)
	require.Equal(t, APIKeyRouteModeSingle, (&APIKey{GroupID: &id}).RouteMode())
	require.Equal(t, 1, (&APIKey{GroupID: &id}).RouteGroupCount())
	require.False(t, (&APIKey{GroupID: &id}).IsSmartRouting())

	// 候选列表重复项去重后只有一个分组时仍是单分组。
	require.Equal(t, APIKeyRouteModeSingle, (&APIKey{GroupID: &id, RouteGroupIDs: []int64{7, 7}}).RouteMode())

	smart := &APIKey{GroupID: &id, RouteGroupIDs: []int64{7, 8, 8, 9}}
	require.Equal(t, APIKeyRouteModeSmart, smart.RouteMode())
	require.True(t, smart.IsSmartRouting())
	require.Equal(t, 3, smart.RouteGroupCount())

	// 非法候选值被 CandidateGroupIDs 过滤后没有任何有效分组 → none。
	require.Equal(t, APIKeyRouteModeNone, (&APIKey{RouteGroupIDs: []int64{0, -1}}).RouteMode())
}

func TestUsesRequestTargetPlatform(t *testing.T) {
	id := int64(7)
	require.False(t, (*APIKey)(nil).UsesRequestTargetPlatform())
	require.False(t, (&APIKey{GroupID: &id, Group: &Group{ID: 7, Platform: PlatformAnthropic}}).UsesRequestTargetPlatform())
	require.True(t, (&APIKey{
		GroupID:       &id,
		RouteGroupIDs: []int64{7, 8},
		Group:         &Group{ID: 7, Platform: PlatformAnthropic},
	}).UsesRequestTargetPlatform())
	require.True(t, (&APIKey{Group: &Group{Platform: PlatformComposite}}).UsesRequestTargetPlatform())
}

func TestGroupUsableForRequest(t *testing.T) {
	require.True(t, groupUsableForRequest(nil, PlatformOpenAI, "gpt-5"))
	require.True(t, groupUsableForRequest(&Group{Platform: PlatformAnthropic}, PlatformAnthropic, "claude-sonnet-4-6"))
	require.False(t, groupUsableForRequest(&Group{Platform: PlatformAnthropic}, PlatformOpenAI, "gpt-5"))
	require.True(t, groupUsableForRequest(&Group{Platform: PlatformOpenAI}, PlatformOpenAI, "gpt-5"))
	require.True(t, groupUsableForRequest(&Group{Platform: PlatformComposite}, PlatformOpenAI, "gpt-5"))

	restricted := &Group{
		Platform:       PlatformOpenAI,
		ModelAllowlist: GroupModelsListConfig{Enabled: true, Models: []string{"gpt-5"}},
	}
	require.True(t, groupUsableForRequest(restricted, PlatformOpenAI, "gpt-5"))
	require.False(t, groupUsableForRequest(restricted, PlatformOpenAI, "gpt-5.4"))

	geminiLabeled := &Group{Platform: PlatformGemini}
	require.False(t, groupUsableForRequest(geminiLabeled, PlatformOpenAI, "gemini-3.8-flash"))
	require.True(t, groupUsableForRequest(geminiLabeled, PlatformOpenAI, "gemini-3.8-flash", map[string]struct{}{PlatformOpenAI: {}}))
	require.True(t, groupUsableForRequest(geminiLabeled, PlatformGemini, "gemini-3.8-flash"))
}

func TestGroupAllowsRequestedModel(t *testing.T) {
	require.True(t, groupAllowsRequestedModel(nil, "gpt-5"))
	require.True(t, groupAllowsRequestedModel(&Group{}, "gpt-5"))

	restricted := &Group{ModelAllowlist: GroupModelsListConfig{Enabled: true, Models: []string{"gpt-5", "codex-mini"}}}
	require.True(t, groupAllowsRequestedModel(restricted, "gpt-5"))
	require.True(t, groupAllowsRequestedModel(restricted, "GPT-5"))
	require.False(t, groupAllowsRequestedModel(restricted, "claude-opus-4"))
	require.False(t, groupAllowsRequestedModel(restricted, ""))

	grokList := &Group{ModelAllowlist: GroupModelsListConfig{Enabled: true, Models: []string{"grok-4.6", "grok-*"}}}
	require.True(t, groupAllowsRequestedModel(grokList, "grok-4.6"))
	require.True(t, groupAllowsRequestedModel(grokList, "grok-4.5"))
	require.False(t, groupAllowsRequestedModel(grokList, "gemini-3.8-flash"))
	require.False(t, groupAllowsRequestedModel(grokList, "__mirasim_wire_probe_model__"))
}

func TestIsOpenAICompatibleUpstreamPlatform(t *testing.T) {
	require.True(t, isOpenAICompatibleUpstreamPlatform("openai"))
	require.True(t, isOpenAICompatibleUpstreamPlatform("grok"))
	require.True(t, isOpenAICompatibleUpstreamPlatform("kimi"))
	require.True(t, isOpenAICompatibleUpstreamPlatform("zhipu"))
	require.True(t, isOpenAICompatibleUpstreamPlatform("deepseek"))
	require.True(t, isOpenAICompatibleUpstreamPlatform("minimax"))
	require.True(t, isOpenAICompatibleUpstreamPlatform("cline"))
	require.True(t, isOpenAICompatibleUpstreamPlatform("command_code"))
	require.False(t, isOpenAICompatibleUpstreamPlatform("anthropic"))
	require.False(t, isOpenAICompatibleUpstreamPlatform("gemini"))
}

func TestNormalizeAPIKeyGroupIDs(t *testing.T) {
	first := int64(1)
	ids, primary, err := normalizeAPIKeyGroupIDs(&first, []int64{1, 2, 3})
	require.NoError(t, err)
	require.Equal(t, []int64{1, 2, 3}, ids)
	require.Equal(t, int64(1), *primary)

	_, _, err = normalizeAPIKeyGroupIDs(&first, []int64{2, 1})
	require.Error(t, err)

	_, _, err = normalizeAPIKeyGroupIDs(nil, []int64{1, 1})
	require.Error(t, err)

	many := make([]int64, 30)
	for i := range many {
		many[i] = int64(i + 1)
	}
	ids, primary, err = normalizeAPIKeyGroupIDs(nil, many)
	require.NoError(t, err)
	require.Equal(t, many, ids)
	require.Equal(t, int64(1), *primary)

	// Unbinding via nil group_id and empty group_ids remains valid.
	ids, primary, err = normalizeAPIKeyGroupIDs(nil, []int64{})
	require.NoError(t, err)
	require.Nil(t, ids)
	require.Nil(t, primary)

	// Single group_id with empty group_ids binds that group.
	ids, primary, err = normalizeAPIKeyGroupIDs(&first, []int64{})
	require.NoError(t, err)
	require.Equal(t, []int64{1}, ids)
	require.Equal(t, int64(1), *primary)

	// Non-positive group_id or group_ids entries must be rejected with 400.
	zero := int64(0)
	neg := int64(-1)
	for _, tc := range []struct {
		name     string
		groupID  *int64
		groupIDs []int64
	}{
		{name: "group_id zero", groupID: &zero},
		{name: "group_id negative", groupID: &neg},
		{name: "group_id zero with valid group_ids", groupID: &zero, groupIDs: []int64{1, 2}},
		{name: "group_ids contains zero only", groupIDs: []int64{0}},
		{name: "group_ids contains negative only", groupIDs: []int64{-1}},
		{name: "group_ids contains valid and zero", groupIDs: []int64{1, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := normalizeAPIKeyGroupIDs(tc.groupID, tc.groupIDs)
			require.Error(t, err)
			require.Contains(t, err.Error(), "API_KEY_GROUP_ID_INVALID")
		})
	}
}

func TestShouldContinueAlongKeyRoutes(t *testing.T) {
	require.True(t, shouldContinueAlongKeyRoutes(ErrNoAvailableAccounts))
	require.True(t, shouldContinueAlongKeyRoutes(ErrSchedulerCacheNotReady))
	require.True(t, shouldContinueAlongKeyRoutes(ErrClaudeCodeOnly))
	require.True(t, shouldContinueAlongKeyRoutes(ErrNoAvailableCompactAccounts))
	require.True(t, shouldContinueAlongKeyRoutes(ErrOpenAIVideoReadUnsupported))
	require.True(t, shouldContinueAlongKeyRoutes(ErrOpenAIFilesUnsupported))
	require.True(t, shouldContinueAlongKeyRoutes(ErrGroupNotFound))
	require.False(t, shouldContinueAlongKeyRoutes(nil))
	require.False(t, shouldContinueAlongKeyRoutes(ErrAPIKeyNotFound))
}

func TestHydrateAPIKeyGroupRequiresFullGroup(t *testing.T) {
	id := int64(1)
	key := &APIKey{GroupID: &id, Group: &Group{ID: 1, RateMultiplier: 1}}

	out, err := hydrateAPIKeyGroup(context.Background(), key, 1, nil)
	require.NoError(t, err)
	require.Equal(t, key, out)

	_, err = hydrateAPIKeyGroup(context.Background(), key, 2, nil)
	require.ErrorIs(t, err, ErrSchedulerCacheNotReady)

	out, err = hydrateAPIKeyGroup(context.Background(), key, 2, func(_ context.Context, gid int64) (*Group, error) {
		return &Group{ID: gid, RateMultiplier: 2}, nil
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), *out.GroupID)
	require.Equal(t, 2.0, out.Group.RateMultiplier)
	require.Equal(t, 1.0, key.Group.RateMultiplier)
}

func TestAPIKeyRouteIteratorUsesEffectiveFallbackGroup(t *testing.T) {
	primaryID := int64(1)
	fallbackID := int64(2)
	primary := &Group{ID: primaryID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
	fallback := &Group{ID: fallbackID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
	key := &APIKey{User: &User{ID: 7, Status: StatusActive, AllowedGroups: []int64{primaryID, fallbackID}}, GroupID: &primaryID, Group: primary, RouteGroupIDs: []int64{primaryID}}
	routes := newAPIKeyRouteIterator(context.Background(), key, []int64{primaryID}, "gpt-5",
		func(context.Context, *APIKey, int64) (*APIKey, error) { return key, nil },
		func(_ context.Context, routed *APIKey) (*APIKey, error) {
			return cloneAPIKeyWithGroupID(routed, fallback), nil
		},
		func(context.Context, *int64) groupModelsCatalog {
			return groupModelsCatalog{byPlatform: map[string][]string{PlatformOpenAI: {"gpt-5"}}, platforms: map[string]struct{}{PlatformOpenAI: {}}}
		},
		func(context.Context, int64, string) ChannelMappingResult {
			return ChannelMappingResult{}
		}, nil)
	candidate, ok := routes.next()
	require.True(t, ok)
	require.Equal(t, fallbackID, *candidate.key.GroupID)
	require.Equal(t, fallbackID, candidate.key.Group.ID)
}

func TestGatewayRouteCandidateUsesOfficialClaudeFallbackGroup(t *testing.T) {
	primaryID := int64(11)
	fallbackID := int64(12)
	primary := &Group{ID: primaryID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, ClaudeCodeOnly: true, FallbackGroupID: &fallbackID}
	fallback := &Group{ID: fallbackID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}
	snapshot, _ := newSmartRouteCoreSnapshot([]*Group{primary, fallback})
	svc := &GatewayService{schedulerSnapshot: snapshot}
	key := &APIKey{User: &User{ID: 7, Status: StatusActive, AllowedGroups: []int64{primaryID, fallbackID}}, GroupID: &primaryID, Group: primary, RouteGroupIDs: []int64{primaryID}}

	ctx := withSchedulerSnapshotOnly(SetClaudeCodeClient(context.Background(), false))
	routed, err := svc.resolveAPIKeyRouteCandidate(ctx, key)
	require.NoError(t, err)
	require.Equal(t, fallbackID, *routed.GroupID)
	require.Equal(t, fallback, routed.Group)
}

func TestResolveAPIKeyRouteGroupRestoresTaskGroup(t *testing.T) {
	primaryID := int64(1)
	key := &APIKey{
		GroupID:       &primaryID,
		RouteGroupIDs: []int64{1, 2},
		Group:         &Group{ID: 1, Platform: PlatformGrok, RateMultiplier: 1},
	}
	svc := &OpenAIGatewayService{channelService: &ChannelService{
		groupRepo: &routeGroupRepoForTest{group: &Group{ID: 2, Platform: PlatformGrok, RateMultiplier: 2}},
	}}

	routed, err := svc.ResolveAPIKeyRouteGroup(context.Background(), key, 2)
	require.NoError(t, err)
	require.Equal(t, int64(2), *routed.GroupID)
	require.Equal(t, int64(2), routed.Group.ID)
	require.Equal(t, 1.0, key.Group.RateMultiplier)
	key.RouteGroupIDs = []int64{1}
	routed, err = svc.ResolveAPIKeyRouteGroup(context.Background(), key, 2)
	require.NoError(t, err, "an accepted task retains its billing group after key edits")
	require.Equal(t, int64(2), routed.Group.ID)
}

type routeGroupRepoForTest struct {
	GroupRepository
	group *Group
}

func (r *routeGroupRepoForTest) GetByIDLite(context.Context, int64) (*Group, error) {
	return r.group, nil
}

func TestGroupPlatformFitsRequest(t *testing.T) {
	require.True(t, groupPlatformFitsRequest("anthropic", "anthropic"))
	require.False(t, groupPlatformFitsRequest("openai", "anthropic"))
	require.False(t, groupPlatformFitsRequest("anthropic", "openai"))
	require.True(t, groupPlatformFitsRequest("antigravity", "anthropic"))
	require.True(t, groupPlatformFitsRequest("", "openai"))
}

func TestModelsAdmitRequestedModel(t *testing.T) {
	require.True(t, modelsAdmitRequestedModel([]string{"gemini-3.8-flash"}, "gemini-3.8-flash"))
	require.False(t, modelsAdmitRequestedModel([]string{"grok-4.6", "grok-4.5"}, "gemini-3.8-flash"))
	require.True(t, modelsAdmitRequestedModel([]string{"gpt-*"}, "gpt-5.4"))
	require.False(t, modelsAdmitRequestedModel(nil, "gemini-3.8-flash"))
	require.False(t, modelsAdmitRequestedModel([]string{"grok-4.6"}, ""))
}

func TestGroupCatalogHasRequestedModel_SkipsGrokForGeminiFlash(t *testing.T) {
	grokID := int64(1)
	geminiID := int64(2)
	svc := &GatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				grokID: {{
					ID:       10,
					Platform: PlatformGrok,
				}},
				geminiID: {{
					ID:       20,
					Platform: PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"gemini-3.8-flash": "gemini-3.8-flash",
						},
					},
				}},
			},
		},
	}

	require.Equal(t, groupCatalogModelAbsent, svc.groupCatalogHasRequestedModel(context.Background(), grokID, "gemini-3.8-flash"))
	require.Equal(t, groupCatalogModelPresent, svc.groupCatalogHasRequestedModel(context.Background(), geminiID, "gemini-3.8-flash"))
	require.Equal(t, groupCatalogModelAbsent, svc.groupCatalogHasRequestedModel(context.Background(), grokID, "__mirasim_wire_probe_model__"))
	require.Equal(t, groupCatalogModelAbsent, svc.groupCatalogHasRequestedModel(context.Background(), grokID, ""))
}

func TestGroupCatalogUsableForRequest_OpenAICompatibleGrokDoesNotClaimGemini(t *testing.T) {
	grokID := int64(1)
	svc := &GatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				grokID: {{ID: 10, Platform: PlatformGrok}},
			},
		},
		groupRepo: &groupLookupHotpathRepoStub{
			group: &Group{
				ID:             grokID,
				Platform:       PlatformGrok,
				ModelAllowlist: GroupModelsListConfig{Enabled: true, Models: []string{"grok-4.6"}},
			},
		},
	}

	require.False(t, svc.groupCatalogUsableForRequest(context.Background(), grokID, PlatformOpenAI, "gemini-3.8-flash"))
	require.True(t, svc.groupCatalogUsableForRequest(context.Background(), grokID, PlatformOpenAI, "grok-4.6"))
	require.False(t, svc.groupCatalogUsableForRequest(context.Background(), grokID, PlatformOpenAI, ""))
	require.False(t, svc.groupCatalogUsableForRequest(context.Background(), grokID, PlatformOpenAI, "__mirasim_wire_probe_model__"))
}

func TestUpstreamPlatformForModel_DoesNotGuessFromModelName(t *testing.T) {
	openaiID := int64(1)
	svc := &GatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				openaiID: {{
					ID:       10,
					Platform: PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4"},
					},
				}},
			},
		},
	}
	key := &APIKey{GroupID: &openaiID, Group: &Group{ID: openaiID, Platform: PlatformOpenAI, Status: StatusActive}}

	platform, ok := svc.UpstreamPlatformForModel(context.Background(), key, "grok-imagine-video-1.5")
	require.False(t, ok)
	require.Empty(t, platform)

	platform, ok = svc.UpstreamPlatformForModel(context.Background(), key, "gpt-5.4")
	require.True(t, ok)
	require.Equal(t, PlatformOpenAI, platform)
}

func TestUpstreamPlatformForModel_GeminiGroupOpenAIAccount(t *testing.T) {
	geminiID := int64(2)
	svc := &GatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				geminiID: {{
					ID:       20,
					Platform: PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"gemini-3.8-flash": "gemini-3.8-flash"},
					},
				}},
			},
		},
	}
	key := &APIKey{GroupID: &geminiID, Group: &Group{ID: geminiID, Platform: PlatformGemini, Status: StatusActive}}

	platform, ok := svc.UpstreamPlatformForModel(context.Background(), key, "gemini-3.8-flash")
	require.True(t, ok)
	require.Equal(t, PlatformOpenAI, platform)
}

func TestSkipKeyRouteForCatalog(t *testing.T) {
	require.True(t, skipKeyRouteForCatalog(groupCatalogModelAbsent, false))
	require.True(t, skipKeyRouteForCatalog(groupCatalogModelAbsent, true))
	require.False(t, skipKeyRouteForCatalog(groupCatalogModelUnknown, false))
	require.True(t, skipKeyRouteForCatalog(groupCatalogModelUnknown, true))
	require.False(t, skipKeyRouteForCatalog(groupCatalogModelPresent, false))
	require.False(t, skipKeyRouteForCatalog(groupCatalogModelPresent, true))
}

func TestShouldTryKeyRouteGroup_EmptyOpenAIDoesNotStealMappedGemini(t *testing.T) {
	emptyID := int64(1)
	geminiID := int64(2)
	svc := &GatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				emptyID: {{
					ID:       10,
					Platform: PlatformOpenAI,
				}},
				geminiID: {{
					ID:       20,
					Platform: PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"gemini-3.8-flash": "gemini-3.8-flash",
						},
					},
				}},
			},
		},
	}

	require.Equal(t, groupCatalogModelUnknown, svc.groupCatalogHasRequestedModel(context.Background(), emptyID, "gemini-3.8-flash"))
	require.Equal(t, groupCatalogModelPresent, svc.groupCatalogHasRequestedModel(context.Background(), geminiID, "gemini-3.8-flash"))
	require.True(t, keyRouteSiblingHasCatalogedModel(context.Background(), []int64{emptyID, geminiID}, "gemini-3.8-flash", svc.GetAvailableModels))
	require.False(t, svc.shouldTryKeyRouteGroup(context.Background(), emptyID, PlatformOpenAI, "gemini-3.8-flash", true))
	require.True(t, svc.shouldTryKeyRouteGroup(context.Background(), geminiID, PlatformOpenAI, "gemini-3.8-flash", true))
	require.True(t, svc.shouldTryKeyRouteGroup(context.Background(), emptyID, PlatformOpenAI, "gemini-3.8-flash", false))
}

func TestUpstreamPlatformForModel_OpenAIGroupGeminiMapping(t *testing.T) {
	openaiID := int64(32)
	svc := &GatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				openaiID: {{
					ID:       29143,
					Platform: PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{
							"gemini-3.8-flash": "gemini-3.8-flash",
						},
					},
				}},
			},
		},
	}
	key := &APIKey{GroupID: &openaiID, Group: &Group{ID: openaiID, Platform: PlatformOpenAI, Status: StatusActive}}

	platform, ok := svc.UpstreamPlatformForModel(context.Background(), key, "gemini-3.8-flash")
	require.True(t, ok)
	require.Equal(t, PlatformOpenAI, platform)
}

type groupByIDLiteStub struct {
	GroupRepository
	groups map[int64]*Group
}

func (s *groupByIDLiteStub) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	if s != nil && s.groups != nil {
		if group := s.groups[id]; group != nil {
			return group, nil
		}
	}
	return nil, ErrGroupNotFound
}

func TestUpstreamPlatformForModel_OpenAIPrimaryPassthroughsUnknownGrokModel(t *testing.T) {
	openaiID := int64(43)
	grokID := int64(25)
	svc := &GatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				openaiID: {{
					ID:       10,
					Platform: PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4"},
					},
				}},
				grokID: {{
					ID:       29131,
					Platform: PlatformGrok,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"grok-4.6": "grok-4.6"},
					},
				}},
			},
		},
		groupRepo: &groupByIDLiteStub{groups: map[int64]*Group{
			openaiID: {ID: openaiID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true},
			grokID:   {ID: grokID, Platform: PlatformGrok, Status: StatusActive, Hydrated: true},
		}},
	}
	key := &APIKey{
		GroupID:       &openaiID,
		Group:         &Group{ID: openaiID, Platform: PlatformOpenAI},
		RouteGroupIDs: []int64{openaiID, grokID},
	}

	platform, ok := svc.UpstreamPlatformForModel(context.Background(), key, "grok-4.7")
	require.True(t, ok)
	require.Equal(t, PlatformGrok, platform)

	require.True(t, svc.shouldTryKeyRouteGroup(context.Background(), grokID, PlatformOpenAI, "grok-4.7", false))
	require.False(t, svc.shouldTryKeyRouteGroup(context.Background(), openaiID, PlatformOpenAI, "grok-4.7", false))
	require.False(t, svc.shouldTryKeyRouteGroup(context.Background(), grokID, PlatformOpenAI, "grok-4.7", true), "later catalog hit still wins over an unlisted grok group")
}

func TestGroupPassthroughsRequestedModel(t *testing.T) {
	grokGroup := &Group{ID: 25, Platform: PlatformGrok}
	openaiGroup := &Group{ID: 43, Platform: PlatformOpenAI}
	allowlisted := &Group{ID: 25, Platform: PlatformGrok, ModelAllowlist: GroupModelsListConfig{Enabled: true, Models: []string{"grok-4.6"}}}

	require.True(t, groupPassthroughsRequestedModel(grokGroup, "grok-4.7", nil))
	require.False(t, groupPassthroughsRequestedModel(openaiGroup, "grok-4.7", map[string]struct{}{PlatformOpenAI: {}}))
	require.True(t, groupPassthroughsRequestedModel(openaiGroup, "gpt-5.9", map[string]struct{}{PlatformOpenAI: {}}))
	require.False(t, groupPassthroughsRequestedModel(allowlisted, "grok-4.7", map[string]struct{}{PlatformGrok: {}}))
	require.False(t, groupPassthroughsRequestedModel(openaiGroup, "grok-imagine-video-1.5", map[string]struct{}{PlatformOpenAI: {}}))
}
