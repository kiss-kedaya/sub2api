//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type issue945SubsiteRepo struct {
	*r1r2SubsiteRepo
	distGroups     []SubsiteDistributableGroup
	groupConfigs   map[int64]map[int64]SubsiteGroupConfig // subsiteID -> groupID -> cfg
	ownerAllowed   map[int64][]int64
	listConfigsErr error
	getUserSubErr  error
}

func newIssue945SubsiteRepo() *issue945SubsiteRepo {
	return &issue945SubsiteRepo{
		r1r2SubsiteRepo: newR1R2SubsiteRepo(),
		groupConfigs:    make(map[int64]map[int64]SubsiteGroupConfig),
		ownerAllowed:    make(map[int64][]int64),
	}
}

func (r *issue945SubsiteRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return append([]SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *issue945SubsiteRepo) GetUserAllowedGroupIDs(_ context.Context, userID int64) ([]int64, error) {
	return append([]int64(nil), r.ownerAllowed[userID]...), nil
}

func (r *issue945SubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if r.getUserSubErr != nil {
		return nil, r.getUserSubErr
	}
	return r.r1r2SubsiteRepo.GetUserSubsiteID(context.Background(), userID)
}

func (r *issue945SubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteGroupConfig, error) {
	if r.listConfigsErr != nil {
		return nil, r.listConfigsErr
	}
	byGroup := r.groupConfigs[subsiteID]
	out := make([]SubsiteGroupConfig, 0, len(byGroup))
	for _, cfg := range byGroup {
		out = append(out, cfg)
	}
	return out, nil
}

func (r *issue945SubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *issue945SubsiteRepo) UpsertGroupConfig(_ context.Context, cfg *SubsiteGroupConfig) error {
	if r.groupConfigs[cfg.SubsiteID] == nil {
		r.groupConfigs[cfg.SubsiteID] = make(map[int64]SubsiteGroupConfig)
	}
	existing, exists := r.groupConfigs[cfg.SubsiteID][cfg.GroupID]
	stored := *cfg
	if exists && !cfg.DisabledModelsSet {
		stored.DisabledModels = cloneStringSlice(existing.DisabledModels)
		cfg.DisabledModels = cloneStringSlice(existing.DisabledModels)
	}
	r.groupConfigs[cfg.SubsiteID][cfg.GroupID] = stored
	return nil
}

func (r *issue945SubsiteRepo) BatchUpsertGroupConfigs(ctx context.Context, cfgs []*SubsiteGroupConfig) error {
	for _, cfg := range cfgs {
		if err := r.UpsertGroupConfig(ctx, cfg); err != nil {
			return err
		}
	}
	return nil
}

func (r *issue945SubsiteRepo) UpsertGroupDisplay(_ context.Context, subsiteID, groupID int64, patch SubsiteGroupDisplayPatch, defaultRate float64) (*SubsiteGroupConfig, error) {
	if r.groupConfigs[subsiteID] == nil {
		r.groupConfigs[subsiteID] = make(map[int64]SubsiteGroupConfig)
	}
	cfg, exists := r.groupConfigs[subsiteID][groupID]
	if !exists {
		cfg = SubsiteGroupConfig{SubsiteID: subsiteID, GroupID: groupID, RateMultiplier: defaultRate}
	}
	if patch.DisplayName != nil {
		cfg.DisplayName = *patch.DisplayName
	}
	if patch.Description != nil {
		cfg.Description = *patch.Description
	}
	if patch.HideDescription != nil {
		cfg.HideDescription = *patch.HideDescription
	}
	r.groupConfigs[subsiteID][groupID] = cfg
	cp := cfg
	return &cp, nil
}

type issue945UserRepoStub struct {
	UserRepository
	users map[int64]*User
}

func (s *issue945UserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	u, ok := s.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

type issue945AccountRepoStub struct {
	*r1r2AccountRepo
}

func (r *issue945AccountRepoStub) ListSchedulableByGroupID(_ context.Context, groupID int64) ([]Account, error) {
	out := make([]Account, 0)
	for _, acc := range r.accounts {
		for _, gid := range acc.GroupIDs {
			if gid == groupID {
				out = append(out, *acc)
				break
			}
		}
	}
	return out, nil
}

type issue945GroupRepoStub struct {
	*r1r2GroupRepo
}

func (r *issue945GroupRepoStub) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	g, ok := r.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

func TestIssue945_NormalizeSubsiteDisabledModels(t *testing.T) {
	got, err := NormalizeSubsiteDisabledModels([]string{"  gpt-4o ", "GPT-4O", "", "   ", "claude-opus-4-6", "Claude-Opus-4-6"})
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-4o", "claude-opus-4-6"}, got)

	empty, err := NormalizeSubsiteDisabledModels([]string{"", "   "})
	require.NoError(t, err)
	require.Nil(t, empty)

	// Reject control characters
	for _, bad := range []string{"gpt-4o\x00", "gpt-4o\n", "gpt-4o\r", "gpt\t4o"} {
		_, err = NormalizeSubsiteDisabledModels([]string{bad})
		require.Error(t, err, "expected control char error for %q", bad)
		require.Contains(t, err.Error(), "INVALID_DISABLED_MODELS")
	}

	// Reject >200 runes entry
	_, err = NormalizeSubsiteDisabledModels([]string{strings.Repeat("a", SubsiteMaxDisabledModelRunes+1)})
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVALID_DISABLED_MODELS")

	// Reject >500 entries
	tooMany := make([]string, SubsiteMaxDisabledModels+1)
	for i := range tooMany {
		tooMany[i] = "model-" + strings.Repeat("x", 3) + string(rune('a'+(i%26)))
	}
	_, err = NormalizeSubsiteDisabledModels(tooMany)
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVALID_DISABLED_MODELS")
}

func TestIssue945_ModelMatchingAndAllowlistComposition(t *testing.T) {
	g := &Group{
		ID: 1,
		ModelAllowlist: GroupModelAllowlist{
			Enabled: true,
			Models:  []string{"gpt-*", "claude-*", "gemini-*"},
		},
		SubsiteDisabledModels: []string{"gpt-5.4", "claude-sonnet-4-5", "gemini-2.5-pro", "models/gemini-2.0-flash"},
	}

	// Case-insensitive + alias/suffix/prefix blocking
	require.False(t, g.AllowsModel("gpt-5.4"))
	require.False(t, g.AllowsModel("GPT-5.4"))
	require.False(t, g.AllowsModel("gpt-5.4-high"))
	require.False(t, g.AllowsModel("claude-sonnet-4-5"))
	require.False(t, g.AllowsModel("claude-sonnet-4-5-thinking"))
	require.False(t, g.AllowsModel("claude-sonnet-4-5-20250929"))
	require.False(t, g.AllowsModel("models/gemini-2.5-pro"))
	require.False(t, g.AllowsModel("gemini-2.5-pro"))
	require.False(t, g.AllowsModel("gemini-2.0-flash"))
	require.False(t, g.AllowsModel("models/gemini-2.0-flash"))

	// Non-blacklisted allowed models pass
	require.True(t, g.AllowsModel("gpt-5.4-mini"))
	require.True(t, g.AllowsModel("claude-opus-4-6"))
	require.True(t, g.AllowsModel("gemini-2.5-flash"))
	// Disallowed by main-site ModelAllowlist still blocked
	require.False(t, g.AllowsModel("grok-4"))

	// Disabling only reasoning variant does NOT block base model
	gVariant := &Group{SubsiteDisabledModels: []string{"gpt-5.4-high"}}
	require.False(t, gVariant.AllowsModel("gpt-5.4-high"))
	require.True(t, gVariant.AllowsModel("gpt-5.4"))

	// FilterModelsForListing combines allowlist and blacklist
	listed := g.FilterModelsForListing([]string{"gpt-5.4", "gpt-5.4-mini", "claude-sonnet-4-5", "claude-opus-4-6", "grok-4"})
	require.Equal(t, []string{"gpt-5.4-mini", "claude-opus-4-6"}, listed)

	// Fail-closed blocks everything and filters listing to nil
	gFC := &Group{SubsiteModelsFailClosed: true}
	require.False(t, gFC.AllowsModel("gpt-5.4-mini"))
	require.Nil(t, gFC.FilterModelsForListing([]string{"gpt-5.4-mini"}))
}

func TestIssue945_ConsoleUpdatePreservationAndAvailableModels(t *testing.T) {
	ctx := context.Background()
	repo := newIssue945SubsiteRepo()
	sub := &Subsite{ID: 10, OwnerUserID: 100, Status: SubsiteStatusActive}
	repo.subsites[10] = sub
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 1, Name: "OpenAI Core", Platform: PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true},
		{ID: 2, Name: "Exclusive Secret", Platform: PlatformAnthropic, RateMultiplier: 1.0, SubsiteDistributable: true, IsExclusive: true},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	accRepo := &issue945AccountRepoStub{r1r2AccountRepo: newR1R2AccountRepo()}
	accRepo.accounts[1] = &Account{
		ID: 1, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{1},
		Credentials: map[string]any{"model_mapping": map[string]any{"custom-gpt-alias": "gpt-5.4", "gpt-5.4": "gpt-5.4", "wild-*": "gpt-5.4"}},
	}
	grpRepo := &issue945GroupRepoStub{r1r2GroupRepo: newR1R2GroupRepo()}
	grpRepo.groups[1] = &Group{
		ID: 1, Name: "OpenAI Core", Platform: PlatformOpenAI, Status: StatusActive,
		ModelAllowlist: GroupModelAllowlist{Enabled: true, Models: []string{"custom-gpt-alias", "gpt-5.4"}},
	}

	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	// 1. Set disabled_models
	view, err := consoleSvc.UpdateOwnerGroup(ctx, sub, 1, SubsiteOwnerGroupUpdateInput{
		Enabled:           true,
		DisplayName:       "OpenAI Sub",
		RateMultiplier:    1.2,
		DisabledModelsSet: true,
		DisabledModels:    []string{"  gpt-5.4 ", "GPT-5.4", "custom-gpt-alias"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-5.4", "custom-gpt-alias"}, view.DisabledModels)

	// 2. Inline rename does NOT clobber disabled_models
	renamed := "OpenAI Sub Renamed"
	view2, err := consoleSvc.UpdateOwnerGroupDisplay(ctx, sub, 1, SubsiteOwnerGroupDisplayInput{DisplayName: &renamed})
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-5.4", "custom-gpt-alias"}, view2.DisabledModels)

	// 3. Pricing update omitting disabled_models preserves existing blacklist
	view3, err := consoleSvc.UpdateOwnerGroup(ctx, sub, 1, SubsiteOwnerGroupUpdateInput{
		Enabled:           true,
		DisplayName:       "OpenAI Sub Renamed",
		RateMultiplier:    1.3,
		DisabledModelsSet: false,
	})
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-5.4", "custom-gpt-alias"}, view3.DisabledModels)

	// 4. Batch update omitting disabled_models preserves existing blacklist
	err = consoleSvc.BatchUpdateOwnerGroups(ctx, sub, []SubsiteOwnerGroupBatchUpdateItem{
		{GroupID: 1, Enabled: true, DisplayName: "OpenAI Batch", RateMultiplier: 1.4, DisabledModelsSet: false},
	})
	require.NoError(t, err)
	listed, err := consoleSvc.ListOwnerGroups(ctx, sub)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, []string{"gpt-5.4", "custom-gpt-alias"}, listed[0].DisabledModels)

	// 5. GetOwnerGroupAvailableModels respects ModelAllowlist & strips wildcards
	models, err := consoleSvc.GetOwnerGroupAvailableModels(ctx, sub, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"custom-gpt-alias", "gpt-5.4"}, models)

	// 6. Unauthorized exclusive group returns ErrSubsiteGroupNotDistributable (zero oracle)
	_, err = consoleSvc.GetOwnerGroupAvailableModels(ctx, sub, 2)
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)
}

func TestSubsiteOwnerGroupAvailableModels_ClosedAccountsExcludeUnrelatedDefaultsAndSharedChannel(t *testing.T) {
	ctx := context.Background()
	repo := newIssue945SubsiteRepo()
	sub := &Subsite{ID: 37, OwnerUserID: 288, Status: SubsiteStatusActive}
	repo.subsites[37] = sub
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 115, Name: "Qwen Key", Platform: PlatformOpenAI, RateMultiplier: 0.3, SubsiteDistributable: true},
		{ID: 109, Name: "GPT Core", Platform: PlatformOpenAI, RateMultiplier: 0.07, SubsiteDistributable: true},
		{ID: 201, Name: "OpenAI Wildcard", Platform: PlatformOpenAI, RateMultiplier: 0.1, SubsiteDistributable: true},
		{ID: 202, Name: "OpenAI Open", Platform: PlatformOpenAI, RateMultiplier: 0.1, SubsiteDistributable: true},
		{ID: 203, Name: "OpenAI Empty", Platform: PlatformOpenAI, RateMultiplier: 0.1, SubsiteDistributable: true},
	}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	accRepo := &issue945AccountRepoStub{r1r2AccountRepo: newR1R2AccountRepo()}
	// Group 115: OpenAI-protocol group serving only Qwen models.
	accRepo.accounts[34779] = &Account{
		ID: 34779, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{115},
		Credentials: map[string]any{"model_mapping": map[string]any{"qwen3-coder": "qwen3-coder", "qwen3-max": "qwen3-max"}},
	}
	// Group 109: closed OpenAI group bound to a shared OpenAI channel with extra unrelated models.
	accRepo.accounts[34763] = &Account{
		ID: 34763, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{109},
		Credentials: map[string]any{"model_mapping": map[string]any{"gpt-6.3-astra": "gpt-6.3-astra", "gpt-6.2-sol": "gpt-6.2-sol"}},
	}
	// Group 201: wildcard mapping surfaces matching platform defaults while excluding non-matching ones.
	accRepo.accounts[34801] = &Account{
		ID: 34801, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{201},
		Credentials: map[string]any{"model_mapping": map[string]any{"gpt-6*": "gpt-6-sol", "custom-model": "gpt-6-sol"}},
	}
	// Group 202: unrestricted (empty model_mapping) account falls back to full platform defaults.
	accRepo.accounts[34802] = &Account{
		ID: 34802, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{202},
		Credentials: map[string]any{},
	}

	grpRepo := &issue945GroupRepoStub{r1r2GroupRepo: newR1R2GroupRepo()}
	for _, g := range repo.distGroups {
		grpRepo.groups[g.ID] = &Group{ID: g.ID, Name: g.Name, Platform: g.Platform, Status: StatusActive}
	}

	sharedCh := Channel{
		ID:       2,
		Name:     "shared-openai",
		Status:   StatusActive,
		GroupIDs: []int64{109, 203},
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"gpt-6.3-astra", "gpt-image-2.6-flare", "gpt-4o"}},
		},
		ModelMapping: map[string]map[string]string{
			PlatformOpenAI: {
				"shared-alias-to-astra": "gpt-6.3-astra",
				"shared-alias-to-4o":    "gpt-4o",
			},
		},
	}
	chSvc := newAvailableChannelService([]Channel{sharedCh}, grpRepo)

	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	// 1. Qwen group on OpenAI platform must NOT include OpenAI default GPT models.
	qwenModels, err := consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 115, chSvc)
	require.NoError(t, err)
	require.Equal(t, []string{"qwen3-coder", "qwen3-max"}, qwenModels)

	// 2. Closed GPT group must exclude unrelated shared-channel models & unrelated defaults,
	//    while keeping channel aliases whose target is served by this group.
	gptModels, err := consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 109, chSvc)
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-6.2-sol", "gpt-6.3-astra", "shared-alias-to-astra"}, gptModels)

	// 3. Wildcard account surfaces matching defaults (gpt-6*) + concrete mappings, excluding gpt-5*.
	wildModels, err := consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 201, chSvc)
	require.NoError(t, err)
	require.Contains(t, wildModels, "custom-model")
	require.Contains(t, wildModels, "gpt-6.3-astra")
	require.NotContains(t, wildModels, "gpt-5.4")

	// 4. Open (unmapped) account and empty (0-account) group still expose platform defaults.
	openModels, err := consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 202, chSvc)
	require.NoError(t, err)
	require.Contains(t, openModels, "gpt-5.4")

	emptyModels, err := consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 203, chSvc)
	require.NoError(t, err)
	require.Contains(t, emptyModels, "gpt-4o")
	require.Contains(t, emptyModels, "gpt-image-2.6-flare")
}

