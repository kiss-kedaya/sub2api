package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSelectAlongKeyRoutesImagePermissionUsesCandidate(t *testing.T) {
	groups := []*Group{
		{ID: 1, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true},
		{ID: 2, Platform: PlatformGrok, Status: StatusActive, Hydrated: true, AllowImageGeneration: true},
	}
	accounts := []*Account{
		{ID: 11, Platform: PlatformOpenAI, GroupIDs: []int64{1}, Credentials: map[string]any{"model_mapping": map[string]any{"grok-imagine-image-2.0": "grok-imagine-image-2.0"}}},
		{ID: 12, Platform: PlatformGrok, GroupIDs: []int64{2}, Credentials: map[string]any{"model_mapping": map[string]any{"grok-imagine-image-2.0": "grok-imagine-image-2.0"}}},
	}
	snapshot, _ := newSmartRouteCoreSnapshot(groups, accounts...)
	svc := &OpenAIGatewayService{schedulerSnapshot: snapshot}
	key := &APIKey{User: &User{}, GroupID: &groups[0].ID, Group: groups[0], RouteGroupIDs: []int64{1, 2}}
	var tried []int64
	_, _, _, err := svc.selectAlongKeyRoutes(WithOpenAIImageGenerationIntent(context.Background()), key, []string{PlatformGrok}, "grok-imagine-image-2.0", func(_ context.Context, gid *int64, _ []string, _ string) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		tried = append(tried, *gid)
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, []int64{2}, tried, "disabled primary must not block or receive image traffic")
}

func TestOpenAICatalogModels_UsesMappedGeminiKeys(t *testing.T) {
	gid := int64(32)
	svc := &OpenAIGatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				gid: {{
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

	require.Equal(t, []string{"gemini-3.8-flash"}, svc.catalogModels(context.Background(), &gid, PlatformOpenAI))
	require.Equal(t, groupCatalogModelPresent, groupCatalogHasRequestedModelWith(context.Background(), gid, "gemini-3.8-flash", svc.catalogModels))
}

func TestSelectAlongKeyRoutes_SkipsEmptyOpenAIWhenSiblingMapsGemini(t *testing.T) {
	emptyID := int64(1)
	geminiID := int64(32)
	svc := &OpenAIGatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				emptyID: {{
					ID:       10,
					Platform: PlatformOpenAI,
				}},
				geminiID: {{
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
	primary := emptyID
	groups := []*Group{
		{ID: emptyID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true},
		{ID: geminiID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true},
	}
	repo, ok := svc.accountRepo.(*modelsListAccountRepoStub)
	require.True(t, ok)
	var accounts []*Account
	for gid, items := range repo.byGroup {
		for _, item := range items {
			item.GroupIDs = []int64{gid}
			accounts = append(accounts, &item)
		}
	}
	svc.schedulerSnapshot, _ = newSmartRouteCoreSnapshot(groups, accounts...)
	key := &APIKey{User: &User{}, GroupID: &primary, Group: groups[0], RouteGroupIDs: []int64{emptyID, geminiID}}

	var tried []int64
	_, _, _, err := svc.selectAlongKeyRoutes(context.Background(), key, []string{PlatformOpenAI}, "gemini-3.8-flash", func(_ context.Context, groupID *int64, _ []string, _ string) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		tried = append(tried, *groupID)
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, []int64{geminiID}, tried)
}

func TestSelectAlongKeyRoutes_TriesGrokGroupWhenCatalogMissesNewGrokModel(t *testing.T) {
	openaiID := int64(43)
	grokID := int64(25)
	groups := []*Group{
		{ID: openaiID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true},
		{ID: grokID, Platform: PlatformGrok, Status: StatusActive, Hydrated: true},
	}
	openaiAcc := Account{
		ID: 10, Platform: PlatformOpenAI, GroupIDs: []int64{openaiID},
		Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4"}},
	}
	grokAcc := Account{
		ID: 29131, Platform: PlatformGrok, GroupIDs: []int64{grokID},
		Credentials: map[string]any{"model_mapping": map[string]any{"grok-4.6": "grok-4.6"}},
	}
	svc := &OpenAIGatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				openaiID: {openaiAcc},
				grokID:   {grokAcc},
			},
		},
	}
	svc.schedulerSnapshot, _ = newSmartRouteCoreSnapshot(groups, &openaiAcc, &grokAcc)
	key := &APIKey{User: &User{}, GroupID: &openaiID, Group: groups[0], RouteGroupIDs: []int64{openaiID, grokID}}

	var tried []int64
	_, _, _, err := svc.selectAlongKeyRoutes(context.Background(), key, []string{PlatformOpenAI}, "grok-4.7", func(_ context.Context, groupID *int64, _ []string, _ string) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		tried = append(tried, *groupID)
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	})
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	require.Equal(t, []int64{grokID}, tried)
}

