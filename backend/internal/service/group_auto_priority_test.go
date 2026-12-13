//go:build unit

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func autoPriorityFloat64Ptr(v float64) *float64 { return &v }
func autoPriorityInt64Ptr(v int64) *int64       { return &v }

func TestPlanGroupAccountPrioritiesByRate(t *testing.T) {
	t.Run("sorts by effective rate multiplier asc with deterministic tie-breakers", func(t *testing.T) {
		accounts := []Account{
			{
				ID:             30,
				Name:           "expensive-1.5x",
				Platform:       PlatformOpenAI,
				Type:           AccountTypeAPIKey,
				Status:         StatusActive,
				Schedulable:    true,
				Priority:       1,
				RateMultiplier: autoPriorityFloat64Ptr(1.5),
				GroupIDs:       []int64{10},
				AccountGroups:  []AccountGroup{{GroupID: 10, AccountID: 30, Priority: 50}},
			},
			{
				ID:             20,
				Name:           "default-1.0x-higher-old-prio",
				Platform:       PlatformOpenAI,
				Type:           AccountTypeAPIKey,
				Status:         StatusActive,
				Schedulable:    true,
				Priority:       5,
				RateMultiplier: nil, // defaults to 1.0
				GroupIDs:       []int64{10, 11},
				AccountGroups:  []AccountGroup{{GroupID: 10, AccountID: 20, Priority: 5}},
			},
			{
				ID:             10,
				Name:           "default-1.0x-lower-old-prio",
				Platform:       PlatformOpenAI,
				Type:           AccountTypeAPIKey,
				Status:         StatusActive,
				Schedulable:    true,
				Priority:       2,
				RateMultiplier: autoPriorityFloat64Ptr(1.0),
				GroupIDs:       []int64{10},
				AccountGroups:  []AccountGroup{{GroupID: 10, AccountID: 10, Priority: 2}},
			},
			{
				ID:             40,
				Name:           "cheap-0.5x",
				Platform:       PlatformOpenAI,
				Type:           AccountTypeAPIKey,
				Status:         StatusActive,
				Schedulable:    true,
				Priority:       50,
				RateMultiplier: autoPriorityFloat64Ptr(0.5),
				GroupIDs:       []int64{10},
				AccountGroups:  []AccountGroup{{GroupID: 10, AccountID: 40, Priority: 50}},
			},
			{
				ID:             50,
				Name:           "free-0x",
				Platform:       PlatformOpenAI,
				Type:           AccountTypeAPIKey,
				Status:         StatusDisabled,
				Schedulable:    false,
				Priority:       99,
				RateMultiplier: autoPriorityFloat64Ptr(0),
				GroupIDs:       []int64{10},
				AccountGroups:  []AccountGroup{{GroupID: 10, AccountID: 50, Priority: 99}},
			},
		}

		plan := PlanGroupAccountPrioritiesByRate(10, "OpenAI Main", accounts)
		require.Equal(t, int64(10), plan.GroupID)
		require.Equal(t, "OpenAI Main", plan.GroupName)
		require.False(t, plan.Applied)
		require.Equal(t, 5, plan.TotalAccounts)
		require.Len(t, plan.Items, 5)

		// Order: 50 (0x) -> 40 (0.5x) -> 10 (1.0x, old prio 2) -> 20 (1.0x, old prio 5) -> 30 (1.5x)
		gotIDs := []int64{plan.Items[0].AccountID, plan.Items[1].AccountID, plan.Items[2].AccountID, plan.Items[3].AccountID, plan.Items[4].AccountID}
		require.Equal(t, []int64{50, 40, 10, 20, 30}, gotIDs)
		for idx, item := range plan.Items {
			require.Equal(t, idx+1, item.NewPriority)
			require.True(t, item.Changed)
		}
		require.Equal(t, 5, plan.ChangedCount)
		require.Equal(t, 2, plan.Items[3].SharedGroupCount)
	})

	t.Run("detects account_groups priority drift even when account.Priority matches", func(t *testing.T) {
		accounts := []Account{
			{
				ID:             1,
				Name:           "already-1-but-ag-50",
				Priority:       1,
				RateMultiplier: autoPriorityFloat64Ptr(0.5),
				AccountGroups:  []AccountGroup{{GroupID: 7, AccountID: 1, Priority: 50}},
			},
			{
				ID:             2,
				Name:           "already-2-synced",
				Priority:       2,
				RateMultiplier: autoPriorityFloat64Ptr(1.0),
				AccountGroups:  []AccountGroup{{GroupID: 7, AccountID: 2, Priority: 2}},
			},
		}
		plan := PlanGroupAccountPrioritiesByRate(7, "G7", accounts)
		require.Equal(t, 1, plan.ChangedCount)
		require.True(t, plan.Items[0].Changed)
		require.False(t, plan.Items[1].Changed)
	})

	t.Run("empty group returns clean empty plan", func(t *testing.T) {
		plan := PlanGroupAccountPrioritiesByRate(9, "Empty", nil)
		require.Equal(t, 0, plan.TotalAccounts)
		require.Equal(t, 0, plan.ChangedCount)
		require.Empty(t, plan.Items)
	})
}

