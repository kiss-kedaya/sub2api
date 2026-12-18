//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

type recordedGroupPriorityApply struct {
	groupID   int64
	subsiteID *int64
	updates   []AccountPriorityUpdate
}

type autoPrioritySyncGroupRepo struct {
	GroupRepository
	mu     sync.Mutex
	groups map[int64]*Group
	nextID int64
}

func (r *autoPrioritySyncGroupRepo) Create(_ context.Context, g *Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.groups == nil {
		r.groups = make(map[int64]*Group)
	}
	if g.ID == 0 {
		r.nextID++
		if r.nextID < 100 {
			r.nextID = 100
		}
		g.ID = r.nextID
	}
	cp := *g
	r.groups[g.ID] = &cp
	return nil
}

func (r *autoPrioritySyncGroupRepo) Update(_ context.Context, g *Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.groups[g.ID]; !ok {
		return ErrGroupNotFound
	}
	cp := *g
	r.groups[g.ID] = &cp
	return nil
}

func (r *autoPrioritySyncGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

func (r *autoPrioritySyncGroupRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.groups[id]
	if !ok || g.SubsiteID == nil || *g.SubsiteID != subsiteID {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

func (r *autoPrioritySyncGroupRepo) ExistsByName(_ context.Context, name string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, g := range r.groups {
		if g.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (r *autoPrioritySyncGroupRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Group
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID {
			out = append(out, *g)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *autoPrioritySyncGroupRepo) ListAllSelfOperated(_ context.Context, _ *int64, params pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{Page: params.Page, PageSize: params.PageSize}, nil
}

type autoPrioritySyncAccountRepo struct {
	AccountRepository
	mu                 sync.Mutex
	accounts           map[int64]*Account
	applies            []recordedGroupPriorityApply
	listAllCtxWasScope bool
}

func cloneAccountForAutoPriorityTest(a *Account) *Account {
	if a == nil {
		return nil
	}
	cp := *a
	if a.RateMultiplier != nil {
		v := *a.RateMultiplier
		cp.RateMultiplier = &v
	}
	if a.SubsiteID != nil {
		v := *a.SubsiteID
		cp.SubsiteID = &v
	}
	if a.GroupIDs != nil {
		cp.GroupIDs = append([]int64(nil), a.GroupIDs...)
	}
	if a.AccountGroups != nil {
		cp.AccountGroups = append([]AccountGroup(nil), a.AccountGroups...)
	}
	if a.Credentials != nil {
		cp.Credentials = mergeMap(nil, a.Credentials)
	}
	if a.Extra != nil {
		cp.Extra = mergeMap(nil, a.Extra)
	}
	return &cp
}

func (r *autoPrioritySyncAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return cloneAccountForAutoPriorityTest(acc), nil
}

func (r *autoPrioritySyncAccountRepo) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Account, 0, len(ids))
	for _, id := range ids {
		if acc, ok := r.accounts[id]; ok {
			out = append(out, cloneAccountForAutoPriorityTest(acc))
		}
	}
	return out, nil
}

func (r *autoPrioritySyncAccountRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[id]
	if !ok || acc.SubsiteID == nil || *acc.SubsiteID != subsiteID {
		return nil, ErrAccountNotFound
	}
	return cloneAccountForAutoPriorityTest(acc), nil
}

func (r *autoPrioritySyncAccountRepo) Update(_ context.Context, acc *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts[acc.ID] = cloneAccountForAutoPriorityTest(acc)
	return nil
}

func (r *autoPrioritySyncAccountRepo) BulkUpdate(_ context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		acc, ok := r.accounts[id]
		if !ok {
			continue
		}
		if updates.RateMultiplier != nil {
			v := *updates.RateMultiplier
			acc.RateMultiplier = &v
		}
		if updates.Priority != nil {
			acc.Priority = *updates.Priority
		}
	}
	return int64(len(ids)), nil
}

func (r *autoPrioritySyncAccountRepo) BindGroups(_ context.Context, accountID int64, groupIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[accountID]
	if !ok {
		return ErrAccountNotFound
	}
	acc.GroupIDs = append([]int64(nil), groupIDs...)
	return nil
}

func (r *autoPrioritySyncAccountRepo) ListAllWithFilters(ctx context.Context, _, _, _, _ string, groupID int64, _ string) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, _, scoped := AccountOwnerScopeDetail(ctx); scoped {
		r.listAllCtxWasScope = true
	}
	var out []Account
	for _, acc := range r.accounts {
		if acc.SubsiteID != nil && *acc.SubsiteID > 0 {
			continue
		}
		for _, gid := range acc.GroupIDs {
			if gid == groupID {
				out = append(out, *cloneAccountForAutoPriorityTest(acc))
				break
			}
		}
	}
	return out, nil
}

func (r *autoPrioritySyncAccountRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _, _ string) ([]Account, *pagination.PaginationResult, error) {
	return r.ListBySubsiteIDWithFilters(context.Background(), subsiteID, params, SubsiteAccountListFilter{})
}

func (r *autoPrioritySyncAccountRepo) ListAllSelfOperated(_ context.Context, _ *int64, params pagination.PaginationParams, _, _, _, _ string) ([]Account, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *autoPrioritySyncAccountRepo) ListBySubsiteIDWithFilters(_ context.Context, subsiteID int64, params pagination.PaginationParams, filter SubsiteAccountListFilter) ([]Account, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, acc := range r.accounts {
		if acc.SubsiteID == nil || *acc.SubsiteID != subsiteID {
			continue
		}
		if filter.GroupID > 0 {
			matched := false
			for _, gid := range acc.GroupIDs {
				if gid == filter.GroupID {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, *cloneAccountForAutoPriorityTest(acc))
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *autoPrioritySyncAccountRepo) ApplyGroupAccountPriorities(_ context.Context, groupID int64, expectedSubsiteID *int64, updates []AccountPriorityUpdate) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var subCopy *int64
	if expectedSubsiteID != nil {
		v := *expectedSubsiteID
		subCopy = &v
	}
	r.applies = append(r.applies, recordedGroupPriorityApply{
		groupID:   groupID,
		subsiteID: subCopy,
		updates:   append([]AccountPriorityUpdate(nil), updates...),
	})
	for _, u := range updates {
		if acc, ok := r.accounts[u.AccountID]; ok {
			found := false
			for i := range acc.AccountGroups {
				if acc.AccountGroups[i].GroupID == groupID {
					acc.AccountGroups[i].Priority = u.NewPriority
					found = true
				}
			}
			if !found {
				acc.AccountGroups = append(acc.AccountGroups, AccountGroup{
					AccountID: acc.ID,
					GroupID:   groupID,
					Priority:  u.NewPriority,
				})
			}
		}
	}
	return len(updates), nil
}

func (r *autoPrioritySyncAccountRepo) UpdateUpstreamBillingProbeSnapshot(
	_ context.Context,
	expected *Account,
	snapshot *UpstreamBillingProbeSnapshot,
	rateMultiplier *float64,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[expected.ID]
	if !ok || acc.Platform != expected.Platform || acc.Type != expected.Type || !reflect.DeepEqual(acc.Credentials, expected.Credentials) {
		return ErrUpstreamBillingProbeIdentityChanged
	}
	if acc.Extra == nil {
		acc.Extra = make(map[string]any)
	}
	acc.Extra[UpstreamBillingProbeExtraKey] = snapshot
	if snapshot.Status == UpstreamBillingProbeStatusOK && rateMultiplier != nil && upstreamBillingRateSyncEnabled(acc) {
		v := *rateMultiplier
		acc.RateMultiplier = &v
	}
	return nil
}

func (r *autoPrioritySyncAccountRepo) FindByExtraField(_ context.Context, key string, value any) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, acc := range r.accounts {
		if acc.Extra != nil && acc.Extra[key] == value {
			out = append(out, *cloneAccountForAutoPriorityTest(acc))
		}
	}
	return out, nil
}

type dynamicRateProbeHTTPStub struct {
	mu       sync.Mutex
	rateByID map[int64]float64
}

func (s *dynamicRateProbeHTTPStub) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	isRate := req != nil && strings.HasSuffix(req.URL.Path, "/sub2api/billing")
	if !isRate {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"isValid":true,"remaining":10,"unit":"USD","balance":10}`)),
		}, nil
	}
	s.mu.Lock()
	rate := s.rateByID[accountID]
	s.mu.Unlock()
	body := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":` +
		formatProbeTestRate(rate) + `,"resolved_rate_multiplier":` + formatProbeTestRate(rate) +
		`,"peak_rate_enabled":false,"effective_rate_multiplier":` + formatProbeTestRate(rate) +
		`,"observed_at":"2026-12-17T01:00:00Z"}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func (s *dynamicRateProbeHTTPStub) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return s.Do(req, proxyURL, accountID, accountConcurrency)
}

func formatProbeTestRate(v float64) string {
	return strings.TrimRight(strings.TrimRight(strings.ReplaceAll(
		strings.TrimSpace(
			func() string {
				return strings.TrimSpace(strings.ReplaceAll(
					string([]byte{}), "", "",
				))
			}(),
		), "", "",
	), "0"), ".") + func() string {
		switch v {
		case 0.2:
			return "0.2"
		case 0.3:
			return "0.3"
		case 0.4:
			return "0.4"
		case 0.5:
			return "0.5"
		case 0.8:
			return "0.8"
		case 1.0:
			return "1.0"
		case 1.5:
			return "1.5"
		case 2.0:
			return "2.0"
		default:
			return "1.0"
		}
	}()
}

func TestReconcileAutoPriorityGroupsForRateChangedAccounts_ToggleAndNoOpAndDedup(t *testing.T) {
	groupRepo := &autoPrioritySyncGroupRepo{
		groups: map[int64]*Group{
			1: {ID: 1, Name: "OptIn Active", Platform: PlatformOpenAI, Status: StatusActive, AutoPriorityByRateEnabled: true},
			2: {ID: 2, Name: "Default Off", Platform: PlatformOpenAI, Status: StatusActive, AutoPriorityByRateEnabled: false},
			3: {ID: 3, Name: "Inactive OptIn", Platform: PlatformOpenAI, Status: StatusDisabled, AutoPriorityByRateEnabled: true},
			4: {ID: 4, Name: "Already Optimal", Platform: PlatformOpenAI, Status: StatusActive, AutoPriorityByRateEnabled: true},
			5: {ID: 5, Name: "Composite", Platform: PlatformComposite, Status: StatusActive, AutoPriorityByRateEnabled: true},
		},
	}
	accountRepo := &autoPrioritySyncAccountRepo{
		accounts: map[int64]*Account{
			101: {ID: 101, Name: "expensive", Platform: PlatformOpenAI, Status: StatusActive, Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(2.0), GroupIDs: []int64{1, 2, 3, 5}},
			102: {ID: 102, Name: "cheapest", Platform: PlatformOpenAI, Status: StatusActive, Priority: 2, RateMultiplier: autoPriorityFloat64Ptr(0.3), GroupIDs: []int64{1, 2}},
			103: {ID: 103, Name: "mid", Platform: PlatformOpenAI, Status: StatusActive, Priority: 3, RateMultiplier: autoPriorityFloat64Ptr(1.0), GroupIDs: []int64{1}},
			104: {ID: 104, Name: "opt-1", Platform: PlatformOpenAI, Status: StatusActive, Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(0.2), GroupIDs: []int64{4}, AccountGroups: []AccountGroup{{GroupID: 4, AccountID: 104, Priority: 1}}},
			105: {ID: 105, Name: "opt-2", Platform: PlatformOpenAI, Status: StatusActive, Priority: 2, RateMultiplier: autoPriorityFloat64Ptr(1.0), GroupIDs: []int64{4}, AccountGroups: []AccountGroup{{GroupID: 4, AccountID: 105, Priority: 2}}},
		},
	}

	var updatedGroups []int64
	targets := []autoPriorityRateChangeTarget{
		autoPriorityTargetFromAccount(accountRepo.accounts[101]),
		autoPriorityTargetFromAccount(accountRepo.accounts[102]),
		autoPriorityTargetFromAccount(accountRepo.accounts[103]),
		autoPriorityTargetFromAccount(accountRepo.accounts[104]),
	}
	ReconcileAutoPriorityGroupsForRateChangedAccounts(
		context.Background(),
		accountRepo,
		groupRepo,
		targets,
		"unit_test",
		func(_ context.Context, groupID int64) {
			updatedGroups = append(updatedGroups, groupID)
		},
	)

	// Only group 1 should be written — and strictly ONCE despite 3 changed accounts in group 1.
	// Groups 2 (toggle off), 3 (disabled), 4 (already optimal no-op), 5 (composite) must be untouched.
	require.Len(t, accountRepo.applies, 1)
	require.Equal(t, int64(1), accountRepo.applies[0].groupID)
	require.Nil(t, accountRepo.applies[0].subsiteID)
	require.Equal(t, []AccountPriorityUpdate{
		{AccountID: 102, NewPriority: 1},
		{AccountID: 103, NewPriority: 2},
		{AccountID: 101, NewPriority: 3},
	}, accountRepo.applies[0].updates)
	require.Equal(t, []int64{1}, updatedGroups)
}

func TestReconcileAutoPriorityGroupsForRateChangedAccounts_StrictTenantIsolation(t *testing.T) {
	sub42 := int64(42)
	sub99 := int64(99)
	groupRepo := &autoPrioritySyncGroupRepo{
		groups: map[int64]*Group{
			1:  {ID: 1, Name: "Main OptIn", Platform: PlatformOpenAI, Status: StatusActive, AutoPriorityByRateEnabled: true},
			10: {ID: 10, Name: "Sub42 OptIn", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &sub42, AutoPriorityByRateEnabled: true},
			20: {ID: 20, Name: "Sub99 OptIn", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &sub99, AutoPriorityByRateEnabled: true},
		},
	}
	accountRepo := &autoPrioritySyncAccountRepo{
		accounts: map[int64]*Account{
			100: {ID: 100, Name: "main-a", Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(2.0), GroupIDs: []int64{1}},
			101: {ID: 101, Name: "main-b", Priority: 2, RateMultiplier: autoPriorityFloat64Ptr(0.5), GroupIDs: []int64{1}},
			200: {ID: 200, Name: "sub42-expensive", SubsiteID: &sub42, Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(1.5), GroupIDs: []int64{10}},
			201: {ID: 201, Name: "sub42-cheap", SubsiteID: &sub42, Priority: 5, RateMultiplier: autoPriorityFloat64Ptr(0.4), GroupIDs: []int64{10}},
			300: {ID: 300, Name: "sub99-foreign", SubsiteID: &sub99, Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(0.1), GroupIDs: []int64{10, 20}},
			301: {ID: 301, Name: "sub99-b", SubsiteID: &sub99, Priority: 2, RateMultiplier: autoPriorityFloat64Ptr(2.0), GroupIDs: []int64{20}},
		},
	}

	// Cross-tenant attempts must be completely ignored.
	ReconcileAutoPriorityGroupsForRateChangedAccounts(
		context.Background(),
		accountRepo,
		groupRepo,
		[]autoPriorityRateChangeTarget{
			{AccountID: 100, SubsiteID: nil, GroupIDs: []int64{10, 20}},   // main account cannot touch subsite groups
			{AccountID: 200, SubsiteID: &sub42, GroupIDs: []int64{1, 20}}, // sub42 cannot touch main or sub99
		},
		"cross_tenant_probe",
		nil,
	)
	require.Empty(t, accountRepo.applies)

	// Same-tenant sub42 account reorders strictly sub42 accounts inside group 10, never touching sub99.
	ReconcileAutoPriorityGroupsForRateChangedAccounts(
		context.Background(),
		accountRepo,
		groupRepo,
		[]autoPriorityRateChangeTarget{
			{AccountID: 201, SubsiteID: &sub42, GroupIDs: []int64{10}},
		},
		"same_tenant_sub42",
		nil,
	)
	require.Len(t, accountRepo.applies, 1)
	require.Equal(t, int64(10), accountRepo.applies[0].groupID)
	require.NotNil(t, accountRepo.applies[0].subsiteID)
	require.Equal(t, sub42, *accountRepo.applies[0].subsiteID)
	require.Equal(t, []AccountPriorityUpdate{
		{AccountID: 201, NewPriority: 1},
		{AccountID: 200, NewPriority: 2},
	}, accountRepo.applies[0].updates)
}

func TestReconcileAutoPriorityGroupsForRateChangedAccounts_StripsAccountOwnerScope(t *testing.T) {
	groupRepo := &autoPrioritySyncGroupRepo{
		groups: map[int64]*Group{
			1: {ID: 1, Name: "Main OptIn", Platform: PlatformOpenAI, Status: StatusActive, AutoPriorityByRateEnabled: true},
		},
	}
	accountRepo := &autoPrioritySyncAccountRepo{
		accounts: map[int64]*Account{
			101: {ID: 101, Name: "a", Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(2.0), GroupIDs: []int64{1}},
			102: {ID: 102, Name: "b", Priority: 2, RateMultiplier: autoPriorityFloat64Ptr(0.5), GroupIDs: []int64{1}},
		},
	}

	scopedCtx := WithAccountOwnerScope(context.Background(), 77, 1)
	ReconcileAutoPriorityGroupsForRateChangedAccounts(
		scopedCtx,
		accountRepo,
		groupRepo,
		[]autoPriorityRateChangeTarget{autoPriorityTargetFromAccount(accountRepo.accounts[102])},
		"scoped_admin_update",
		nil,
	)
	require.False(t, accountRepo.listAllCtxWasScope, "internal group priority reconciliation must clear request-scoped owner filters")
	require.Len(t, accountRepo.applies, 1)
}

func TestAdminAccountRateUpdateAndBulkUpdateTriggersAutoPriority(t *testing.T) {
	groupRepo := &autoPrioritySyncGroupRepo{
		groups: map[int64]*Group{
			1: {ID: 1, Name: "Main OptIn", Platform: PlatformOpenAI, Status: StatusActive, AutoPriorityByRateEnabled: true},
			2: {ID: 2, Name: "Main OptOut", Platform: PlatformOpenAI, Status: StatusActive, AutoPriorityByRateEnabled: false},
		},
	}
	accountRepo := &autoPrioritySyncAccountRepo{
		accounts: map[int64]*Account{
			101: {ID: 101, Name: "acc-1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(0.5), GroupIDs: []int64{1, 2}},
			102: {ID: 102, Name: "acc-2", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Priority: 2, RateMultiplier: autoPriorityFloat64Ptr(1.0), GroupIDs: []int64{1, 2}},
		},
	}
	svc := &adminServiceImpl{groupRepo: groupRepo, accountRepo: accountRepo}

	// Unchanged rate -> no reorder.
	sameRate := 0.5
	_, err := svc.UpdateAccount(context.Background(), 101, &UpdateAccountInput{RateMultiplier: &sameRate})
	require.NoError(t, err)
	require.Empty(t, accountRepo.applies)

	// Raising acc-1 from 0.5 to 2.0 -> acc-2 (1.0) becomes #1, acc-1 (2.0) becomes #2 in group 1 only.
	higherRate := 2.0
	updated, err := svc.UpdateAccount(context.Background(), 101, &UpdateAccountInput{RateMultiplier: &higherRate})
	require.NoError(t, err)
	require.Len(t, accountRepo.applies, 1)
	require.Equal(t, int64(1), accountRepo.applies[0].groupID)
	require.Equal(t, []AccountPriorityUpdate{
		{AccountID: 102, NewPriority: 1},
		{AccountID: 101, NewPriority: 2},
	}, accountRepo.applies[0].updates)
	// Global accounts.priority must NOT be clobbered; only group 1's account_groups.priority updates.
	require.Equal(t, 1, updated.Priority)
	require.Equal(t, []AccountGroup{{AccountID: 101, GroupID: 1, Priority: 2}}, updated.AccountGroups)

	// BulkUpdateAccounts changing rate for multiple accounts in group 1 -> deduped to ONE apply call.
	accountRepo.applies = nil
	accountRepo.accounts[103] = &Account{
		ID: 103, Name: "acc-3", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive,
		Priority: 3, RateMultiplier: autoPriorityFloat64Ptr(0.4), GroupIDs: []int64{1},
	}
	bulkRate := 1.5
	_, err = svc.BulkUpdateAccounts(context.Background(), &BulkUpdateAccountsInput{
		AccountIDs:     []int64{101, 102},
		RateMultiplier: &bulkRate,
	})
	require.NoError(t, err)
	require.Len(t, accountRepo.applies, 1)
	require.Equal(t, int64(1), accountRepo.applies[0].groupID)
	require.Equal(t, []AccountPriorityUpdate{
		{AccountID: 103, NewPriority: 1},
		{AccountID: 102, NewPriority: 2},
		{AccountID: 101, NewPriority: 3},
	}, accountRepo.applies[0].updates)
}

func TestSubsiteSelfOperatedAccountRateUpdateAndBatchUpdateTriggersAutoPriority(t *testing.T) {
	sub42 := int64(42)
	subsite := &Subsite{ID: sub42}
	groupRepo := &autoPrioritySyncGroupRepo{
		groups: map[int64]*Group{
			10: {ID: 10, Name: "Sub42 OptIn", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &sub42, AutoPriorityByRateEnabled: true},
		},
	}
	accountRepo := &autoPrioritySyncAccountRepo{
		accounts: map[int64]*Account{
			201: {ID: 201, Name: "s1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, SubsiteID: &sub42, Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(0.5), GroupIDs: []int64{10}},
			202: {ID: 202, Name: "s2", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, SubsiteID: &sub42, Priority: 2, RateMultiplier: autoPriorityFloat64Ptr(1.0), GroupIDs: []int64{10}},
			203: {ID: 203, Name: "s3", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, SubsiteID: &sub42, Priority: 3, RateMultiplier: autoPriorityFloat64Ptr(0.8), GroupIDs: []int64{10}},
		},
	}
	consoleSvc := &SubsiteConsoleService{accountRepo: accountRepo, groupRepo: groupRepo}

	// Single update: unchanged rate does not trigger.
	sameRate := 0.5
	_, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, 201, SubsiteSelfOperatedAccountUpdateInput{
		RateMultiplier: &sameRate,
	})
	require.NoError(t, err)
	require.Empty(t, accountRepo.applies)

	// Single update: raising 201 to 2.0 reorders group 10 strictly under subsite 42.
	newRate := 2.0
	updated, err := consoleSvc.UpdateOwnerSelfOperatedAccount(context.Background(), subsite, 201, SubsiteSelfOperatedAccountUpdateInput{
		RateMultiplier: &newRate,
	})
	require.NoError(t, err)
	require.Len(t, accountRepo.applies, 1)
	require.Equal(t, int64(10), accountRepo.applies[0].groupID)
	require.NotNil(t, accountRepo.applies[0].subsiteID)
	require.Equal(t, sub42, *accountRepo.applies[0].subsiteID)
	// Global accounts.priority stays 1; only group 10's per-group priority becomes 3.
	require.Equal(t, 1, updated.Priority)
	require.Equal(t, []AccountGroup{{AccountID: 201, GroupID: 10, Priority: 3}}, updated.AccountGroups)

	// Batch update: updating 201 and 202 together deduplicates to ONE apply call for group 10.
	accountRepo.applies = nil
	batchRate := 0.3
	res, err := consoleSvc.BatchUpdateOwnerSelfOperatedAccounts(context.Background(), subsite, []int64{201, 202}, SubsiteSelfOperatedAccountBatchUpdateFields{
		RateMultiplier: &batchRate,
	})
	require.NoError(t, err)
	require.Equal(t, 2, res.SuccessCount)
	require.Len(t, accountRepo.applies, 1)
	require.Equal(t, int64(10), accountRepo.applies[0].groupID)
	require.Equal(t, sub42, *accountRepo.applies[0].subsiteID)
}

func TestUpstreamBillingProbeRateSyncTriggersAutoPriority(t *testing.T) {
	sub42 := int64(42)
	groupRepo := &autoPrioritySyncGroupRepo{
		groups: map[int64]*Group{
			1:  {ID: 1, Name: "Main OptIn", Platform: PlatformOpenAI, Status: StatusActive, AutoPriorityByRateEnabled: true},
			2:  {ID: 2, Name: "Main OptOut", Platform: PlatformOpenAI, Status: StatusActive, AutoPriorityByRateEnabled: false},
			10: {ID: 10, Name: "Sub42 OptIn", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &sub42, AutoPriorityByRateEnabled: true},
		},
	}
	accountRepo := &autoPrioritySyncAccountRepo{
		accounts: map[int64]*Account{
			101: {
				ID: 101, Name: "probe-1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive,
				Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(0.5), GroupIDs: []int64{1, 2},
				Credentials: map[string]any{"api_key": "test-probe-token-101", "base_url": "https://relay-a.example.com/v1"},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey:    true,
					UpstreamBillingRateSyncEnabledExtraKey: true,
				},
			},
			102: {
				ID: 102, Name: "probe-2", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive,
				Priority: 2, RateMultiplier: autoPriorityFloat64Ptr(1.0), GroupIDs: []int64{1, 2},
				Credentials: map[string]any{"api_key": "test-probe-token-102", "base_url": "https://relay-b.example.com/v1"},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey:    true,
					UpstreamBillingRateSyncEnabledExtraKey: true,
				},
			},
			201: {
				ID: 201, Name: "sub-probe-1", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive,
				SubsiteID: &sub42, Priority: 1, RateMultiplier: autoPriorityFloat64Ptr(0.5), GroupIDs: []int64{10},
				Credentials: map[string]any{"api_key": "test-probe-token-201", "base_url": "https://relay-sub1.example.com/v1"},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey:    true,
					UpstreamBillingRateSyncEnabledExtraKey: true,
				},
			},
			202: {
				ID: 202, Name: "sub-probe-2", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive,
				SubsiteID: &sub42, Priority: 2, RateMultiplier: autoPriorityFloat64Ptr(1.0), GroupIDs: []int64{10},
				Credentials: map[string]any{"api_key": "test-probe-token-202", "base_url": "https://relay-sub2.example.com/v1"},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey:    true,
					UpstreamBillingRateSyncEnabledExtraKey: true,
				},
			},
		},
	}

	httpStub := &dynamicRateProbeHTTPStub{
		rateByID: map[int64]float64{
			101: 0.5, // unchanged first
			102: 1.0,
			201: 1.5, // raises above 202 (1.0)
			202: 1.0,
		},
	}
	settingRepo := &upstreamBillingProbeSettingRepo{
		values: map[string]string{
			SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":15,"balance_interval_minutes":15}`,
		},
	}
	probeSvc := newUpstreamBillingProbeTestService(accountRepo, httpStub, settingRepo)
	probeSvc.SetGroupRepository(groupRepo)
	probeSvc.now = func() time.Time { return time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC) }

	// 1. Single probe with UNCHANGED rate -> no priority rewrite.
	_, err := probeSvc.ProbeAccount(context.Background(), 101)
	require.NoError(t, err)
	require.Empty(t, accountRepo.applies)

	// 2. Single probe with CHANGED rate (101 rises from 0.5 -> 1.5 -> wait: keep within normal sync band 0.8 -> 1.5; start 101 at 0.8, 102 at 1.0)
	// First raise 101 from 0.5 -> 1.0? Start 101 at 0.8 -> 1.5 so it exceeds 102 (1.0) without tripping the >3x anomaly guard.
	httpStub.rateByID[101] = 0.8
	_, err = probeSvc.ProbeAccount(context.Background(), 101)
	require.NoError(t, err)
	require.Empty(t, accountRepo.applies, "still cheaper than 102 (0.8 < 1.0), priority order unchanged -> strict no-op")

	httpStub.rateByID[101] = 1.5
	_, err = probeSvc.ProbeAccount(context.Background(), 101)
	require.NoError(t, err)
	require.Len(t, accountRepo.applies, 1)
	require.Equal(t, int64(1), accountRepo.applies[0].groupID)
	require.Equal(t, []AccountPriorityUpdate{
		{AccountID: 102, NewPriority: 1},
		{AccountID: 101, NewPriority: 2},
	}, accountRepo.applies[0].updates)

	// 3. Batch ProbeAccounts where BOTH 101 and 102 change rate in the same group (within normal sync band) -> deduplicated to ONE apply call!
	accountRepo.applies = nil
	httpStub.rateByID[101] = 0.8 // 1.5 -> 0.8 (cheaper than 102)
	httpStub.rateByID[102] = 1.5 // 1.0 -> 1.5
	results := probeSvc.ProbeAccounts(context.Background(), []int64{101, 102})
	require.Len(t, results, 2)
	require.Empty(t, results[0].Error)
	require.Empty(t, results[1].Error)
	require.Len(t, accountRepo.applies, 1)
	require.Equal(t, int64(1), accountRepo.applies[0].groupID)
	require.Equal(t, []AccountPriorityUpdate{
		{AccountID: 101, NewPriority: 1},
		{AccountID: 102, NewPriority: 2},
	}, accountRepo.applies[0].updates)

	// 4. Scheduled RunDue where both 101 and 102 are due and change rate (within normal sync band) -> deduplicated to ONE apply call!
	accountRepo.applies = nil
	httpStub.rateByID[101] = 1.5 // 0.8 -> 1.5
	httpStub.rateByID[102] = 0.8 // 1.5 -> 0.8
	httpStub.rateByID[201] = 1.0 // 0.5 -> 1.0
	httpStub.rateByID[202] = 0.5 // 1.0 -> 0.5
	probeSvc.now = func() time.Time { return time.Date(2026, 12, 17, 2, 0, 0, 0, time.UTC) }
	require.NoError(t, probeSvc.RunDue(context.Background()))
	// Group 1 (accounts 101, 102) and Group 10 (account 201 -> 1.5 vs 202 -> 1.0) each applied ONCE!
	groupApplyCount := map[int64]int{}
	for _, a := range accountRepo.applies {
		groupApplyCount[a.groupID]++
		if a.groupID == 10 {
			require.NotNil(t, a.subsiteID)
			require.Equal(t, sub42, *a.subsiteID)
		}
		if a.groupID == 1 {
			require.Nil(t, a.subsiteID)
		}
	}
	require.Equal(t, 1, groupApplyCount[1], "group 1 must be reordered strictly once in a scheduled batch")
	require.Equal(t, 1, groupApplyCount[10], "subsite group 10 must be reordered strictly once with subsite isolation")
	require.Equal(t, 0, groupApplyCount[2], "opt-out group 2 must never be reordered")
}