func TestSubsiteOwnerGroupAvailableModels_SelfOperatedScopeAndCrossSubsiteIsolation(t *testing.T) {
	ctx := context.Background()
	subID := int64(37)
	otherSubID := int64(99)

	repo := newIssue945SubsiteRepo()
	sub := &Subsite{ID: subID, OwnerUserID: 288, Status: SubsiteStatusActive}
	repo.subsites[subID] = sub
	repo.subsites[otherSubID] = &Subsite{ID: otherSubID, OwnerUserID: 999, Status: SubsiteStatusActive}

	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	accRepo := &issue945AccountRepoStub{r1r2AccountRepo: newR1R2AccountRepo()}
	// Own active self-operated group 301 with closed OpenAI account serving Qwen models.
	accRepo.accounts[40001] = &Account{
		ID: 40001, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, GroupIDs: []int64{301},
		Credentials: map[string]any{"model_mapping": map[string]any{"qwen3-max": "qwen3-max"}},
	}

	grpRepo := &issue945GroupRepoStub{r1r2GroupRepo: newR1R2GroupRepo()}
	grpRepo.groups[301] = &Group{
		ID: 301, Name: "SelfOp Own Active", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subID,
	}
	grpRepo.groups[302] = &Group{
		ID: 302, Name: "SelfOp Own Disabled", Platform: PlatformOpenAI, Status: StatusDisabled, SubsiteID: &subID,
	}
	grpRepo.groups[303] = &Group{
		ID: 303, Name: "SelfOp Other Subsite", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &otherSubID,
	}
	grpRepo.groups[304] = &Group{
		ID: 304, Name: "SelfOp Own Empty MainCh", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subID,
	}
	grpRepo.groups[305] = &Group{
		ID: 305, Name: "SelfOp Own Empty OtherCh", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subID,
	}

	ownCh := Channel{
		ID:        31,
		Name:      "subsite-37-ch",
		Status:    StatusActive,
		SubsiteID: &subID,
		GroupIDs:  []int64{301},
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"qwen3-max", "unrelated-gpt-4o"}},
		},
		ModelMapping: map[string]map[string]string{
			PlatformOpenAI: {
				"qwen-alias-fast":   "qwen3-max",
				"unrelated-alias-1": "unrelated-gpt-4o",
			},
		},
	}
	mainSiteCh := Channel{
		ID:        32,
		Name:      "main-site-ch",
		Status:    StatusActive,
		SubsiteID: nil,
		GroupIDs:  []int64{304},
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"main-only-model"}},
		},
	}
	otherSubCh := Channel{
		ID:        33,
		Name:      "other-subsite-ch",
		Status:    StatusActive,
		SubsiteID: &otherSubID,
		GroupIDs:  []int64{305},
		ModelPricing: []ChannelModelPricing{
			{Platform: PlatformOpenAI, Models: []string{"other-sub-only-model"}},
		},
	}
	chSvc := newAvailableChannelService([]Channel{ownCh, mainSiteCh, otherSubCh}, grpRepo)

	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	// 1. Own active self-operated group succeeds and matches own self-operated channel aliases.
	ownModels, err := consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 301, chSvc)
	require.NoError(t, err)
	require.Equal(t, []string{"qwen-alias-fast", "qwen3-max"}, ownModels)

	// 2. Own disabled self-operated group is rejected.
	_, err = consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 302, chSvc)
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)

	// 3. Cross-subsite active self-operated group is rejected (zero oracle).
	_, err = consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 303, chSvc)
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)

	// 4. Self-operated group must ignore main-site channels and other-subsite channels.
	mainChModels, err := consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 304, chSvc)
	require.NoError(t, err)
	require.NotContains(t, mainChModels, "main-only-model")

	otherChModels, err := consoleSvc.GetOwnerGroupAvailableModelsWithChannel(ctx, sub, 305, chSvc)
	require.NoError(t, err)
	require.NotContains(t, otherChModels, "other-sub-only-model")
}

