//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type plazaTestChannelPubSub struct {
	mu        sync.Mutex
	handlers  []func()
	published int
}

func (p *plazaTestChannelPubSub) NotifyUpdate(_ context.Context) error {
	p.mu.Lock()
	p.published++
	hs := append([]func(){}, p.handlers...)
	p.mu.Unlock()
	for _, h := range hs {
		h()
	}
	return nil
}

func (p *plazaTestChannelPubSub) SubscribeUpdates(_ context.Context, handler func()) {
	if handler == nil {
		return
	}
	p.mu.Lock()
	p.handlers = append(p.handlers, handler)
	p.mu.Unlock()
}

func (p *plazaTestChannelPubSub) publishCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.published
}

type plazaInvalidationChannelRepo struct {
	mu       sync.RWMutex
	channels map[int64]*Channel
	nextID   int64
}

func newPlazaInvalidationChannelRepo() *plazaInvalidationChannelRepo {
	return &plazaInvalidationChannelRepo{
		channels: make(map[int64]*Channel),
		nextID:   1,
	}
}

func (r *plazaInvalidationChannelRepo) Create(_ context.Context, ch *Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch.ID == 0 {
		ch.ID = r.nextID
		r.nextID++
	}
	cp := *ch
	cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
	cp.ModelPricing = append([]ChannelModelPricing(nil), ch.ModelPricing...)
	r.channels[cp.ID] = &cp
	return nil
}

func (r *plazaInvalidationChannelRepo) GetByID(_ context.Context, id int64) (*Channel, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ch, ok := r.channels[id]
	if !ok {
		return nil, ErrChannelNotFound
	}
	cp := *ch
	cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
	cp.ModelPricing = append([]ChannelModelPricing(nil), ch.ModelPricing...)
	return &cp, nil
}

func (r *plazaInvalidationChannelRepo) Update(_ context.Context, ch *Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *ch
	cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
	cp.ModelPricing = append([]ChannelModelPricing(nil), ch.ModelPricing...)
	r.channels[cp.ID] = &cp
	return nil
}

func (r *plazaInvalidationChannelRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.channels, id)
	return nil
}

func (r *plazaInvalidationChannelRepo) List(_ context.Context, _ pagination.PaginationParams, _, _ string) ([]Channel, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{}, nil
}

func (r *plazaInvalidationChannelRepo) ListAll(_ context.Context) ([]Channel, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Channel, 0, len(r.channels))
	for _, ch := range r.channels {
		cp := *ch
		cp.GroupIDs = append([]int64(nil), ch.GroupIDs...)
		cp.ModelPricing = append([]ChannelModelPricing(nil), ch.ModelPricing...)
		out = append(out, cp)
	}
	return out, nil
}

func (r *plazaInvalidationChannelRepo) ExistsByName(_ context.Context, name string) (bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, ch := range r.channels {
		if ch.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *plazaInvalidationChannelRepo) ExistsByNameExcluding(_ context.Context, name string, excludeID int64) (bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, ch := range r.channels {
		if ch.Name == name && ch.ID != excludeID {
			return true, nil
		}
	}
	return false, nil
}

func (r *plazaInvalidationChannelRepo) GetGroupIDs(_ context.Context, channelID int64) ([]int64, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ch, ok := r.channels[channelID]
	if !ok {
		return nil, nil
	}
	return append([]int64(nil), ch.GroupIDs...), nil
}

func (r *plazaInvalidationChannelRepo) SetGroupIDs(_ context.Context, channelID int64, groupIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		ch.GroupIDs = append([]int64(nil), groupIDs...)
	}
	return nil
}

func (r *plazaInvalidationChannelRepo) GetChannelIDByGroupID(_ context.Context, groupID int64) (int64, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, ch := range r.channels {
		for _, gid := range ch.GroupIDs {
			if gid == groupID {
				return ch.ID, nil
			}
		}
	}
	return 0, nil
}

func (r *plazaInvalidationChannelRepo) GetGroupsInOtherChannels(_ context.Context, channelID int64, groupIDs []int64) ([]int64, error) {
	return nil, nil
}