func TestSelectAlongKeyRoutes_DeepSeekBackupClearsPrimaryProfitGate(t *testing.T) {
	openaiID := int64(43)
	deepseekID := int64(36)
	primary := &Group{ID: openaiID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, RateMultiplier: 0.18, ProfitControlEnabled: true}
	backup := &Group{ID: deepseekID, Platform: PlatformDeepseek, Status: StatusActive, Hydrated: true, RateMultiplier: 0.10, ProfitControlEnabled: true}
	openaiAcc := Account{
		ID: 10, Platform: PlatformOpenAI, GroupIDs: []int64{openaiID},
		Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4"}},
	}
	deepseekAcc := Account{
		ID: 29204, Platform: PlatformDeepseek, GroupIDs: []int64{deepseekID},
		Credentials: map[string]any{"model_mapping": map[string]any{"deepseek-v4.1-flash": "deepseek-v4.1-flash"}},
	}
	svc := &OpenAIGatewayService{
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				openaiID:   {openaiAcc},
				deepseekID: {deepseekAcc},
			},
		},
	}
	svc.schedulerSnapshot, _ = newSmartRouteCoreSnapshot([]*Group{primary, backup}, &openaiAcc, &deepseekAcc)
	key := &APIKey{User: &User{}, GroupID: &openaiID, Group: primary, RouteGroupIDs: []int64{openaiID, deepseekID}}
	rate := 1.0
	account := &Account{ID: 29204, Platform: PlatformDeepseek, Type: AccountTypeAPIKey, RateMultiplier: &rate}

	ctx, _ := svc.WithOpenAIRequestPricingContext(profitControlTestCtx(primary), &openaiID)
	vetoed, _ := OpenAIProfitControlVeto(ctx, account)
	require.True(t, vetoed, "entry openai gate must veto deepseek account rate 1.0")

	selection, _, routed, err := svc.selectAlongKeyRoutes(ctx, key, []string{PlatformOpenAI}, "deepseek-v4.1-flash", func(routeCtx context.Context, groupID *int64, _ []string, _ string) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		routeCtx = svc.withOpenAIProfitControlGate(routeCtx, groupID)
		if groupID != nil && *groupID == deepseekID {
			return attachSelectionProfitGate(routeCtx, &AccountSelectionResult{Account: account, Acquired: true}), OpenAIAccountScheduleDecision{}, nil
		}
		return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
	})
	require.NoError(t, err)
	require.NotNil(t, routed)
	require.Equal(t, deepseekID, *routed.GroupID)
	require.True(t, selection.profitGateResolved)
	require.False(t, selection.ProfitGateActive())

	handlerCtx := ContextWithSelectionProfitGate(ctx, selection)
	vetoed, _ = OpenAIProfitControlVeto(handlerCtx, account)
	require.False(t, vetoed, "deepseek backup must not inherit group 43 profit veto")
}