func TestAccountListHasUpstreamBalanceContext(t *testing.T) {
	require.False(t, AccountListHasUpstreamBalanceFromContext(context.Background()))
	require.False(t, AccountListHasUpstreamBalanceFromContext(WithAccountListHasUpstreamBalance(context.Background(), false)))
	require.True(t, AccountListHasUpstreamBalanceFromContext(WithAccountListHasUpstreamBalance(context.Background(), true)))
}

type stubGroupAutoPriorityGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *stubGroupAutoPriorityGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	g, ok := r.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

func (r *stubGroupAutoPriorityGroupRepo) ListBySubsiteID(_ context.Context, _ int64, params pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *stubGroupAutoPriorityGroupRepo) ListAllSelfOperated(_ context.Context, _ *int64, params pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *stubGroupAutoPriorityGroupRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Group, error) {
	g, ok := r.groups[id]
	if !ok || g.SubsiteID == nil || *g.SubsiteID != subsiteID {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

type stubGroupAutoPriorityAccountRepo struct {
	AccountRepository
	accounts       []Account
	capacityRows   []GroupAccountCapacityRow
	capacityErr    error
	applyCalled    bool
	applyGroupID   int64
	applySubsiteID *int64
	applyUpdates   []AccountPriorityUpdate
}

func (r *stubGroupAutoPriorityAccountRepo) ListAllWithFilters(_ context.Context, _, _, _, _ string, groupID int64, _ string) ([]Account, error) {
	var out []Account
	for _, a := range r.accounts {
		for _, gid := range a.GroupIDs {
			if gid == groupID {
				out = append(out, a)
				break
			}
		}
	}
	return out, nil
}

func (r *stubGroupAutoPriorityAccountRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _, _ string) ([]Account, *pagination.PaginationResult, error) {
	return r.ListBySubsiteIDWithFilters(context.Background(), subsiteID, params, SubsiteAccountListFilter{})
}

func (r *stubGroupAutoPriorityAccountRepo) ListAllSelfOperated(_ context.Context, _ *int64, params pagination.PaginationParams, _, _, _, _ string) ([]Account, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *stubGroupAutoPriorityAccountRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Account, error) {
	for _, a := range r.accounts {
		if a.ID == id && a.SubsiteID != nil && *a.SubsiteID == subsiteID {
			cp := a
			return &cp, nil
		}
	}
	return nil, ErrAccountNotFound
}

func (r *stubGroupAutoPriorityAccountRepo) ListBySubsiteIDWithFilters(_ context.Context, subsiteID int64, params pagination.PaginationParams, filter SubsiteAccountListFilter) ([]Account, *pagination.PaginationResult, error) {
	var out []Account
	for _, a := range r.accounts {
		if a.SubsiteID == nil || *a.SubsiteID != subsiteID {
			continue
		}
		if filter.GroupID > 0 {
			matched := false
			for _, gid := range a.GroupIDs {
				if gid == filter.GroupID {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, a)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *stubGroupAutoPriorityAccountRepo) ListSchedulableCapacityByGroupIDs(_ context.Context, groupIDs []int64) ([]GroupAccountCapacityRow, error) {
	if r.capacityErr != nil {
		return nil, r.capacityErr
	}
	want := make(map[int64]struct{}, len(groupIDs))
	for _, gid := range groupIDs {
		want[gid] = struct{}{}
	}
	var out []GroupAccountCapacityRow
	for _, row := range r.capacityRows {
		if _, ok := want[row.GroupID]; ok {
			out = append(out, row)
		}
	}
	return out, nil
}

func (r *stubGroupAutoPriorityAccountRepo) ApplyGroupAccountPriorities(_ context.Context, groupID int64, expectedSubsiteID *int64, updates []AccountPriorityUpdate) (int, error) {
	r.applyCalled = true
	r.applyGroupID = groupID
	r.applySubsiteID = expectedSubsiteID
	r.applyUpdates = append([]AccountPriorityUpdate(nil), updates...)
	return len(updates), nil
}

type stubSubsiteAccountLoadReader struct {
	loads map[int64]*AccountLoadInfo
	err   error
}

func (r *stubSubsiteAccountLoadReader) GetAccountsLoadBatch(_ context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	if r.err != nil {
		return nil, r.err
	}
	out := make(map[int64]*AccountLoadInfo, len(accounts))
	for _, a := range accounts {
		if info, ok := r.loads[a.ID]; ok {
			out[a.ID] = info
		}
	}
	return out, nil
}

func TestAdminGroupAutoPriorityByRate(t *testing.T) {
	grpRepo := &stubGroupAutoPriorityGroupRepo{
		groups: map[int64]*Group{
			1: {ID: 1, Name: "Main Claude", Platform: PlatformAnthropic, Status: StatusActive},
			2: {ID: 2, Name: "Subsite Group", Platform: PlatformAnthropic, Status: StatusActive, SubsiteID: autoPriorityInt64Ptr(99)},
		},
	}
	accRepo := &stubGroupAutoPriorityAccountRepo{
		accounts: []Account{
			{ID: 101, Name: "high", Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(2.0), GroupIDs: []int64{1}},
			{ID: 102, Name: "low", Priority: 10, RateMultiplier: autoPriorityFloat64Ptr(0.3), GroupIDs: []int64{1}},
		},
	}
	svc := &adminServiceImpl{groupRepo: grpRepo, accountRepo: accRepo}

	// Preview does not mutate.
	preview, err := svc.PreviewGroupAutoPriorityByRate(context.Background(), 1)
	require.NoError(t, err)
	require.False(t, preview.Applied)
	require.False(t, accRepo.applyCalled)
	require.Equal(t, int64(102), preview.Items[0].AccountID)
	require.Equal(t, 1, preview.Items[0].NewPriority)
	require.Equal(t, int64(101), preview.Items[1].AccountID)
	require.Equal(t, 2, preview.Items[1].NewPriority)

	// Apply invokes atomic repository updater with nil expectedSubsiteID.
	applied, err := svc.AutoConfigureGroupPriorityByRate(context.Background(), 1)
	require.NoError(t, err)
	require.True(t, applied.Applied)
	require.Equal(t, 2, applied.UpdatedCount)
	require.True(t, accRepo.applyCalled)
	require.Equal(t, int64(1), accRepo.applyGroupID)
	require.Nil(t, accRepo.applySubsiteID)
	require.Equal(t, []AccountPriorityUpdate{
		{AccountID: 102, NewPriority: 1},
		{AccountID: 101, NewPriority: 2},
	}, accRepo.applyUpdates)

	// Subsite-owned group rejected on main-site admin endpoint.
	_, err = svc.AutoConfigureGroupPriorityByRate(context.Background(), 2)
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	// Scoped non-full-pool admin rejected.
	scopedCtx := WithAccountOwnerScope(context.Background(), 77, 1)
	_, err = svc.AutoConfigureGroupPriorityByRate(scopedCtx, 1)
	require.Error(t, err)
}

func TestSubsiteSelfOperatedGroupConcurrencyAndAutoPriority(t *testing.T) {
	subsite := &Subsite{ID: 42}
	otherSubsiteID := int64(99)
	grpRepo := &stubGroupAutoPriorityGroupRepo{
		groups: map[int64]*Group{
			10: {ID: 10, Name: "SelfOp A", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: autoPriorityInt64Ptr(42)},
			11: {ID: 11, Name: "SelfOp Empty", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: autoPriorityInt64Ptr(42)},
			12: {ID: 12, Name: "Foreign Group", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &otherSubsiteID},
		},
	}
	accRepo := &stubGroupAutoPriorityAccountRepo{
		accounts: []Account{
			{ID: 201, Name: "s-expensive", SubsiteID: autoPriorityInt64Ptr(42), Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(1.2), GroupIDs: []int64{10}},
			{ID: 202, Name: "s-cheap", SubsiteID: autoPriorityInt64Ptr(42), Priority: 8, RateMultiplier: autoPriorityFloat64Ptr(0.4), GroupIDs: []int64{10}},
			{ID: 203, Name: "foreign", SubsiteID: &otherSubsiteID, Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(0.1), GroupIDs: []int64{10}},
		},
		capacityRows: []GroupAccountCapacityRow{
			{GroupID: 10, AccountID: 201, Concurrency: 5},
			{GroupID: 10, AccountID: 202, Concurrency: 10},
			{GroupID: 12, AccountID: 203, Concurrency: 20},
		},
	}
	loadReader := &stubSubsiteAccountLoadReader{
		loads: map[int64]*AccountLoadInfo{
			201: {AccountID: 201, CurrentConcurrency: 3},
			202: {AccountID: 202, CurrentConcurrency: 4},
			203: {AccountID: 203, CurrentConcurrency: 9},
		},
	}
	consoleSvc := &SubsiteConsoleService{
		accountRepo:    accRepo,
		groupRepo:      grpRepo,
		concurrencySvc: loadReader,
	}

	// #1069: Live active request count per owned group, foreign group strictly excluded.
	concMap, ok := consoleSvc.LoadOwnerSelfOperatedGroupsConcurrency(context.Background(), subsite, []Group{
		*grpRepo.groups[10],
		*grpRepo.groups[11],
		*grpRepo.groups[12],
	})
	require.True(t, ok)
	require.Equal(t, SubsiteSelfOperatedGroupConcurrency{CurrentConcurrency: 7, MaxConcurrency: 15}, concMap[10])
	require.Equal(t, SubsiteSelfOperatedGroupConcurrency{CurrentConcurrency: 0, MaxConcurrency: 0}, concMap[11])
	_, hasForeign := concMap[12]
	require.False(t, hasForeign)

	// Graceful degrade when Redis batch errors.
	loadReader.err = errors.New("redis unavailable")
	_, ok = consoleSvc.LoadOwnerSelfOperatedGroupsConcurrency(context.Background(), subsite, []Group{*grpRepo.groups[10]})
	require.False(t, ok)
	loadReader.err = nil

	// #1070: Subsite auto-priority applies strictly to owned accounts with expectedSubsiteID=42.
	res, err := consoleSvc.AutoConfigureOwnerSelfOperatedGroupPriorityByRate(context.Background(), subsite, 10)
	require.NoError(t, err)
	require.True(t, res.Applied)
	require.Equal(t, 2, res.TotalAccounts)
	require.Equal(t, 2, res.UpdatedCount)
	require.NotNil(t, accRepo.applySubsiteID)
	require.Equal(t, int64(42), *accRepo.applySubsiteID)
	require.Equal(t, []AccountPriorityUpdate{
		{AccountID: 202, NewPriority: 1},
		{AccountID: 201, NewPriority: 2},
	}, accRepo.applyUpdates)

	// Foreign group rejected with strict cross-site isolation error.
	_, err = consoleSvc.AutoConfigureOwnerSelfOperatedGroupPriorityByRate(context.Background(), subsite, 12)
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
}
