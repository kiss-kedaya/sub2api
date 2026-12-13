//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type sortOrderTestSubsiteRepo struct {
	SubsiteRepository
	subsites       map[int64]*Subsite
	distGroups     []SubsiteDistributableGroup
	configs        map[int64]map[int64]SubsiteGroupConfig
	userSubsite    map[int64]*int64
	ownerAllowed   map[int64][]int64
	batchSortCalls int
}

func (r *sortOrderTestSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *sortOrderTestSubsiteRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return append([]SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *sortOrderTestSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteGroupConfig, error) {
	byGroup := r.configs[subsiteID]
	out := make([]SubsiteGroupConfig, 0, len(byGroup))
	for _, cfg := range byGroup {
		out = append(out, cfg)
	}
	return out, nil
}

func (r *sortOrderTestSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *sortOrderTestSubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	return r.userSubsite[userID], nil
}

func (r *sortOrderTestSubsiteRepo) GetUserAllowedGroupIDs(_ context.Context, userID int64) ([]int64, error) {
	return append([]int64(nil), r.ownerAllowed[userID]...), nil
}

func (r *sortOrderTestSubsiteRepo) BatchUpsertGroupSortOrders(_ context.Context, subsiteID int64, items []SubsiteGroupSortOrderUpsertItem) error {
	r.batchSortCalls++
	if r.configs == nil {
		r.configs = make(map[int64]map[int64]SubsiteGroupConfig)
	}
	if r.configs[subsiteID] == nil {
		r.configs[subsiteID] = make(map[int64]SubsiteGroupConfig)
	}
	for _, item := range items {
		existing, ok := r.configs[subsiteID][item.GroupID]
		if ok {
			existing.SortOrder = item.SortOrder
			r.configs[subsiteID][item.GroupID] = existing
		} else {
			r.configs[subsiteID][item.GroupID] = SubsiteGroupConfig{
				SubsiteID:      subsiteID,
				GroupID:        item.GroupID,
				Enabled:        false,
				RateMultiplier: item.DefaultRateMultiplier,
				SortOrder:      item.SortOrder,
			}
		}
	}
	return nil
}

type sortOrderTestGroupRepo struct {
	GroupRepository
	groups          map[int64]*Group
	activeOrder     []int64
	nextID          int64
	subsiteSortHits int
}

func (r *sortOrderTestGroupRepo) ListActive(_ context.Context) ([]Group, error) {
	out := make([]Group, 0, len(r.activeOrder))
	for _, id := range r.activeOrder {
		if g, ok := r.groups[id]; ok && g.Status == StatusActive {
			out = append(out, *g)
		}
	}
	return out, nil
}

func (r *sortOrderTestGroupRepo) Create(_ context.Context, g *Group) error {
	if r.groups == nil {
		r.groups = make(map[int64]*Group)
	}
	if g.ID == 0 {
		r.nextID++
		g.ID = r.nextID
	}
	cp := *g
	r.groups[cp.ID] = &cp
	r.activeOrder = append(r.activeOrder, cp.ID)
	return nil
}

func (r *sortOrderTestGroupRepo) Update(_ context.Context, g *Group) error {
	cp := *g
	r.groups[cp.ID] = &cp
	return nil
}

func (r *sortOrderTestGroupRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Group, error) {
	g, ok := r.groups[id]
	if !ok || g.SubsiteID == nil || *g.SubsiteID != subsiteID {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

func (r *sortOrderTestGroupRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	var out []Group
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID {
			out = append(out, *g)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func (r *sortOrderTestGroupRepo) ListAllSelfOperated(_ context.Context, _ *int64, _ pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *sortOrderTestGroupRepo) ListSelfOperatedActiveBySubsite(_ context.Context, subsiteID int64) ([]Group, error) {
	var out []Group
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID && g.Status == StatusActive {
			out = append(out, *g)
		}
	}
	return out, nil
}

func (r *sortOrderTestGroupRepo) UpdateSortOrdersForSubsite(_ context.Context, subsiteID int64, updates []GroupSortOrderUpdate) error {
	r.subsiteSortHits++
	for _, u := range updates {
		g, ok := r.groups[u.ID]
		if !ok || g.SubsiteID == nil || *g.SubsiteID != subsiteID {
			return ErrSubsiteSelfOperatedIsolation
		}
	}
	for _, u := range updates {
		r.groups[u.ID].SortOrder = u.SortOrder
	}
	return nil
}

type sortOrderTestUserSubRepo struct {
	UserSubscriptionRepository
}

func (r *sortOrderTestUserSubRepo) ListActiveByUserID(_ context.Context, _ int64) ([]UserSubscription, error) {
	return nil, nil
}

func TestSubsiteGroupSortOrder_AvailableGroupsAndModelPlazaOverlay(t *testing.T) {
	ctx := context.Background()
	subID := int64(70)
	userID := int64(7001)
	mainUserID := int64(7002)

	// Reproduces Issue #1117: main-site order is 1, 3, 4, 2 (main SortOrder 10, 20, 30, 40),
	// while subsite owner configures custom order 1 -> 2 -> self-op -> 3 -> 4.
	subRepo := &sortOrderTestSubsiteRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 700, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		},
		distGroups: []SubsiteDistributableGroup{
			{ID: 101, Name: "Main-A", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 103, Name: "Main-C", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 104, Name: "Main-D", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 102, Name: "Main-B", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		configs: map[int64]map[int64]SubsiteGroupConfig{
			subID: {
				101: {SubsiteID: subID, GroupID: 101, Enabled: true, DisplayName: "1", RateMultiplier: 1.5, SortOrder: 0},
				102: {SubsiteID: subID, GroupID: 102, Enabled: true, DisplayName: "2", RateMultiplier: 1.8, SortOrder: 10},
				103: {SubsiteID: subID, GroupID: 103, Enabled: true, DisplayName: "3", RateMultiplier: 1.2, SortOrder: 30},
				104: {SubsiteID: subID, GroupID: 104, Enabled: true, DisplayName: "4", RateMultiplier: 1.1, SortOrder: 40},
			},
		},
		userSubsite: map[int64]*int64{userID: &subID},
	}

	groupRepo := &sortOrderTestGroupRepo{
		groups: map[int64]*Group{
			101: {ID: 101, Name: "Main-A", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SortOrder: 10, SubsiteDistributable: true},
			103: {ID: 103, Name: "Main-C", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SortOrder: 20, SubsiteDistributable: true},
			104: {ID: 104, Name: "Main-D", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SortOrder: 30, SubsiteDistributable: true},
			102: {ID: 102, Name: "Main-B", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SortOrder: 40, SubsiteDistributable: true},
			201: {ID: 201, Name: "SelfOp-2.5", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 2.0, SortOrder: 20, SubsiteID: &subID},
		},
		activeOrder: []int64{101, 103, 104, 102, 201},
	}
	userRepo := &descTestUserRepo{
		users: map[int64]*User{
			userID:     {ID: userID, SubsiteID: &subID, Status: StatusActive},
			mainUserID: {ID: mainUserID, Status: StatusActive},
		},
	}

	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	apiKeySvc := &APIKeyService{
		userRepo:       userRepo,
		groupRepo:      groupRepo,
		userSubRepo:    &sortOrderTestUserSubRepo{},
		subsiteService: subSvc,
	}

	// 1. Subsite user GetAvailableGroups obeys subsite custom sort_order (hosted + self-operated interleaved).
	subGroups, err := apiKeySvc.GetAvailableGroups(ctx, userID)
	require.NoError(t, err)
	gotNames := make([]string, 0, len(subGroups))
	gotSortOrders := make([]int, 0, len(subGroups))
	for _, g := range subGroups {
		gotNames = append(gotNames, g.Name)
		gotSortOrders = append(gotSortOrders, g.SortOrder)
	}
	require.Equal(t, []string{"1", "2", "SelfOp-2.5", "3", "4"}, gotNames)
	require.Equal(t, []int{0, 10, 20, 30, 40}, gotSortOrders)

	// 2. Main-site user preserves original main-site active order (and never sees subsite self-operated group).
	mainGroups, err := apiKeySvc.GetAvailableGroups(ctx, mainUserID)
	require.NoError(t, err)
	mainIDs := make([]int64, 0, len(mainGroups))
	for _, g := range mainGroups {
		mainIDs = append(mainIDs, g.ID)
	}
	require.Equal(t, []int64{101, 103, 104, 102}, mainIDs)

	// 3. Model Plaza overlay (authenticated subsite user + anonymous active subsite tenant)
	// respects custom sort_order even when rate_multiplier is non-monotonic.
	plazaInput := []PlazaGroup{
		{ID: 101, Name: "Main-A", Platform: PlatformOpenAI, RateMultiplier: 1.0, SortOrder: 10, Models: []PlazaModel{{Name: "gpt-5", Platform: PlatformOpenAI}}},
		{ID: 103, Name: "Main-C", Platform: PlatformOpenAI, RateMultiplier: 1.0, SortOrder: 20, Models: []PlazaModel{{Name: "gpt-5", Platform: PlatformOpenAI}}},
		{ID: 104, Name: "Main-D", Platform: PlatformOpenAI, RateMultiplier: 1.0, SortOrder: 30, Models: []PlazaModel{{Name: "gpt-5", Platform: PlatformOpenAI}}},
		{ID: 102, Name: "Main-B", Platform: PlatformOpenAI, RateMultiplier: 1.0, SortOrder: 40, Models: []PlazaModel{{Name: "gpt-5", Platform: PlatformOpenAI}}},
		{ID: 201, Name: "SelfOp-2.5", Platform: PlatformOpenAI, RateMultiplier: 2.0, SortOrder: 20, SubsiteID: &subID, IsSelfOperated: true, Models: []PlazaModel{{Name: "gpt-5", Platform: PlatformOpenAI}}},
	}
	tenant := &SubsiteTenant{ID: subID, Status: SubsiteStatusActive, Domain: "sub70.example.test", DomainStatus: SubsiteDomainStatusActive}

	authPlaza, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, userID, tenant, plazaInput, nil, nil)
	authNames := make([]string, 0, len(authPlaza))
	for _, pg := range authPlaza {
		require.True(t, pg.HasCustomSortOrder)
		authNames = append(authNames, pg.Name)
	}
	require.Equal(t, []string{"1", "2", "SelfOp-2.5", "3", "4"}, authNames)

	anonPlaza, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, 0, tenant, plazaInput, nil, nil)
	anonNames := make([]string, 0, len(anonPlaza))
	for _, pg := range anonPlaza {
		require.True(t, pg.HasCustomSortOrder)
		anonNames = append(anonNames, pg.Name)
	}
	require.Equal(t, []string{"1", "2", "SelfOp-2.5", "3", "4"}, anonNames)

	// 4. When all subsite sort orders are 0, plaza keeps legacy (RateMultiplier ASC, Name ASC) with HasCustomSortOrder=false.
	for gid, cfg := range subRepo.configs[subID] {
		cfg.SortOrder = 0
		subRepo.configs[subID][gid] = cfg
	}
	plazaInput[4].SortOrder = 0
	subSvc.InvalidateCaches(ctx)

	defaultPlaza, _ := apiKeySvc.FilterAndOverlaySubsitePlazaGroups(ctx, userID, tenant, plazaInput, nil, nil)
	defaultNames := make([]string, 0, len(defaultPlaza))
	for _, pg := range defaultPlaza {
		require.False(t, pg.HasCustomSortOrder)
		defaultNames = append(defaultNames, pg.Name)
	}
	require.Equal(t, []string{"4", "3", "1", "2", "SelfOp-2.5"}, defaultNames)
}

func TestSubsiteConsole_UpdateOwnerGroupSortOrders_MixedAndFailClosed(t *testing.T) {
	ctx := context.Background()
	subID := int64(80)
	otherSubID := int64(81)
	ownerID := int64(800)

	subsite := &Subsite{ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0}
	subRepo := &sortOrderTestSubsiteRepo{
		subsites: map[int64]*Subsite{subID: subsite},
		distGroups: []SubsiteDistributableGroup{
			{ID: 10, Name: "Hosted-A", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 20, Name: "Hosted-B", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 30, Name: "Exclusive-Denied", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, IsExclusive: true, SubsiteDistributable: true},
		},
		configs: map[int64]map[int64]SubsiteGroupConfig{
			subID: {
				10: {SubsiteID: subID, GroupID: 10, Enabled: true, DisplayName: "OpenAI-A", RateMultiplier: 1.5, SortOrder: 30, DisabledModels: []string{"o1-mini"}},
				20: {SubsiteID: subID, GroupID: 20, Enabled: true, DisplayName: "OpenAI-B", RateMultiplier: 1.6, SortOrder: 10},
			},
		},
		ownerAllowed: map[int64][]int64{ownerID: {}},
	}
	groupRepo := &sortOrderTestGroupRepo{
		groups: map[int64]*Group{
			500: {ID: 500, Name: "SelfOp-Own", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.2, SortOrder: 20, SubsiteID: &subID},
			600: {ID: 600, Name: "SelfOp-Foreign", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.2, SortOrder: 5, SubsiteID: &otherSubID},
		},
		nextID: 600,
	}

	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(nil, groupRepo, nil)

	// 1. Fail-closed BEFORE any write if batch contains foreign self-operated group.
	_, err := consoleSvc.UpdateOwnerGroupSortOrders(ctx, subsite, []SubsiteGroupSortOrderUpdate{
		{GroupID: 10, SortOrder: 0},
		{GroupID: 600, SortOrder: 10},
	})
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)
	require.Equal(t, 0, subRepo.batchSortCalls)
	require.Equal(t, 0, groupRepo.subsiteSortHits)
	require.Equal(t, 30, subRepo.configs[subID][10].SortOrder)
	require.Equal(t, 5, groupRepo.groups[600].SortOrder)

	// 2. Fail-closed on unauthorized exclusive group.
	_, err = consoleSvc.UpdateOwnerGroupSortOrders(ctx, subsite, []SubsiteGroupSortOrderUpdate{
		{GroupID: 30, SortOrder: 0},
	})
	require.ErrorIs(t, err, ErrSubsiteGroupNotDistributable)

	// 3. Reject negative / oversized sort_order and duplicate group_id.
	_, err = consoleSvc.UpdateOwnerGroupSortOrders(ctx, subsite, []SubsiteGroupSortOrderUpdate{
		{GroupID: 10, SortOrder: -1},
	})
	require.Error(t, err)
	_, err = consoleSvc.UpdateOwnerGroupSortOrders(ctx, subsite, []SubsiteGroupSortOrderUpdate{
		{GroupID: 10, SortOrder: 1000001},
	})
	require.Error(t, err)
	_, err = consoleSvc.UpdateOwnerGroupSortOrders(ctx, subsite, []SubsiteGroupSortOrderUpdate{
		{GroupID: 10, SortOrder: 0},
		{GroupID: 10, SortOrder: 10},
	})
	require.Error(t, err)

	// 4. Valid mixed update (hosted + self-operated) persists sort_order without clobbering existing fields.
	updatedCount, err := consoleSvc.UpdateOwnerGroupSortOrders(ctx, subsite, []SubsiteGroupSortOrderUpdate{
		{GroupID: 500, SortOrder: 0},
		{GroupID: 10, SortOrder: 10},
		{GroupID: 20, SortOrder: 20},
	})
	require.NoError(t, err)
	require.Equal(t, 3, updatedCount)
	require.Equal(t, 1, subRepo.batchSortCalls)
	require.Equal(t, 1, groupRepo.subsiteSortHits)
	require.Equal(t, 10, subRepo.configs[subID][10].SortOrder)
	require.Equal(t, "OpenAI-A", subRepo.configs[subID][10].DisplayName)
	require.Equal(t, 1.5, subRepo.configs[subID][10].RateMultiplier)
	require.Equal(t, []string{"o1-mini"}, subRepo.configs[subID][10].DisabledModels)
	require.Equal(t, 0, groupRepo.groups[500].SortOrder)

	// 5. ListOwnerGroups & ListOwnerAssignableGroups return sorted order.
	ownerGroups, err := consoleSvc.ListOwnerGroups(ctx, subsite)
	require.NoError(t, err)
	require.Len(t, ownerGroups, 2)
	require.Equal(t, []int64{10, 20}, []int64{ownerGroups[0].GroupID, ownerGroups[1].GroupID})

	assignable, err := consoleSvc.ListOwnerAssignableGroups(ctx, subsite)
	require.NoError(t, err)
	require.Len(t, assignable, 3)
	require.Equal(t, []int64{500, 10, 20}, []int64{assignable[0].GroupID, assignable[1].GroupID, assignable[2].GroupID})
	require.Equal(t, []int{0, 10, 20}, []int{assignable[0].SortOrder, assignable[1].SortOrder, assignable[2].SortOrder})

	// 6. CreateOwnerSelfOperatedGroup & UpdateOwnerSelfOperatedGroup accept optional SortOrder.
	initSort := 25
	created, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, subsite, SubsiteSelfOperatedGroupCreateInput{
		Name:                    "SelfOp-New",
		Platform:                PlatformOpenAI,
		RateMultiplier:          1.0,
		SelfOperatedFundingMode: SubsiteFundingModeBonusOnly,
		SortOrder:               &initSort,
	})
	require.NoError(t, err)
	require.Equal(t, 25, created.SortOrder)

	nextSort := 5
	updated, err := consoleSvc.UpdateOwnerSelfOperatedGroup(ctx, subsite, created.ID, SubsiteSelfOperatedGroupUpdateInput{
		SortOrder: &nextSort,
	})
	require.NoError(t, err)
	require.Equal(t, 5, updated.SortOrder)

	badSort := -2
	_, err = consoleSvc.UpdateOwnerSelfOperatedGroup(ctx, subsite, created.ID, SubsiteSelfOperatedGroupUpdateInput{
		SortOrder: &badSort,
	})
	require.Error(t, err)
}