func TestSelectAlongKeyRoutes_RefreshesForwardModelAcrossCandidateGroups(t *testing.T) {
	group1ID := int64(101)
	group2ID := int64(102)
	group1 := &Group{ID: group1ID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
	group2 := &Group{ID: group2ID, Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true}
	future := time.Now().Add(10 * time.Minute).Format(time.RFC3339)

	acc1 := Account{
		ID:          93401,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{group1ID},
		Credentials: map[string]any{"model_mapping": map[string]any{"model-a": "model-a"}},
		Extra: map[string]any{
			"openai_passthrough": true,
			modelRateLimitsKey: map[string]any{
				"model-a": map[string]any{"rate_limit_reset_at": future},
			},
		},
	}
	// Group 2's account has a cooldown ONLY on model-a, and is healthy for model-b.
	acc2 := Account{
		ID:          93402,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		GroupIDs:    []int64{group2ID},
		Credentials: map[string]any{"model_mapping": map[string]any{"model-b": "model-b"}},
		Extra: map[string]any{
			"openai_passthrough": true,
			modelRateLimitsKey: map[string]any{
				"model-a": map[string]any{"rate_limit_reset_at": future},
			},
		},
	}

	ch1 := &Channel{ID: 1, Status: StatusActive, GroupIDs: []int64{group1ID}}
	ch2 := &Channel{ID: 2, Status: StatusActive, GroupIDs: []int64{group2ID}}
	chSvc := &ChannelService{}
	chSvc.cache.Store(&channelCache{
		mappingByGroupModel: map[channelModelKey]string{
			{groupID: group1ID, platform: PlatformOpenAI, model: "alias-x"}: "model-a",
			{groupID: group2ID, platform: PlatformOpenAI, model: "alias-x"}: "model-b",
		},
		channelByGroupID: map[int64]*Channel{
			group1ID: ch1,
			group2ID: ch2,
		},
		groupPlatform: map[int64]string{
			group1ID: PlatformOpenAI,
			group2ID: PlatformOpenAI,
		},
		loadedAt: time.Now(),
	})

	svc := &OpenAIGatewayService{
		channelService: chSvc,
		accountRepo: &modelsListAccountRepoStub{
			byGroup: map[int64][]Account{
				group1ID: {acc1},
				group2ID: {acc2},
			},
		},
	}
	svc.schedulerSnapshot, _ = newSmartRouteCoreSnapshot([]*Group{group1, group2}, &acc1, &acc2)
	key := &APIKey{User: &User{}, GroupID: &group1ID, Group: group1, RouteGroupIDs: []int64{group1ID, group2ID}}

	// Handler seeds ctx with primary group's mapped model ("model-a") before key-route selection.
	entryCtx := WithOpenAIForwardModel(context.Background(), "model-a", true)
	var seenForwardModels []string
	selection, _, routed, err := svc.selectAlongKeyRoutes(entryCtx, key, []string{PlatformOpenAI}, "alias-x", func(routeCtx context.Context, groupID *int64, _ []string, model string) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
		fwd, ok := openAIForwardModelFromContext(routeCtx)
		require.True(t, ok)
		require.True(t, fwd.useCompactModelMapping, "compact mapping flag must be preserved")
		seenForwardModels = append(seenForwardModels, fwd.model)
		if *groupID == group1ID {
			require.False(t, acc1.IsSchedulableForModelWithContext(routeCtx, model))
			return nil, OpenAIAccountScheduleDecision{}, ErrNoAvailableAccounts
		}
		require.Equal(t, "model-b", model)
		require.True(t, acc2.IsSchedulableForModelWithContext(routeCtx, model), "group 2 cooldown check must use model-b, not stale model-a from group 1")
		return &AccountSelectionResult{Account: &acc2, Acquired: true}, OpenAIAccountScheduleDecision{}, nil
	})

	require.NoError(t, err)
	require.NotNil(t, selection)
	require.Equal(t, acc2.ID, selection.Account.ID)
	require.NotNil(t, routed)
	require.Equal(t, group2ID, *routed.GroupID)
	require.Equal(t, []string{"model-a", "model-b"}, seenForwardModels)
}