func TestGroupAutoPriorityToggleCRUDAndDuplicate(t *testing.T) {
	groupRepo := &autoPrioritySyncGroupRepo{groups: make(map[int64]*Group)}
	accountRepo := &autoPrioritySyncAccountRepo{accounts: make(map[int64]*Account)}
	adminSvc := &adminServiceImpl{groupRepo: groupRepo, accountRepo: accountRepo}

	// Default false on create.
	createdDefault, err := adminSvc.CreateGroup(context.Background(), &CreateGroupInput{
		Name: "Default Off", Platform: PlatformOpenAI, RateMultiplier: 1.0,
	})
	require.NoError(t, err)
	require.False(t, createdDefault.AutoPriorityByRateEnabled)

	// Explicit true on create.
	createdOn, err := adminSvc.CreateGroup(context.Background(), &CreateGroupInput{
		Name: "Auto On", Platform: PlatformAnthropic, RateMultiplier: 1.0, AutoPriorityByRateEnabled: true,
	})
	require.NoError(t, err)
	require.True(t, createdOn.AutoPriorityByRateEnabled)

	// Preview reflects AutoPriorityByRateEnabled.
	preview, err := adminSvc.PreviewGroupAutoPriorityByRate(context.Background(), createdOn.ID)
	require.NoError(t, err)
	require.True(t, preview.AutoPriorityByRateEnabled)

	// Composite forces false on create and update.
	createdComposite, err := adminSvc.CreateGroup(context.Background(), &CreateGroupInput{
		Name: "Comp", Platform: PlatformComposite, RateMultiplier: 1.0, AutoPriorityByRateEnabled: true,
	})
	require.NoError(t, err)
	require.False(t, createdComposite.AutoPriorityByRateEnabled)

	enableTrue := true
	updatedComposite, err := adminSvc.UpdateGroup(context.Background(), createdComposite.ID, &UpdateGroupInput{
		AutoPriorityByRateEnabled: &enableTrue,
	})
	require.NoError(t, err)
	require.False(t, updatedComposite.AutoPriorityByRateEnabled)

	// Toggle on non-composite group via UpdateGroup.
	updatedDefault, err := adminSvc.UpdateGroup(context.Background(), createdDefault.ID, &UpdateGroupInput{
		AutoPriorityByRateEnabled: &enableTrue,
	})
	require.NoError(t, err)
	require.True(t, updatedDefault.AutoPriorityByRateEnabled)

	// Duplicate preserves flag for concrete platforms and forces false for composite.
	dupConcrete := cloneGroupForDuplicate(createdOn, "op-1")
	require.True(t, dupConcrete.AutoPriorityByRateEnabled)
	dupComposite := cloneGroupForDuplicate(&Group{Name: "C", Platform: PlatformComposite, AutoPriorityByRateEnabled: true}, "op-2")
	require.False(t, dupComposite.AutoPriorityByRateEnabled)

	// Subsite self-operated create + update + preview.
	subsite := &Subsite{ID: 42}
	consoleSvc := &SubsiteConsoleService{groupRepo: groupRepo, accountRepo: accountRepo}
	subCreated, err := consoleSvc.CreateOwnerSelfOperatedGroup(context.Background(), subsite, SubsiteSelfOperatedGroupCreateInput{
		Name: "Sub Auto", Platform: PlatformOpenAI, RateMultiplier: 1.0, AutoPriorityByRateEnabled: true,
	})
	require.NoError(t, err)
	require.True(t, subCreated.AutoPriorityByRateEnabled)

	subPreview, err := consoleSvc.PreviewOwnerSelfOperatedGroupAutoPriorityByRate(context.Background(), subsite, subCreated.ID)
	require.NoError(t, err)
	require.True(t, subPreview.AutoPriorityByRateEnabled)

	disableFalse := false
	subUpdated, err := consoleSvc.UpdateOwnerSelfOperatedGroup(context.Background(), subsite, subCreated.ID, SubsiteSelfOperatedGroupUpdateInput{
		AutoPriorityByRateEnabled: &disableFalse,
	})
	require.NoError(t, err)
	require.False(t, subUpdated.AutoPriorityByRateEnabled)
}