func (r *plazaInvalidationChannelRepo) GetGroupPlatforms(_ context.Context, groupIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(groupIDs))
	for _, gid := range groupIDs {
		out[gid] = PlatformAnthropic
	}
	return out, nil
}

func (r *plazaInvalidationChannelRepo) ListModelPricing(_ context.Context, _ int64) ([]ChannelModelPricing, error) {
	return nil, nil
}
func (r *plazaInvalidationChannelRepo) CreateModelPricing(_ context.Context, _ *ChannelModelPricing) error {
	return nil
}
func (r *plazaInvalidationChannelRepo) UpdateModelPricing(_ context.Context, _ *ChannelModelPricing) error {
	return nil
}
func (r *plazaInvalidationChannelRepo) DeleteModelPricing(_ context.Context, _ int64) error {
	return nil
}
func (r *plazaInvalidationChannelRepo) ReplaceModelPricing(_ context.Context, channelID int64, pricingList []ChannelModelPricing) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch, ok := r.channels[channelID]; ok {
		ch.ModelPricing = append([]ChannelModelPricing(nil), pricingList...)
	}
	return nil
}

type plazaInvalidationGroupRepo struct {
	GroupRepository
	mu     sync.RWMutex
	groups map[int64]*Group
	nextID int64
}

func newPlazaInvalidationGroupRepo() *plazaInvalidationGroupRepo {
	return &plazaInvalidationGroupRepo{
		groups: make(map[int64]*Group),
		nextID: 1,
	}
}

func (r *plazaInvalidationGroupRepo) Create(_ context.Context, group *Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if group.ID == 0 {
		group.ID = r.nextID
		r.nextID++
	}
	cp := *group
	r.groups[cp.ID] = &cp
	return nil
}

func (r *plazaInvalidationGroupRepo) ExistsByName(_ context.Context, name string) (bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, g := range r.groups {
		if g.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *plazaInvalidationGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	g, ok := r.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

func (r *plazaInvalidationGroupRepo) GetByIDLite(ctx context.Context, id int64) (*Group, error) {
	return r.GetByID(ctx, id)
}

func (r *plazaInvalidationGroupRepo) Update(_ context.Context, group *Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *group
	r.groups[cp.ID] = &cp
	return nil
}

func (r *plazaInvalidationGroupRepo) DeleteCascade(_ context.Context, id int64) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.groups, id)
	return nil, nil
}

func (r *plazaInvalidationGroupRepo) ListActive(_ context.Context) ([]Group, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Group, 0, len(r.groups))
	for _, g := range r.groups {
		if g.Status == StatusActive {
			out = append(out, *g)
		}
	}
	return out, nil
}

func (r *plazaInvalidationGroupRepo) UpdateSortOrders(_ context.Context, updates []GroupSortOrderUpdate) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range updates {
		if g, ok := r.groups[u.ID]; ok {
			g.SortOrder = u.SortOrder
		}
	}
	return nil
}