func TestIssue945_RuntimeConstraintsIsolationFailClosedAndSmartRouting(t *testing.T) {
	ctx := context.Background()
	subA, subB, subClosed := int64(10), int64(20), int64(30)
	repo := newIssue945SubsiteRepo()
	repo.subsites[subA] = &Subsite{ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive}
	repo.subsites[subB] = &Subsite{ID: subB, OwnerUserID: 2, Status: SubsiteStatusActive}
	repo.subsites[subClosed] = &Subsite{ID: subClosed, OwnerUserID: 3, Status: SubsiteStatusClosed}
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 100, Name: "Group A", Platform: PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true},
		{ID: 200, Name: "Group B", Platform: PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true},
	}
	repo.groupConfigs[subA] = map[int64]SubsiteGroupConfig{
		100: {SubsiteID: subA, GroupID: 100, Enabled: true, RateMultiplier: 1.2, DisabledModels: []string{"gpt-4o", "o3-pro"}},
		200: {SubsiteID: subA, GroupID: 200, Enabled: true, RateMultiplier: 1.3, DisabledModels: []string{"o3-pro"}},
	}
	repo.groupConfigs[subB] = map[int64]SubsiteGroupConfig{
		100: {SubsiteID: subB, GroupID: 100, Enabled: true, RateMultiplier: 1.2, DisabledModels: nil},
	}
	repo.groupConfigs[subClosed] = map[int64]SubsiteGroupConfig{
		100: {SubsiteID: subClosed, GroupID: 100, Enabled: true, RateMultiplier: 1.2, DisabledModels: []string{"gpt-4o"}},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)

	sharedGroupA := &Group{ID: 100, Name: "Group A", Platform: PlatformOpenAI, Status: StatusActive, SubsiteDistributable: true, Hydrated: true}
	sharedGroupB := &Group{ID: 200, Name: "Group B", Platform: PlatformOpenAI, Status: StatusActive, SubsiteDistributable: true, Hydrated: true}

	// 1. Subsite A personal key: gets group 100 blacklist on cloned group (sharedGroupA untouched!)
	gid100 := int64(100)
	keySubA := &APIKey{
		ID: 1, UserID: 11, GroupID: &gid100, Group: sharedGroupA,
		User: &User{ID: 11, Email: "a@sub.test", Status: StatusActive, SubsiteID: &subA},
	}
	applySubsiteRuntimeGroupConstraints(ctx, subSvc, keySubA)
	require.False(t, keySubA.AllowsModelAtIngress("gpt-4o"))
	require.True(t, keySubA.AllowsModelAtIngress("gpt-5.4"))
	require.Empty(t, sharedGroupA.SubsiteDisabledModels, "must clone Group and never mutate shared pointer")

	// 2. Main-site user: completely unaffected
	keyMain := &APIKey{
		ID: 2, UserID: 12, GroupID: &gid100, Group: sharedGroupA,
		User: &User{ID: 12, Email: "main@main.test", Status: StatusActive, SubsiteID: nil},
	}
	applySubsiteRuntimeGroupConstraints(ctx, subSvc, keyMain)
	require.True(t, keyMain.AllowsModelAtIngress("gpt-4o"))

	// 3. Subsite B user: completely unaffected by Subsite A's blacklist
	keySubB := &APIKey{
		ID: 3, UserID: 13, GroupID: &gid100, Group: sharedGroupA,
		User: &User{ID: 13, Email: "b@subb.test", Status: StatusActive, SubsiteID: &subB},
	}
	applySubsiteRuntimeGroupConstraints(ctx, subSvc, keySubB)
	require.True(t, keySubB.AllowsModelAtIngress("gpt-4o"))

	// 4. Main-site team key owned by a user with SubsiteID=subA: NEVER inherits personal subsite blacklist
	teamID := int64(77)
	keyMainTeam := &APIKey{
		ID: 4, UserID: 11, TeamID: &teamID, Team: &APIKeyTeamContext{ID: teamID, SubsiteID: nil},
		GroupID: &gid100, Group: sharedGroupA,
		User: &User{ID: 11, Email: "a@sub.test", Status: StatusActive, SubsiteID: &subA},
	}
	applySubsiteRuntimeGroupConstraints(ctx, subSvc, keyMainTeam)
	require.True(t, keyMainTeam.AllowsModelAtIngress("gpt-4o"))

	// 5. Subsite A team key: inherits Subsite A blacklist
	subTeamID := int64(88)
	keySubTeam := &APIKey{
		ID: 5, UserID: 11, TeamID: &subTeamID, Team: &APIKeyTeamContext{ID: subTeamID, SubsiteID: &subA},
		GroupID: &gid100, Group: sharedGroupA,
		User: &User{ID: 11, Email: "a@sub.test", Status: StatusActive, SubsiteID: &subA},
	}
	applySubsiteRuntimeGroupConstraints(ctx, subSvc, keySubTeam)
	require.False(t, keySubTeam.AllowsModelAtIngress("gpt-4o"))

	// 6. Closed subsite: falls back cleanly without applying blacklist
	keyClosed := &APIKey{
		ID: 6, UserID: 14, GroupID: &gid100, Group: sharedGroupA,
		User: &User{ID: 14, Email: "c@closed.test", Status: StatusActive, SubsiteID: &subClosed},
	}
	applySubsiteRuntimeGroupConstraints(ctx, subSvc, keyClosed)
	require.True(t, keyClosed.AllowsModelAtIngress("gpt-4o"))

	// 7. Smart-routing key [100, 200] for Subsite A:
	//    - "o3-pro" is disabled on BOTH 100 and 200 -> blocked at ingress!
	//    - "gpt-4o" is disabled on 100 ONLY -> allowed at ingress, route iterator skips 100 and picks 200!
	keySmart := &APIKey{
		ID: 7, UserID: 11, GroupID: &gid100, Group: sharedGroupA, RouteGroupIDs: []int64{100, 200},
		User: &User{ID: 11, Email: "a@sub.test", Status: StatusActive, SubsiteID: &subA},
	}
	applySubsiteRuntimeGroupConstraints(ctx, subSvc, keySmart)
	require.False(t, keySmart.AllowsModelAtIngress("o3-pro"))
	require.True(t, keySmart.AllowsModelAtIngress("gpt-4o"))

	hydrate := func(_ context.Context, k *APIKey, gid int64) (*APIKey, error) {
		if gid == 100 {
			return cloneAPIKeyWithGroupID(k, sharedGroupA), nil
		}
		return cloneAPIKeyWithGroupID(k, sharedGroupB), nil
	}
	catalog := func(_ context.Context, _ *int64) groupModelsCatalog {
		return groupModelsCatalog{passthrough: true}
	}
	mapping := func(_ context.Context, _ int64, model string) ChannelMappingResult {
		if model == "alias-to-gpt4o" {
			return ChannelMappingResult{Mapped: true, MappedModel: "gpt-4o"}
		}
		return ChannelMappingResult{MappedModel: model}
	}

	// Route iterator skips group 100 (blacklisted gpt-4o) and yields group 200
	iter := newAPIKeyRouteIterator(ctx, keySmart, []int64{100, 200}, "gpt-4o", hydrate, nil, catalog, mapping, nil)
	iter.subsiteService = subSvc
	cand, ok := iter.next()
	require.True(t, ok)
	require.Equal(t, int64(200), *cand.key.GroupID)
	require.Equal(t, 1, iter.skipReasons[keyRouteSkipModelNotAllowed])
	_, ok = iter.next()
	require.False(t, ok)

	// Channel alias resolving to blacklisted gpt-4o skips group 100 and yields group 200
	iterAlias := newAPIKeyRouteIterator(ctx, keySmart, []int64{100, 200}, "alias-to-gpt4o", hydrate, nil, catalog, mapping, nil)
	iterAlias.subsiteService = subSvc
	candAlias, ok := iterAlias.next()
	require.True(t, ok)
	require.Equal(t, int64(200), *candAlias.key.GroupID)

	// When BOTH groups disable o3-pro, route iterator yields nothing and reports allSkippedForModelRestriction()
	iterNone := newAPIKeyRouteIterator(ctx, keySmart, []int64{100, 200}, "o3-pro", hydrate, nil, catalog, mapping, nil)
	iterNone.subsiteService = subSvc
	_, ok = iterNone.next()
	require.False(t, ok)
	require.True(t, iterNone.allSkippedForModelRestriction())

	// 8. Fail-closed on pricing snapshot load error for a known subsite user
	repoFail := newIssue945SubsiteRepo()
	repoFail.subsites[subA] = &Subsite{ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive}
	repoFail.listConfigsErr = errors.New("db timeout")
	subSvcFail := NewSubsiteService(repoFail, nil, nil, nil, nil, nil)
	keyFail := &APIKey{
		ID: 8, UserID: 11, GroupID: &gid100, Group: sharedGroupA,
		User: &User{ID: 11, Email: "a@sub.test", Status: StatusActive, SubsiteID: &subA},
	}
	applySubsiteRuntimeGroupConstraints(ctx, subSvcFail, keyFail)
	require.True(t, keyFail.Group.SubsiteModelsFailClosed)
	require.False(t, keyFail.AllowsModelAtIngress("gpt-5.4"))
}