func TestAdminGroupAutoPriorityToggleRejectsRestrictedOwnerScope(t *testing.T) {
	groupRepo := &autoPrioritySyncGroupRepo{
		groups: map[int64]*Group{
			1: {ID: 1, Name: "Off Group", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, AutoPriorityByRateEnabled: false},
			2: {ID: 2, Name: "On Group", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0, AutoPriorityByRateEnabled: true},
		},
	}
	accountRepo := &autoPrioritySyncAccountRepo{accounts: make(map[int64]*Account)}
	adminSvc := &adminServiceImpl{groupRepo: groupRepo, accountRepo: accountRepo}

	restrictedCtx := WithAccountOwnerScope(context.Background(), 77, 1)
	fullPoolCtx := WithAccountOwnerScope(context.Background(), 1, 1)
	enableTrue := true
	disableFalse := false

	// Restricted admin cannot create a group with auto_priority_by_rate_enabled=true.
	_, err := adminSvc.CreateGroup(restrictedCtx, &CreateGroupInput{
		Name: "Restricted Auto", Platform: PlatformOpenAI, RateMultiplier: 1.0, AutoPriorityByRateEnabled: true,
	})
	require.ErrorIs(t, err, ErrAccountOwnerScopeDenied)

	// Restricted admin CAN still create a group with default false.
	createdOff, err := adminSvc.CreateGroup(restrictedCtx, &CreateGroupInput{
		Name: "Restricted Default", Platform: PlatformOpenAI, RateMultiplier: 1.0, AutoPriorityByRateEnabled: false,
	})
	require.NoError(t, err)
	require.False(t, createdOff.AutoPriorityByRateEnabled)

	// Restricted admin cannot enable (false -> true) or disable (true -> false) on UpdateGroup.
	_, err = adminSvc.UpdateGroup(restrictedCtx, 1, &UpdateGroupInput{AutoPriorityByRateEnabled: &enableTrue})
	require.ErrorIs(t, err, ErrAccountOwnerScopeDenied)
	_, err = adminSvc.UpdateGroup(restrictedCtx, 2, &UpdateGroupInput{AutoPriorityByRateEnabled: &disableFalse})
	require.ErrorIs(t, err, ErrAccountOwnerScopeDenied)

	// Restricted admin CAN still rename a group while echoing the unchanged toggle value.
	renamed, err := adminSvc.UpdateGroup(restrictedCtx, 2, &UpdateGroupInput{
		Name:                      "On Group Renamed",
		AutoPriorityByRateEnabled: &enableTrue,
	})
	require.NoError(t, err)
	require.Equal(t, "On Group Renamed", renamed.Name)
	require.True(t, renamed.AutoPriorityByRateEnabled)

	// Full-pool owner CAN enable/disable on CreateGroup and UpdateGroup.
	ownerCreated, err := adminSvc.CreateGroup(fullPoolCtx, &CreateGroupInput{
		Name: "Owner Auto", Platform: PlatformOpenAI, RateMultiplier: 1.0, AutoPriorityByRateEnabled: true,
	})
	require.NoError(t, err)
	require.True(t, ownerCreated.AutoPriorityByRateEnabled)

	ownerUpdated, err := adminSvc.UpdateGroup(fullPoolCtx, 1, &UpdateGroupInput{AutoPriorityByRateEnabled: &enableTrue})
	require.NoError(t, err)
	require.True(t, ownerUpdated.AutoPriorityByRateEnabled)
}