func TestModelPlazaService_InvalidatedAcrossReplicasOnGroupAndChannelMutations(t *testing.T) {
	ctx := context.Background()
	chRepo := newPlazaInvalidationChannelRepo()
	grpRepo := newPlazaInvalidationGroupRepo()
	pubSub := &plazaTestChannelPubSub{}

	// Seed initial active group + channel with priced model.
	require.NoError(t, grpRepo.Create(ctx, &Group{
		ID:             10,
		Name:           "alpha",
		Platform:       PlatformAnthropic,
		Status:         StatusActive,
		RateMultiplier: 1.0,
		IsExclusive:    false,
	}))
	inPrice := 0.000003
	outPrice := 0.000015
	require.NoError(t, chRepo.Create(ctx, &Channel{
		ID:       1,
		Name:     "ch-alpha",
		Status:   StatusActive,
		GroupIDs: []int64{10},
		ModelPricing: []ChannelModelPricing{{
			Platform:    PlatformAnthropic,
			Models:      []string{"claude-sonnet-4-5"},
			InputPrice:  &inPrice,
			OutputPrice: &outPrice,
		}},
	}))

	// Two replicas share DB repositories and ChannelCachePubSub.
	writerChannelSvc := NewChannelService(chRepo, grpRepo, nil, nil, pubSub)
	writerAdminSvc := &adminServiceImpl{groupRepo: grpRepo, channelCacheInvalidator: writerChannelSvc}
	writerPlazaSvc := ProvideModelPlazaService(chRepo, grpRepo, nil, nil, nil, nil, writerChannelSvc, writerAdminSvc, nil)
	writerPlazaSvc.cacheTTL = 5 * time.Minute

	peerChannelSvc := NewChannelService(chRepo, grpRepo, nil, nil, pubSub)
	peerAdminSvc := &adminServiceImpl{groupRepo: grpRepo, channelCacheInvalidator: peerChannelSvc}
	peerPlazaSvc := ProvideModelPlazaService(chRepo, grpRepo, nil, nil, nil, nil, peerChannelSvc, peerAdminSvc, nil)
	peerPlazaSvc.cacheTTL = 5 * time.Minute

	// Warm caches on both replicas.
	wGroups, err := writerPlazaSvc.ListGroups(ctx)
	require.NoError(t, err)
	require.Len(t, wGroups, 1)
	require.False(t, wGroups[0].IsExclusive)

	pGroups, err := peerPlazaSvc.ListGroups(ctx)
	require.NoError(t, err)
	require.Len(t, pGroups, 1)
	require.False(t, pGroups[0].IsExclusive)

	// 1. Group Update (toggle is_exclusive) invalidates writer & peer immediately.
	isExclusive := true
	wVerBefore := writerPlazaSvc.CacheVersion()
	pVerBefore := peerPlazaSvc.CacheVersion()
	_, err = writerAdminSvc.UpdateGroup(ctx, 10, &UpdateGroupInput{IsExclusive: &isExclusive})
	require.NoError(t, err)
	require.Greater(t, writerPlazaSvc.CacheVersion(), wVerBefore)
	require.Greater(t, peerPlazaSvc.CacheVersion(), pVerBefore)

	pGroupsAfterExclusive, err := peerPlazaSvc.ListGroups(ctx)
	require.NoError(t, err)
	require.Len(t, pGroupsAfterExclusive, 1)
	require.True(t, pGroupsAfterExclusive[0].IsExclusive, "peer replica must observe group exclusivity change without waiting for TTL")

	// 2. Group Update (disable group) removes group from peer immediately.
	_, err = writerAdminSvc.UpdateGroup(ctx, 10, &UpdateGroupInput{Status: "inactive"})
	require.NoError(t, err)
	pGroupsAfterDisable, err := peerPlazaSvc.ListGroups(ctx)
	require.NoError(t, err)
	require.Empty(t, pGroupsAfterDisable, "disabled group must disappear immediately across replicas")

	// Re-enable group for channel & delete checks.
	_, err = writerAdminSvc.UpdateGroup(ctx, 10, &UpdateGroupInput{Status: StatusActive})
	require.NoError(t, err)
	pGroupsReenabled, err := peerPlazaSvc.ListGroups(ctx)
	require.NoError(t, err)
	require.Len(t, pGroupsReenabled, 1)

	// 3. Channel Update (model pricing change) invalidates writer & peer immediately.
	newInPrice := 0.000009
	updatedPricing := []ChannelModelPricing{{
		Platform:    PlatformAnthropic,
		Models:      []string{"claude-opus-4-6"},
		InputPrice:  &newInPrice,
		OutputPrice: &outPrice,
	}}
	wVerBeforeCh := writerPlazaSvc.CacheVersion()
	pVerBeforeCh := peerPlazaSvc.CacheVersion()
	_, err = writerChannelSvc.Update(ctx, 1, &UpdateChannelInput{ModelPricing: &updatedPricing})
	require.NoError(t, err)
	require.Greater(t, writerPlazaSvc.CacheVersion(), wVerBeforeCh)
	require.Greater(t, peerPlazaSvc.CacheVersion(), pVerBeforeCh)

	pGroupsAfterCh, err := peerPlazaSvc.ListGroups(ctx)
	require.NoError(t, err)
	require.Len(t, pGroupsAfterCh, 1)
	require.Len(t, pGroupsAfterCh[0].Models, 1)
	require.Equal(t, "claude-opus-4-6", pGroupsAfterCh[0].Models[0].Name)

	// 4. Group Create + UpdateSortOrders + Delete all trigger invalidation.
	created, err := writerAdminSvc.CreateGroup(ctx, &CreateGroupInput{
		Name:           "beta",
		Platform:       PlatformAnthropic,
		RateMultiplier: 1.5,
	})
	require.NoError(t, err)
	require.NotNil(t, created)

	pVerBeforeSort := peerPlazaSvc.CacheVersion()
	require.NoError(t, writerAdminSvc.UpdateGroupSortOrders(ctx, []GroupSortOrderUpdate{{ID: created.ID, SortOrder: 1}}))
	require.Greater(t, peerPlazaSvc.CacheVersion(), pVerBeforeSort)

	pVerBeforeDel := peerPlazaSvc.CacheVersion()
	require.NoError(t, writerAdminSvc.DeleteGroup(ctx, 10))
	require.Greater(t, peerPlazaSvc.CacheVersion(), pVerBeforeDel)
	pGroupsAfterDel, err := peerPlazaSvc.ListGroups(ctx)
	require.NoError(t, err)
	require.Empty(t, pGroupsAfterDel)

	// 5. Channel Delete triggers invalidation too.
	pVerBeforeChDel := peerPlazaSvc.CacheVersion()
	require.NoError(t, writerChannelSvc.Delete(ctx, 1))
	require.Greater(t, peerPlazaSvc.CacheVersion(), pVerBeforeChDel)
	require.Greater(t, pubSub.publishCount(), 0)
}