func TestIssue945_ModelPlazaAndCodexManifestFiltering(t *testing.T) {
	ctx := context.Background()
	subA := int64(10)
	repo := newIssue945SubsiteRepo()
	repo.subsites[subA] = &Subsite{ID: subA, OwnerUserID: 1, Status: SubsiteStatusActive}
	repo.distGroups = []SubsiteDistributableGroup{
		{ID: 100, Name: "Platform OpenAI", Platform: PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true},
		{ID: 101, Name: "All Blocked Group", Platform: PlatformOpenAI, RateMultiplier: 1.0, SubsiteDistributable: true},
	}
	repo.groupConfigs[subA] = map[int64]SubsiteGroupConfig{
		100: {SubsiteID: subA, GroupID: 100, Enabled: true, DisplayName: "Sub OpenAI", RateMultiplier: 1.5, DisabledModels: []string{"gpt-4o"}},
		101: {SubsiteID: subA, GroupID: 101, Enabled: true, DisplayName: "Empty After Filter", RateMultiplier: 1.5, DisabledModels: []string{"only-model"}},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	userRepo := &issue945UserRepoStub{
		users: map[int64]*User{
			50: {ID: 50, Email: "subuser@test", Status: StatusActive, SubsiteID: &subA},
			51: {ID: 51, Email: "mainuser@test", Status: StatusActive, SubsiteID: nil},
		},
	}
	apiKeySvc := &APIKeyService{userRepo: userRepo, subsiteService: subSvc}

	baseGroups := []PlazaGroup{
		{
			ID: 100, Name: "Platform OpenAI", Platform: PlatformOpenAI, RateMultiplier: 1.0,
			Models: []PlazaModel{{Name: "gpt-4o", Platform: PlatformOpenAI}, {Name: "gpt-5.4", Platform: PlatformOpenAI}},
		},
		{
			ID: 101, Name: "All Blocked Group", Platform: PlatformOpenAI, RateMultiplier: 1.0,
			Models: []PlazaModel{{Name: "only-model", Platform: PlatformOpenAI}},
		},
	}

	// Authenticated subsite user: gpt-4o hidden, group 101 omitted, original baseGroups unmutated
	subGroups, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 50, nil, baseGroups, nil, nil)
	require.Len(t, subGroups, 1)
	require.Equal(t, "Sub OpenAI", subGroups[0].Name)
	require.Len(t, subGroups[0].Models, 1)
	require.Equal(t, "gpt-5.4", subGroups[0].Models[0].Name)
	require.Len(t, baseGroups[0].Models, 2, "must not mutate shared cached PlazaGroup.Models")

	// Main-site user: sees all models unaffected
	mainGroups, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 51, nil, baseGroups, nil, nil)
	require.Len(t, mainGroups, 2)
	require.Len(t, mainGroups[0].Models, 2)

	// Anonymous visitor on active subsite domain: gpt-4o hidden, group 101 omitted
	tenant := &SubsiteTenant{ID: subA, Status: SubsiteStatusActive}
	anonGroups, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 0, tenant, baseGroups, nil, nil)
	require.Len(t, anonGroups, 1)
	require.Len(t, anonGroups[0].Models, 1)
	require.Equal(t, "gpt-5.4", anonGroups[0].Models[0].Name)

	// Codex manifest filtering drops disabled slugs cleanly
	rawManifest := []byte(`{"models":[{"slug":"gpt-4o"},{"slug":"gpt-5.4"}]}`)
	filtered, changed, err := filterCodexManifestBodyBySubsiteDisabledModels(rawManifest, &Group{SubsiteDisabledModels: []string{"gpt-4o"}})
	require.NoError(t, err)
	require.True(t, changed)
	var parsed struct {
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	require.NoError(t, json.Unmarshal(filtered, &parsed))
	require.Len(t, parsed.Models, 1)
	require.Equal(t, "gpt-5.4", parsed.Models[0].Slug)
}