type copyAccountsGroupRepoStub struct {
	*plazaInvalidationGroupRepo
	srcAccounts map[int64][]int64
	bindErr     error
	events      *[]string
}

func (r *copyAccountsGroupRepoStub) GetAccountIDsByGroupIDs(_ context.Context, groupIDs []int64) ([]int64, error) {
	var out []int64
	for _, gid := range groupIDs {
		out = append(out, r.srcAccounts[gid]...)
	}
	return out, nil
}

func (r *copyAccountsGroupRepoStub) DeleteAccountGroupsByGroupID(_ context.Context, _ int64) (int64, error) {
	*r.events = append(*r.events, "delete_bindings")
	return 1, nil
}

func (r *copyAccountsGroupRepoStub) BindAccountsToGroup(_ context.Context, _ int64, _ []int64) error {
	*r.events = append(*r.events, "bind_accounts")
	return r.bindErr
}

func TestUpdateGroup_CopyAccountsFromGroupIDs_InvalidatesModelPlazaAfterAccountSwap(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name    string
		bindErr error
	}{
		{name: "success_invalidates_after_bind", bindErr: nil},
		{name: "partial_failure_invalidates_after_delete", bindErr: errors.New("bind failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := []string{}
			base := newPlazaInvalidationGroupRepo()
			require.NoError(t, base.Create(ctx, &Group{ID: 1, Name: "dst", Platform: PlatformAnthropic, Status: StatusActive}))
			require.NoError(t, base.Create(ctx, &Group{ID: 2, Name: "src", Platform: PlatformAnthropic, Status: StatusActive}))

			repo := &copyAccountsGroupRepoStub{
				plazaInvalidationGroupRepo: base,
				srcAccounts:                map[int64][]int64{2: {101, 102}},
				bindErr:                    tc.bindErr,
				events:                     &events,
			}
			svc := &adminServiceImpl{groupRepo: repo}
			svc.SetModelPlazaCacheInvalidator(func() {
				events = append(events, "invalidate_plaza")
			})

			_, err := svc.UpdateGroup(ctx, 1, &UpdateGroupInput{
				CopyAccountsFromGroupIDs: []int64{2},
			})
			if tc.bindErr != nil {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.NotEmpty(t, events)
			require.Equal(t, "invalidate_plaza", events[len(events)-1],
				"ModelPlaza cache must be invalidated again after account bindings are mutated (events=%v)", events)
		})
	}
}
