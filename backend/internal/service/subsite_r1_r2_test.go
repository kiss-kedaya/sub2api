//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type r1r2SubsiteRepo struct {
	SubsiteRepository
	mu           sync.Mutex
	subsites     map[int64]*Subsite
	userSubsite  map[int64]*int64
	subUsers     map[int64][]SubsiteUserSummary
	wallets      map[int64]*SubsiteWallet
	userRates    map[int64]map[int64]SubsiteUserInviteRate
	listRatesErr error
	auditLogs    []SubsiteAuditLog
	dailyUsers   map[int64]int
}

func newR1R2SubsiteRepo() *r1r2SubsiteRepo {
	return &r1r2SubsiteRepo{
		subsites:    make(map[int64]*Subsite),
		userSubsite: make(map[int64]*int64),
		subUsers:    make(map[int64][]SubsiteUserSummary),
		wallets:     make(map[int64]*SubsiteWallet),
		userRates:   make(map[int64]map[int64]SubsiteUserInviteRate),
		dailyUsers:  make(map[int64]int),
	}
}

func (r *r1r2SubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *r1r2SubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerID int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *r1r2SubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sid, ok := r.userSubsite[userID]; ok && sid != nil {
		v := *sid
		return &v, nil
	}
	return nil, nil
}

func (r *r1r2SubsiteRepo) BindUserSubsiteIfEmpty(_ context.Context, userID, subsiteID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.userSubsite[userID]; ok && cur != nil {
		return false, nil
	}
	v := subsiteID
	r.userSubsite[userID] = &v
	return true, nil
}

func (r *r1r2SubsiteRepo) IncrementDailyNewUsers(_ context.Context, subsiteID int64, _ time.Time, delta int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dailyUsers[subsiteID] += int(delta)
	return nil
}

func (r *r1r2SubsiteRepo) ListEnabledGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *r1r2SubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *r1r2SubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *r1r2SubsiteRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *r1r2SubsiteRepo) EnsureWallet(_ context.Context, subsiteID int64) (*SubsiteWallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.wallets[subsiteID]; ok {
		cp := *w
		return &cp, nil
	}
	w := &SubsiteWallet{SubsiteID: subsiteID}
	r.wallets[subsiteID] = w
	cp := *w
	return &cp, nil
}

func (r *r1r2SubsiteRepo) UpdateSubsiteInviteRebateConfig(_ context.Context, subsiteID int64, input SubsiteInviteRebateConfigUpdateInput) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if input.InviteRebateRatePercent != nil && *input.InviteRebateRatePercent < 0 {
		return nil, ErrSubsiteInviteRateInvalid
	}
	s, ok := r.subsites[subsiteID]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	if input.InviteRebateEnabled != nil {
		v := *input.InviteRebateEnabled
		s.InviteRebateEnabled = &v
	}
	if input.ClearInviteRatePercent {
		s.InviteRebateRatePercent = nil
	} else if input.InviteRebateRatePercent != nil {
		v := *input.InviteRebateRatePercent
		s.InviteRebateRatePercent = &v
	}
	cp := *s
	return &cp, nil
}

func (r *r1r2SubsiteRepo) UpsertSubsiteUserInviteRate(_ context.Context, rate *SubsiteUserInviteRate) (*SubsiteUserInviteRate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rate == nil || rate.RatePercent < 0 {
		return nil, ErrSubsiteInviteRateInvalid
	}
	if r.userRates[rate.SubsiteID] == nil {
		r.userRates[rate.SubsiteID] = make(map[int64]SubsiteUserInviteRate)
	}
	cp := *rate
	cp.CreatedAt = time.Now().UTC()
	cp.UpdatedAt = cp.CreatedAt
	r.userRates[rate.SubsiteID][rate.UserID] = cp
	return &cp, nil
}

func (r *r1r2SubsiteRepo) GetSubsiteUserInviteRate(_ context.Context, subsiteID, userID int64) (*SubsiteUserInviteRate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m, ok := r.userRates[subsiteID]; ok {
		if rate, exists := m[userID]; exists {
			cp := rate
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *r1r2SubsiteRepo) ListSubsiteUserInviteRates(_ context.Context, subsiteID int64, params pagination.PaginationParams) ([]SubsiteUserInviteRate, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listRatesErr != nil {
		return nil, nil, r.listRatesErr
	}
	m := r.userRates[subsiteID]
	out := make([]SubsiteUserInviteRate, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	total := int64(len(out))
	return out, &pagination.PaginationResult{Total: total, Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *r1r2SubsiteRepo) DeleteSubsiteUserInviteRate(_ context.Context, subsiteID, userID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m, ok := r.userRates[subsiteID]; ok {
		delete(m, userID)
	}
	return nil
}

func (r *r1r2SubsiteRepo) ListSubsiteUsers(_ context.Context, subsiteID int64, filter SubsiteUserFilter) ([]SubsiteUserSummary, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := append([]SubsiteUserSummary(nil), r.subUsers[subsiteID]...)
	total := int64(len(items))
	return items, &pagination.PaginationResult{Total: total, Page: filter.Page, PageSize: filter.Limit()}, nil
}

func (r *r1r2SubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.subUsers[subsiteID] {
		if u.ID == userID {
			cp := u
			return &cp, nil
		}
	}
	return nil, ErrSubsiteUserNotMember
}

func (r *r1r2SubsiteRepo) CreateAuditLog(_ context.Context, entry *SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditLogs = append(r.auditLogs, *entry)
	return nil
}

type r1r2AffiliateRepo struct {
	AffiliateRepository
	mu         sync.Mutex
	summaries  map[int64]*AffiliateSummary
	byCode     map[string]int64
	splitCalls []AffiliateSubsiteSplitAccrualInput
	splitRes   AffiliateSubsiteSplitAccrualResult
	revDetail  AffiliateRebateReversalDetail
}

func newR1R2AffiliateRepo() *r1r2AffiliateRepo {
	return &r1r2AffiliateRepo{
		summaries: make(map[int64]*AffiliateSummary),
		byCode:    make(map[string]int64),
	}
}

func (r *r1r2AffiliateRepo) EnsureUserAffiliate(_ context.Context, userID int64) (*AffiliateSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.summaries[userID]; ok {
		cp := *s
		return &cp, nil
	}
	code := "CODE" + strings.Repeat("0", 4) + string(rune('A'+userID%26))
	s := &AffiliateSummary{UserID: userID, AffCode: code, CreatedAt: time.Now()}
	r.summaries[userID] = s
	r.byCode[code] = userID
	cp := *s
	return &cp, nil
}

func (r *r1r2AffiliateRepo) GetAffiliateByCode(_ context.Context, code string) (*AffiliateSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if uid, ok := r.byCode[code]; ok {
		cp := *r.summaries[uid]
		return &cp, nil
	}
	return nil, ErrAffiliateProfileNotFound
}

func (r *r1r2AffiliateRepo) BindInviter(_ context.Context, userID, inviterID int64, _ string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.summaries[userID]
	if s == nil {
		s = &AffiliateSummary{UserID: userID}
		r.summaries[userID] = s
	}
	if s.InviterID != nil {
		return false, nil
	}
	v := inviterID
	s.InviterID = &v
	return true, nil
}

func (r *r1r2AffiliateRepo) AccrueSubsiteSplitQuotaWithCap(_ context.Context, input AffiliateSubsiteSplitAccrualInput) (AffiliateSubsiteSplitAccrualResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.splitCalls = append(r.splitCalls, input)
	if r.splitRes.TotalAccrued > 0 || r.splitRes.OwnerInsufficientFunds {
		return r.splitRes, nil
	}
	tot, _ := input.PlatformAmount.Add(input.OwnerExcessAmount).Float64()
	plat, _ := input.PlatformAmount.Float64()
	exc, _ := input.OwnerExcessAmount.Float64()
	return AffiliateSubsiteSplitAccrualResult{
		TotalAccrued:      tot,
		PlatformAmount:    plat,
		OwnerExcessAmount: exc,
	}, nil
}

func (r *r1r2AffiliateRepo) ReverseQuotaForOrderDetailed(_ context.Context, _ int64, _ float64) (AffiliateRebateReversalDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.revDetail, nil
}

func (r *r1r2AffiliateRepo) ThawFrozenQuota(_ context.Context, _ int64) (float64, error) {
	return 0, nil
}

func (r *r1r2AffiliateRepo) ListInvitees(_ context.Context, _ int64, _ int) ([]AffiliateInvitee, error) {
	return []AffiliateInvitee{}, nil
}

func (r *r1r2AffiliateRepo) ListUserAffiliateCodes(_ context.Context, _ int64) ([]UserAffiliateCode, error) {
	return []UserAffiliateCode{}, nil
}

func (r *r1r2AffiliateRepo) CountUserAffiliateCodes(_ context.Context, _ int64) (int, error) {
	return 0, nil
}

func (r *r1r2AffiliateRepo) ListAffiliateCodeStats(_ context.Context, _ int64) (map[string]AffiliateCodeStat, error) {
	return map[string]AffiliateCodeStat{}, nil
}

func (r *r1r2AffiliateRepo) CreateUserAffiliateCode(_ context.Context, userID int64, code string, isCustom, byAdmin bool) (*UserAffiliateCode, error) {
	return &UserAffiliateCode{ID: 1, UserID: userID, Code: code, IsCustom: isCustom, CreatedByAdmin: byAdmin}, nil
}

type r1r2UserRepo struct {
	UserRepository
	users    map[int64]*User
	getByErr error
}

func (r *r1r2UserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if r.getByErr != nil {
		return nil, r.getByErr
	}
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

type r1r2SettingRepo struct {
	SettingRepository
	vals map[string]string
}

func (r *r1r2SettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.vals[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

type r1r2AccountRepo struct {
	AccountRepository
	mu                  sync.Mutex
	accounts            map[int64]*Account
	bound               map[int64][]int64
	nextID              int64
	lastListParams      pagination.PaginationParams
	lastListFilter      SubsiteAccountListFilter
	lastListUpstreamCtx string
}

func newR1R2AccountRepo() *r1r2AccountRepo {
	return &r1r2AccountRepo{
		accounts: make(map[int64]*Account),
		bound:    make(map[int64][]int64),
		nextID:   100,
	}
}

func (r *r1r2AccountRepo) Create(_ context.Context, acc *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	acc.ID = r.nextID
	cp := *acc
	r.accounts[acc.ID] = &cp
	return nil
}

func (r *r1r2AccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}

func (r *r1r2AccountRepo) Update(_ context.Context, acc *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.accounts[acc.ID]; !ok {
		return ErrAccountNotFound
	}
	cp := *acc
	r.accounts[acc.ID] = &cp
	return nil
}

func (r *r1r2AccountRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.accounts, id)
	return nil
}

func (r *r1r2AccountRepo) BindGroups(_ context.Context, accountID int64, groupIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bound[accountID] = append([]int64(nil), groupIDs...)
	if a, ok := r.accounts[accountID]; ok {
		a.GroupIDs = append([]int64(nil), groupIDs...)
	}
	return nil
}

func (r *r1r2AccountRepo) ListBySubsiteID(ctx context.Context, subsiteID int64, params pagination.PaginationParams, platform, accountType, status, search string) ([]Account, *pagination.PaginationResult, error) {
	return r.ListBySubsiteIDWithFilters(ctx, subsiteID, params, SubsiteAccountListFilter{
		Platform:     platform,
		AccountType:  accountType,
		Status:       status,
		Search:       search,
		UpstreamHost: AccountListUpstreamHostFromContext(ctx),
	})
}

func (r *r1r2AccountRepo) ListBySubsiteIDWithFilters(ctx context.Context, subsiteID int64, params pagination.PaginationParams, filter SubsiteAccountListFilter) ([]Account, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastListParams = params
	r.lastListFilter = filter
	r.lastListUpstreamCtx = AccountListUpstreamHostFromContext(ctx)
	out := make([]Account, 0)
	for _, a := range r.accounts {
		if a.SubsiteID == nil || *a.SubsiteID != subsiteID {
			continue
		}
		if filter.GroupID == AccountListGroupUngrouped {
			if len(a.GroupIDs) > 0 {
				continue
			}
		} else if filter.GroupID > 0 {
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
		out = append(out, *a)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *r1r2AccountRepo) ListAllSelfOperated(_ context.Context, subsiteID *int64, params pagination.PaginationParams, _, _, _, _ string) ([]Account, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Account, 0)
	for _, a := range r.accounts {
		if a.SubsiteID != nil && (subsiteID == nil || *a.SubsiteID == *subsiteID) {
			out = append(out, *a)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *r1r2AccountRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok && a.SubsiteID != nil && *a.SubsiteID == subsiteID {
		cp := *a
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}

func (r *r1r2AccountRepo) FindByExtraField(_ context.Context, key string, value any) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Account, 0)
	for _, a := range r.accounts {
		if a != nil && a.Extra != nil && a.Extra[key] == value {
			out = append(out, *a)
		}
	}
	return out, nil
}

type r1r2GroupRepo struct {
	GroupRepository
	mu         sync.Mutex
	groups     map[int64]*Group
	groupAccts map[int64][]int64
	nextID     int64
}

func newR1R2GroupRepo() *r1r2GroupRepo {
	return &r1r2GroupRepo{
		groups:     make(map[int64]*Group),
		groupAccts: make(map[int64][]int64),
		nextID:     200,
	}
}

func (r *r1r2GroupRepo) Create(_ context.Context, g *Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.groups {
		if existing.Name == g.Name {
			return ErrGroupExists
		}
		if g.DuplicateOperationID != "" && existing.DuplicateOperationID == g.DuplicateOperationID {
			return ErrGroupExists
		}
	}
	r.nextID++
	g.ID = r.nextID
	cp := *g
	r.groups[g.ID] = &cp
	return nil
}

func (r *r1r2GroupRepo) FindByDuplicateOperationID(_ context.Context, operationID string) (*Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if operationID == "" {
		return nil, nil
	}
	for _, g := range r.groups {
		if g.DuplicateOperationID == operationID {
			cp := *g
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *r1r2GroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g, ok := r.groups[id]; ok {
		cp := *g
		return &cp, nil
	}
	return nil, ErrGroupNotFound
}

func (r *r1r2GroupRepo) GetByIDLite(ctx context.Context, id int64) (*Group, error) {
	return r.GetByID(ctx, id)
}

func (r *r1r2GroupRepo) Update(_ context.Context, g *Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.groups[g.ID]; !ok {
		return ErrGroupNotFound
	}
	cp := *g
	r.groups[g.ID] = &cp
	return nil
}

func (r *r1r2GroupRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.groups, id)
	return nil
}

func (r *r1r2GroupRepo) ListActive(_ context.Context) ([]Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Group, 0, len(r.groups))
	for _, g := range r.groups {
		if g.Status == StatusActive {
			out = append(out, *g)
		}
	}
	return out, nil
}

func (r *r1r2GroupRepo) ListActiveByPlatform(_ context.Context, platform string) ([]Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Group, 0)
	for _, g := range r.groups {
		if g.Status == StatusActive && g.Platform == platform {
			out = append(out, *g)
		}
	}
	return out, nil
}

func (r *r1r2GroupRepo) DeleteAccountGroupsByGroupID(_ context.Context, groupID int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	prev := int64(len(r.groupAccts[groupID]))
	r.groupAccts[groupID] = nil
	return prev, nil
}

func (r *r1r2GroupRepo) BindAccountsToGroup(_ context.Context, groupID int64, accountIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.groupAccts[groupID] = append([]int64(nil), accountIDs...)
	return nil
}

func (r *r1r2GroupRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Group, 0)
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID {
			out = append(out, *g)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *r1r2GroupRepo) ListAllSelfOperated(_ context.Context, subsiteID *int64, params pagination.PaginationParams, _, _, _ string) ([]Group, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Group, 0)
	for _, g := range r.groups {
		if g.SubsiteID != nil && (subsiteID == nil || *g.SubsiteID == *subsiteID) {
			out = append(out, *g)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *r1r2GroupRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g, ok := r.groups[id]; ok && g.SubsiteID != nil && *g.SubsiteID == subsiteID {
		cp := *g
		return &cp, nil
	}
	return nil, ErrGroupNotFound
}

func (r *r1r2GroupRepo) ListSelfOperatedActiveBySubsite(_ context.Context, subsiteID int64) ([]Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Group, 0)
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID && g.Status == StatusActive {
			out = append(out, *g)
		}
	}
	return out, nil
}

func r1r2PtrInt64(v int64) *int64 { return &v }
func r1r2PtrBool(v bool) *bool    { return &v }
func r1r2PtrF64(v float64) *float64 {
	return &v
}

func TestSubsiteR1_InviteBindingAntiAbuse_CyclesAndBoundaries(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[10] = &Subsite{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive, InviteRebateEnabled: r1r2PtrBool(true)}
	subRepo.subsites[20] = &Subsite{ID: 20, OwnerUserID: 2, Status: SubsiteStatusActive, InviteRebateEnabled: r1r2PtrBool(true)}
	subRepo.subsites[30] = &Subsite{ID: 30, OwnerUserID: 3, Status: SubsiteStatusActive, InviteRebateEnabled: r1r2PtrBool(false)}
	subRepo.userSubsite[101] = r1r2PtrInt64(10)
	subRepo.userSubsite[102] = r1r2PtrInt64(10)
	subRepo.userSubsite[201] = r1r2PtrInt64(20)
	subRepo.userSubsite[301] = nil // main site user

	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	affRepo := newR1R2AffiliateRepo()
	// Chain on subsite 10: 103 -> 104 -> 105
	affRepo.summaries[103] = &AffiliateSummary{UserID: 103, AffCode: "INV103", InviterID: r1r2PtrInt64(104)}
	affRepo.summaries[104] = &AffiliateSummary{UserID: 104, AffCode: "INV104", InviterID: r1r2PtrInt64(105)}
	affRepo.summaries[105] = &AffiliateSummary{UserID: 105, AffCode: "INV105"}
	affRepo.byCode["INV103"] = 103
	affRepo.byCode["INV104"] = 104
	affRepo.byCode["INV105"] = 105
	subRepo.userSubsite[103] = r1r2PtrInt64(10)
	subRepo.userSubsite[104] = r1r2PtrInt64(10)
	subRepo.userSubsite[105] = r1r2PtrInt64(10)

	affRepo.summaries[101] = &AffiliateSummary{UserID: 101, AffCode: "INV101"}
	affRepo.summaries[102] = &AffiliateSummary{UserID: 102, AffCode: "INV102"}
	affRepo.summaries[201] = &AffiliateSummary{UserID: 201, AffCode: "INV201"}
	affRepo.summaries[301] = &AffiliateSummary{UserID: 301, AffCode: "INV301"}
	affRepo.summaries[1] = &AffiliateSummary{UserID: 1, AffCode: "OWN001"}
	affRepo.byCode["INV101"] = 101
	affRepo.byCode["INV102"] = 102
	affRepo.byCode["INV201"] = 201
	affRepo.byCode["INV301"] = 301
	affRepo.byCode["OWN001"] = 1

	settingSvc := NewSettingService(&r1r2SettingRepo{vals: map[string]string{
		SettingKeyAffiliateEnabled: "true",
	}}, &config.Config{})
	affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
	affSvc.SetSubsiteService(subSvc)
	subSvc.SetAffiliateBinder(affSvc)

	// 1. Self-invite blocked
	require.ErrorIs(t, affSvc.BindInviterByCode(ctx, 101, "INV101"), ErrSubsiteAffiliateCycle)
	// 2. Multi-hop cycle (105 -> 103 -> 104 -> 105) blocked
	require.ErrorIs(t, affSvc.BindInviterByCode(ctx, 105, "INV103"), ErrSubsiteAffiliateCycle)
	// 3. Cross-subsite blocked (101 in subsite 10 cannot bind 201 in subsite 20)
	require.ErrorIs(t, affSvc.BindInviterByCode(ctx, 101, "INV201"), ErrSubsiteUserNotMember)
	// 4. Subsite user cannot bind unrelated main-site user 301
	require.ErrorIs(t, affSvc.BindInviterByCode(ctx, 101, "INV301"), ErrSubsiteUserNotMember)
	// 5. Main-site user 301 cannot bind subsite user 101
	require.ErrorIs(t, affSvc.BindInviterByCode(ctx, 301, "INV101"), ErrSubsiteUserNotMember)
	// 6. Same-subsite peer 102 -> 101 succeeds, and subsite owner 1 -> 102 succeeds
	require.NoError(t, affSvc.BindInviterByCode(ctx, 101, "INV102"))
	require.NoError(t, affSvc.BindInviterByCode(ctx, 102, "OWN001"))

	// 7. Mutual 2-hop cycle blocked: 102 already has inviter=1? Try 106 -> 107 then 107 -> 106
	subRepo.userSubsite[106] = r1r2PtrInt64(10)
	subRepo.userSubsite[107] = r1r2PtrInt64(10)
	affRepo.summaries[106] = &AffiliateSummary{UserID: 106, AffCode: "INV106"}
	affRepo.summaries[107] = &AffiliateSummary{UserID: 107, AffCode: "INV107"}
	affRepo.byCode["INV106"] = 106
	affRepo.byCode["INV107"] = 107
	require.NoError(t, affSvc.BindInviterByCode(ctx, 106, "INV107"))
	require.ErrorIs(t, affSvc.BindInviterByCode(ctx, 107, "INV106"), ErrSubsiteAffiliateCycle)

	// 8. AuthService subsite post-registration respects explicit code before owner fallback
	authSvc := &AuthService{
		subsiteService:   subSvc,
		affiliateService: affSvc,
	}
	subRepo.userSubsite[108] = r1r2PtrInt64(10)
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive})
	u108 := &User{ID: 108, SubsiteID: r1r2PtrInt64(10)}
	require.True(t, authSvc.bindSubsitePostRegistrationWithAutoBound(subCtx, u108, "INV101", nil))
	require.NotNil(t, affRepo.summaries[108].InviterID)
	require.Equal(t, int64(101), *affRepo.summaries[108].InviterID, "explicit subsite invite code must win over owner auto-bind")

	// 9. When subsite invite_rebate_enabled=false, explicit peer aff code is silently ignored and owner attribution applies
	subRepo.userSubsite[302] = r1r2PtrInt64(30)
	subRepo.userSubsite[303] = r1r2PtrInt64(30)
	affRepo.summaries[302] = &AffiliateSummary{UserID: 302, AffCode: "INV302"}
	affRepo.summaries[303] = &AffiliateSummary{UserID: 303, AffCode: "INV303"}
	affRepo.summaries[3] = &AffiliateSummary{UserID: 3, AffCode: "OWN003"}
	affRepo.byCode["INV302"] = 302
	affRepo.byCode["OWN003"] = 3
	require.NoError(t, affSvc.BindInviterByCode(ctx, 303, "INV302"))
	require.Nil(t, affRepo.summaries[303].InviterID, "disabled subsite must ignore explicit peer invite code")
	disabledSubCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 30, OwnerUserID: 3, Status: SubsiteStatusActive, InviteRebateEnabled: false})
	u303 := &User{ID: 303, SubsiteID: r1r2PtrInt64(30)}
	require.True(t, authSvc.bindSubsitePostRegistrationWithAutoBound(disabledSubCtx, u303, "INV302", nil))
	require.NotNil(t, affRepo.summaries[303].InviterID)
	require.Equal(t, int64(3), *affRepo.summaries[303].InviterID, "disabled subsite must fall back to owner attribution")
}

func TestSubsiteR1_EffectiveRebateRateDetailAndCodeCreationGate(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[10] = &Subsite{
		ID:                      10,
		OwnerUserID:             1,
		Status:                  SubsiteStatusActive,
		InviteRebateEnabled:     r1r2PtrBool(true),
		InviteRebateRatePercent: r1r2PtrF64(10),
	}
	subRepo.subsites[11] = &Subsite{
		ID:                  11,
		OwnerUserID:         2,
		Status:              SubsiteStatusActive,
		InviteRebateEnabled: r1r2PtrBool(true),
	}
	subRepo.userSubsite[101] = r1r2PtrInt64(10)
	subRepo.userSubsite[102] = r1r2PtrInt64(10)
	subRepo.userSubsite[111] = r1r2PtrInt64(11)
	subRepo.userRates[10] = map[int64]SubsiteUserInviteRate{
		101: {SubsiteID: 10, UserID: 101, RatePercent: 18},
	}

	settingRepo := &r1r2SettingRepo{vals: map[string]string{
		SettingKeyAffiliateEnabled:    "true",
		SettingKeyAffiliateRebateRate: "3",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	affRepo := newR1R2AffiliateRepo()
	affRepo.summaries[1] = &AffiliateSummary{UserID: 1, AffCode: "OWN001", AffRebateRatePercent: r1r2PtrF64(7)}
	affRepo.summaries[101] = &AffiliateSummary{UserID: 101, AffCode: "INV101", AffRebateRatePercent: r1r2PtrF64(50)}
	affRepo.summaries[102] = &AffiliateSummary{UserID: 102, AffCode: "INV102"}
	affRepo.summaries[111] = &AffiliateSummary{UserID: 111, AffCode: "INV111"}
	affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
	affSvc.SetSubsiteService(subSvc)
	subSvc.SetAffiliateBinder(affSvc)

	// Per-user subsite override (18%) wins over subsite unified (10%) and main-site exclusive (50%).
	d101, err := affSvc.GetAffiliateDetail(ctx, 101)
	require.NoError(t, err)
	require.InDelta(t, 18.0, d101.EffectiveRebateRatePercent, 1e-9)

	// Member without override gets subsite unified rate (10%).
	d102, err := affSvc.GetAffiliateDetail(ctx, 102)
	require.NoError(t, err)
	require.InDelta(t, 10.0, d102.EffectiveRebateRatePercent, 1e-9)

	// Subsite with nil unified rate falls back to global baseline (3%).
	d111, err := affSvc.GetAffiliateDetail(ctx, 111)
	require.NoError(t, err)
	require.InDelta(t, 3.0, d111.EffectiveRebateRatePercent, 1e-9)

	// Subsite owner on main site sees main-site rate (7%), on own subsite domain sees
	// effective subsite rate capped at global baseline (3%) since owner excess is not self-funded.
	dOwnerMain, err := affSvc.GetAffiliateDetail(ctx, 1)
	require.NoError(t, err)
	require.InDelta(t, 7.0, dOwnerMain.EffectiveRebateRatePercent, 1e-9)

	ownerSubCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive, InviteRebateEnabled: true})
	dOwnerSub, err := affSvc.GetAffiliateDetail(ownerSubCtx, 1)
	require.NoError(t, err)
	require.InDelta(t, 3.0, dOwnerSub.EffectiveRebateRatePercent, 1e-9)

	// Enabled subsite allows creating custom invite code.
	created, err := affSvc.CreateUserAffiliateCode(ctx, 102, "TEAM102", false)
	require.NoError(t, err)
	require.Equal(t, "TEAM102", created.Code)

	// Disabling subsite invite rebate drops downstream effective rate to 0% and blocks non-admin
	// downstream custom code creation, while the subsite owner still keeps platform baseline (3%)
	// and can still create custom invite codes on their own subsite.
	subRepo.subsites[10].InviteRebateEnabled = r1r2PtrBool(false)
	d101Off, err := affSvc.GetAffiliateDetail(ctx, 101)
	require.NoError(t, err)
	require.InDelta(t, 0.0, d101Off.EffectiveRebateRatePercent, 1e-9)

	dOwnerSubOff, err := affSvc.GetAffiliateDetail(ownerSubCtx, 1)
	require.NoError(t, err)
	require.InDelta(t, 3.0, dOwnerSubOff.EffectiveRebateRatePercent, 1e-9)

	ownerCreated, err := affSvc.CreateUserAffiliateCode(ownerSubCtx, 1, "OWNTEAM1", false)
	require.NoError(t, err)
	require.Equal(t, "OWNTEAM1", ownerCreated.Code)

	_, err = affSvc.CreateUserAffiliateCode(ctx, 102, "BLOCKED1", false)
	require.Error(t, err)
	require.Equal(t, "INVITE_REBATE_DISABLED", infraerrors.Reason(err))

	// Admin override still permitted even while subsite invite rebate is off.
	adminCreated, err := affSvc.CreateUserAffiliateCode(ctx, 102, "ADM102", true)
	require.NoError(t, err)
	require.Equal(t, "ADM102", adminCreated.Code)
}

func TestSubsiteR1_ConsoleAffiliateErrorsAndConfiguredOnlySearch(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[10] = &Subsite{
		ID:                  10,
		OwnerUserID:         1,
		Status:              SubsiteStatusActive,
		InviteRebateEnabled: r1r2PtrBool(true),
	}
	subRepo.wallets[10] = &SubsiteWallet{SubsiteID: 10, AvailableCommission: 12}
	subRepo.subUsers[10] = []SubsiteUserSummary{
		{ID: 101, Email: "alice@partner.test", Username: "alice", Status: StatusActive},
		{ID: 102, Email: "bob@partner.test", Username: "bob", Status: StatusDisabled},
	}
	subRepo.userRates[10] = map[int64]SubsiteUserInviteRate{
		101: {SubsiteID: 10, UserID: 101, RatePercent: 12},
		102: {SubsiteID: 10, UserID: 102, RatePercent: 8},
	}
	userRepo := &r1r2UserRepo{users: map[int64]*User{
		1:   {ID: 1, Balance: 50},
		101: {ID: 101, Email: "alice@partner.test", Username: "alice", Status: StatusActive},
		102: {ID: 102, Email: "bob@partner.test", Username: "bob", Status: StatusDisabled},
	}}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)

	// configuredOnly + search filters by email/username/id and status accurately.
	items, pageRes, err := consoleSvc.ListOwnerAffiliateUserRates(ctx, subRepo.subsites[10], SubsiteUserFilter{
		Search:           "alice",
		Status:           StatusActive,
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	}, true)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, int64(101), items[0].UserID)
	require.Equal(t, int64(1), pageRes.Total)

	// DB error on owner balance lookup propagates instead of returning silent 0.
	dbErr := errors.New("db unavailable")
	userRepo.getByErr = dbErr
	_, err = consoleSvc.GetOwnerAffiliateConfig(ctx, subRepo.subsites[10])
	require.ErrorIs(t, err, dbErr)
	userRepo.getByErr = nil

	// DB error on ListSubsiteUserInviteRates propagates instead of silently showing inherited.
	subRepo.listRatesErr = dbErr
	_, _, err = consoleSvc.ListOwnerAffiliateUserRates(ctx, subRepo.subsites[10], SubsiteUserFilter{
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	}, false)
	require.ErrorIs(t, err, dbErr)
}

func TestSubsiteR1_RatePrecedence_SplitAndOwnerConfig(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[10] = &Subsite{
		ID:                      10,
		OwnerUserID:             1,
		Status:                  SubsiteStatusActive,
		RebateMode:              SubsiteRebateModeSpreadOnly,
		InviteRebateEnabled:     r1r2PtrBool(true),
		InviteRebateRatePercent: r1r2PtrF64(10),
	}
	subRepo.userSubsite[101] = r1r2PtrInt64(10) // inviter
	subRepo.userSubsite[102] = r1r2PtrInt64(10) // invitee
	subRepo.wallets[10] = &SubsiteWallet{SubsiteID: 10, AvailableCommission: 50, DebtBalance: 4.25}
	subRepo.subUsers[10] = []SubsiteUserSummary{{ID: 101, Email: "u101@test.com", Username: "u101", Status: StatusActive}}

	userRepo := &r1r2UserRepo{users: map[int64]*User{
		1:   {ID: 1, Role: RoleUser, Balance: 25, FrozenBalance: 7.5},
		101: {ID: 101, Role: RoleUser, SubsiteID: r1r2PtrInt64(10)},
		201: {ID: 201, Role: RoleUser, SubsiteID: r1r2PtrInt64(20)},
		999: {ID: 999, Role: RoleAdmin},
	}}
	settingSvc := NewSettingService(&r1r2SettingRepo{vals: map[string]string{
		SettingKeyAffiliateEnabled:           "true",
		SettingKeyAffiliateRebateRate:        "3",
		SettingKeyAffiliateRebateFreezeHours: "48",
	}}, &config.Config{})
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)

	cfg, err := consoleSvc.GetOwnerAffiliateConfig(ctx, subRepo.subsites[10])
	require.NoError(t, err)
	require.True(t, cfg.Enabled)
	require.True(t, cfg.PlatformAffiliateEnabled)
	require.Equal(t, 48, cfg.RebateFreezeHours)
	require.InDelta(t, 10.0, *cfg.RatePercent, 1e-9)
	require.InDelta(t, 3.0, cfg.PlatformBaselinePercent, 1e-9)
	require.InDelta(t, 50.0, cfg.AvailableCommission, 1e-9)
	require.InDelta(t, 4.25, cfg.DebtBalance, 1e-9)
	require.InDelta(t, 25.0, cfg.OwnerBalance, 1e-9)
	require.InDelta(t, 7.5, cfg.OwnerFrozenBalance, 1e-9)
	require.InDelta(t, 25.0, cfg.OwnerSpendableBalance, 1e-9)

	// Reject out-of-range rates
	_, err = consoleSvc.UpdateOwnerAffiliateConfig(ctx, subRepo.subsites[10], nil, r1r2PtrF64(101), false)
	require.ErrorIs(t, err, ErrSubsiteInviteRateInvalid)
	_, err = consoleSvc.SetOwnerUserAffiliateRate(ctx, subRepo.subsites[10], 1, 201, 15)
	require.ErrorIs(t, err, ErrSubsiteUserNotMember)
	_, err = consoleSvc.SetOwnerUserAffiliateRate(ctx, subRepo.subsites[10], 1, 999, 15)
	require.ErrorIs(t, err, ErrSubsiteUserNotMember)

	// Valid per-user override (15%) takes precedence over unified (10%) and baseline (3%)
	_, err = consoleSvc.SetOwnerUserAffiliateRate(ctx, subRepo.subsites[10], 1, 101, 15)
	require.NoError(t, err)

	affRepo := newR1R2AffiliateRepo()
	affRepo.summaries[101] = &AffiliateSummary{UserID: 101, AffCode: "INV101", AffRebateRatePercent: r1r2PtrF64(99)}
	affRepo.summaries[102] = &AffiliateSummary{UserID: 102, AffCode: "INV102", InviterID: r1r2PtrInt64(101), CreatedAt: time.Now()}
	affSvc := NewAffiliateService(affRepo, settingSvc, nil, nil)
	affSvc.SetSubsiteService(subSvc)
	subSvc.SetAffiliateBinder(affSvc)

	orderID := int64(777)
	amt, err := affSvc.AccrueInviteRebateForOrder(ctx, 102, 100, &orderID)
	require.NoError(t, err)
	require.InDelta(t, 15.0, amt, 1e-9)
	require.Len(t, affRepo.splitCalls, 1)
	require.True(t, affRepo.splitCalls[0].PlatformAmount.Equal(decimal.NewFromInt(3)))
	require.True(t, affRepo.splitCalls[0].OwnerExcessAmount.Equal(decimal.NewFromInt(12)))

	// Delete override -> falls back to subsite unified rate 10% (3 platform + 7 owner excess)
	require.NoError(t, consoleSvc.DeleteOwnerUserAffiliateRate(ctx, subRepo.subsites[10], 101))
	amt, err = affSvc.AccrueInviteRebateForOrder(ctx, 102, 100, &orderID)
	require.NoError(t, err)
	require.InDelta(t, 10.0, amt, 1e-9)
	require.True(t, affRepo.splitCalls[1].PlatformAmount.Equal(decimal.NewFromInt(3)))
	require.True(t, affRepo.splitCalls[1].OwnerExcessAmount.Equal(decimal.NewFromInt(7)))

	// Hybrid subsite owner as direct inviter when subsite unified rate (10%) > platform baseline (3%):
	// owner earns pure platform baseline (3%) with ZERO self-funded excess deduction.
	subRepo.userSubsite[103] = r1r2PtrInt64(10)
	affRepo.summaries[1] = &AffiliateSummary{UserID: 1, AffCode: "OWN001"}
	affRepo.summaries[103] = &AffiliateSummary{UserID: 103, AffCode: "INV103", InviterID: r1r2PtrInt64(1), CreatedAt: time.Now()}
	ownerOrderID := int64(778)
	amt, err = affSvc.AccrueInviteRebateForOrder(ctx, 103, 100, &ownerOrderID)
	require.NoError(t, err)
	require.InDelta(t, 3.0, amt, 1e-9)
	require.Len(t, affRepo.splitCalls, 3)
	require.True(t, affRepo.splitCalls[2].PlatformAmount.Equal(decimal.NewFromInt(3)))
	require.True(t, affRepo.splitCalls[2].OwnerExcessAmount.IsZero(), "subsite owner must never self-fund excess rebate to themselves")
	require.InDelta(t, 3.0, affRepo.splitCalls[2].EffectiveRatePercent, 1e-9)

	// Displayed rate for subsite owner viewing their own subsite domain aligns with capped platform baseline (3%).
	ownerCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive})
	displayedRate, err := affSvc.resolveEffectiveRebateRatePercentForUser(ownerCtx, affRepo.summaries[1])
	require.NoError(t, err)
	require.InDelta(t, 3.0, displayedRate, 1e-9)

	// When subsite unified rate (1%) < platform baseline (3%), downstream inviter earns 1%,
	// while the subsite owner STILL earns pure platform baseline (3%) with 0 excess.
	subRepo.subsites[10].InviteRebateRatePercent = r1r2PtrF64(1)
	ownerOrderID2 := int64(779)
	amt, err = affSvc.AccrueInviteRebateForOrder(ctx, 103, 100, &ownerOrderID2)
	require.NoError(t, err)
	require.InDelta(t, 3.0, amt, 1e-9)
	require.Len(t, affRepo.splitCalls, 4)
	require.True(t, affRepo.splitCalls[3].PlatformAmount.Equal(decimal.NewFromInt(3)))
	require.True(t, affRepo.splitCalls[3].OwnerExcessAmount.IsZero())
	require.InDelta(t, 3.0, affRepo.splitCalls[3].EffectiveRatePercent, 1e-9)
	displayedRate, err = affSvc.resolveEffectiveRebateRatePercentForUser(ownerCtx, affRepo.summaries[1])
	require.NoError(t, err)
	require.InDelta(t, 3.0, displayedRate, 1e-9)

	// Downstream inviter on the same subsite still follows the subsite's configured 1% rate.
	downOrderID := int64(780)
	amt, err = affSvc.AccrueInviteRebateForOrder(ctx, 102, 100, &downOrderID)
	require.NoError(t, err)
	require.InDelta(t, 1.0, amt, 1e-9)
	require.Len(t, affRepo.splitCalls, 5)
	require.True(t, affRepo.splitCalls[4].PlatformAmount.Equal(decimal.NewFromInt(1)))
	require.True(t, affRepo.splitCalls[4].OwnerExcessAmount.IsZero())

	// When a hybrid subsite owner turns off subsite invite_rebate_enabled (e.g. disabling downstream
	// referrals), downstream inviters earn 0 while the subsite owner STILL earns platform baseline (3%).
	subRepo.subsites[10].RebateMode = SubsiteRebateModeHybrid
	subRepo.subsites[10].InviteRebateEnabled = r1r2PtrBool(false)
	downOffOrderID := int64(781)
	amt, err = affSvc.AccrueInviteRebateForOrder(ctx, 102, 100, &downOffOrderID)
	require.NoError(t, err)
	require.Zero(t, amt)
	require.Len(t, affRepo.splitCalls, 5)

	ownerOffOrderID := int64(782)
	amt, err = affSvc.AccrueInviteRebateForOrder(ctx, 103, 100, &ownerOffOrderID)
	require.NoError(t, err)
	require.InDelta(t, 3.0, amt, 1e-9)
	require.Len(t, affRepo.splitCalls, 6)
	require.True(t, affRepo.splitCalls[5].PlatformAmount.Equal(decimal.NewFromInt(3)))
	require.True(t, affRepo.splitCalls[5].OwnerExcessAmount.IsZero())
	displayedRate, err = affSvc.resolveEffectiveRebateRatePercentForUser(ownerCtx, affRepo.summaries[1])
	require.NoError(t, err)
	require.InDelta(t, 3.0, displayedRate, 1e-9)

	// When platform admin explicitly locks rebate_mode=spread_only with invite_rebate_enabled=false,
	// both downstream inviters and owner accrual are suppressed.
	subRepo.subsites[10].RebateMode = SubsiteRebateModeSpreadOnly
	ownerSpreadOrderID := int64(783)
	amt, err = affSvc.AccrueInviteRebateForOrder(ctx, 103, 100, &ownerSpreadOrderID)
	require.NoError(t, err)
	require.Zero(t, amt)
	require.Len(t, affRepo.splitCalls, 6)
	displayedRate, err = affSvc.resolveEffectiveRebateRatePercentForUser(ownerCtx, affRepo.summaries[1])
	require.NoError(t, err)
	require.Zero(t, displayedRate)
}

func TestSubsiteR2_SelfOperatedCRUD_AndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[10] = &Subsite{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive}
	subRepo.subsites[20] = &Subsite{ID: 20, OwnerUserID: 2, Status: SubsiteStatusActive}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

	accRepo := newR1R2AccountRepo()
	grpRepo := newR1R2GroupRepo()
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	sub10 := subRepo.subsites[10]
	sub20 := subRepo.subsites[20]

	// 1. Account validation: reject PlatformComposite & SSRF private IP
	restoreOutbound := SetAdminOutboundAllowPrivateForTest(false)
	defer restoreOutbound()

	_, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "bad-comp",
		Platform:    PlatformComposite,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
	})
	require.Error(t, err)

	_, err = consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "bad-ssrf",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak", "base_url": "http://127.0.0.1:8080/v1"},
	})
	require.Error(t, err)

	// Valid self-operated account
	acc10, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "sub10-openai",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
	})
	require.NoError(t, err)
	require.NotNil(t, acc10.SubsiteID)
	require.Equal(t, int64(10), *acc10.SubsiteID)

	// Cross-subsite get/update/delete blocked
	_, err = consoleSvc.GetOwnerSelfOperatedAccount(ctx, sub20, acc10.ID)
	require.Error(t, err)
	require.Error(t, consoleSvc.DeleteOwnerSelfOperatedAccount(ctx, sub20, acc10.ID))

	// Main-site account & group to test cross-binding rejection
	mainAcc := &Account{Name: "main-acc", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive}
	require.NoError(t, accRepo.Create(ctx, mainAcc))
	mainGrp := &Group{Name: "main-grp", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0}
	require.NoError(t, grpRepo.Create(ctx, mainGrp))

	// 2. Self-operated group CRUD & mode switch & binding isolation
	// Self-operated groups must forbid is_exclusive = true (cannot lock out subsite users)
	_, err = consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name:                    "sub10-excl",
		Platform:                PlatformOpenAI,
		RateMultiplier:          1.5,
		IsExclusive:             true,
		SelfOperatedFundingMode: SubsiteFundingModeBonusOnly,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "exclusive")

	grp10, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name:                    "sub10-grp",
		Platform:                PlatformOpenAI,
		RateMultiplier:          1.5,
		SelfOperatedFundingMode: SubsiteFundingModeBonusOnly,
		AccountIDs:              []int64{acc10.ID},
	})
	require.NoError(t, err)
	require.False(t, grp10.IsExclusive)

	_, err = consoleSvc.UpdateOwnerSelfOperatedGroup(ctx, sub10, grp10.ID, SubsiteSelfOperatedGroupUpdateInput{
		IsExclusive: r1r2PtrBool(true),
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "exclusive")

	// Defense-in-depth: even if a legacy group had IsExclusive = true and update omits IsExclusive (nil),
	// UpdateOwnerSelfOperatedGroup must force IsExclusive = false unconditionally.
	grpRepo.mu.Lock()
	grpRepo.groups[grp10.ID].IsExclusive = true
	grpRepo.mu.Unlock()
	updatedGrp10, err := consoleSvc.UpdateOwnerSelfOperatedGroup(ctx, sub10, grp10.ID, SubsiteSelfOperatedGroupUpdateInput{})
	require.NoError(t, err)
	require.False(t, updatedGrp10.IsExclusive)

	require.NotNil(t, grp10.SubsiteID)
	require.Equal(t, int64(10), *grp10.SubsiteID)
	require.False(t, grp10.SubsiteDistributable)
	require.Equal(t, SubsiteFundingModeBonusOnly, *grp10.SelfOperatedFundingMode)

	// Reject binding main-site account to sub10 self-operated group
	_, err = consoleSvc.BindOwnerSelfOperatedGroupAccounts(ctx, sub10, grp10.ID, []int64{mainAcc.ID})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	// Mode switch
	_, err = consoleSvc.SwitchOwnerSelfOperatedGroupFundingMode(ctx, sub10, grp10.ID, "invalid")
	require.ErrorIs(t, err, ErrSubsiteFundingModeInvalid)
	switched, err := consoleSvc.SwitchOwnerSelfOperatedGroupFundingMode(ctx, sub10, grp10.ID, SubsiteFundingModeBalanceOnly)
	require.NoError(t, err)
	require.Equal(t, SubsiteFundingModeBalanceOnly, *switched.SelfOperatedFundingMode)

	// Super-admin rejects toggling non-self-operated main group/account
	_, err = consoleSvc.AdminUpdateSelfOperatedGroupStatus(ctx, mainGrp.ID, 99, StatusDisabled, "audit")
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
	_, err = consoleSvc.AdminUpdateSelfOperatedAccountStatus(ctx, mainAcc.ID, 99, r1r2PtrStr(StatusDisabled), nil, "audit")
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	// Super-admin disables self-operated group & account cleanly
	admGrp, err := consoleSvc.AdminUpdateSelfOperatedGroupStatus(ctx, grp10.ID, 99, StatusDisabled, "policy")
	require.NoError(t, err)
	require.Equal(t, StatusDisabled, admGrp.Status)
	admAcc, err := consoleSvc.AdminUpdateSelfOperatedAccountStatus(ctx, acc10.ID, 99, r1r2PtrStr(StatusDisabled), r1r2PtrBool(false), "policy")
	require.NoError(t, err)
	require.Equal(t, StatusDisabled, admAcc.Status)
	require.False(t, admAcc.Schedulable)

	// 3. System-wide APIKey / Plaza / Admin isolation
	_, err = consoleSvc.ToggleOwnerSelfOperatedGroupStatus(ctx, sub10, grp10.ID, StatusActive)
	require.NoError(t, err)
	grp10, _ = grpRepo.GetByID(ctx, grp10.ID)

	userSub10 := &User{ID: 101, Role: RoleUser, SubsiteID: r1r2PtrInt64(10)}
	userSub20 := &User{ID: 201, Role: RoleUser, SubsiteID: r1r2PtrInt64(20)}
	userMain := &User{ID: 301, Role: RoleUser}
	ctxMain := context.Background()
	ctxSub10 := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive})
	ctxSub20 := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 20, OwnerUserID: 2, Status: SubsiteStatusActive})

	apiKeySvc := &APIKeyService{
		userRepo: &r1r2UserRepo{users: map[int64]*User{
			101: userSub10,
			201: userSub20,
			301: userMain,
		}},
		groupRepo:      grpRepo,
		userSubRepo:    &r1r2UserSubRepo{},
		subsiteService: subSvc,
	}

	// Main-site user / other-subsite context MUST NOT pass IsGroupAllowedForSubsiteAPIKey;
	// matching active subsite user IS allowed on both main host and matching active subsite host.
	require.True(t, apiKeySvc.IsGroupAllowedForSubsiteAPIKey(ctxMain, &APIKey{User: userSub10}, grp10), "active subsite user on main-site host may access own self-operated group")
	require.False(t, apiKeySvc.IsGroupAllowedForSubsiteAPIKey(ctxSub20, &APIKey{User: userSub10}, grp10), "subsite 10 user on subsite 20 domain must not access self-operated group")
	require.False(t, apiKeySvc.IsGroupAllowedForSubsiteAPIKey(ctxSub10, &APIKey{User: userMain}, grp10), "main-site user must not access subsite 10 self-operated group")
	require.False(t, apiKeySvc.IsGroupAllowedForSubsiteAPIKey(ctxSub10, &APIKey{User: userSub20}, grp10), "subsite 20 user must not access subsite 10 self-operated group")
	require.True(t, apiKeySvc.IsGroupAllowedForSubsiteAPIKey(ctxSub10, &APIKey{User: userSub10}, grp10), "matching user + tenant must allow self-operated group")

	// GetAvailableGroups strictly isolated by user.SubsiteID (main host allows own active subsite self-operated groups, never cross-tenant)
	availMain, err := apiKeySvc.GetAvailableGroups(ctxMain, 301)
	require.NoError(t, err)
	for _, g := range availMain {
		require.Nil(t, g.SubsiteID, "main-site user GetAvailableGroups must not include self-operated groups")
	}
	availSub10OnMain, err := apiKeySvc.GetAvailableGroups(ctxMain, 101)
	require.NoError(t, err)
	require.Len(t, availSub10OnMain, 1)
	require.Equal(t, grp10.ID, availSub10OnMain[0].ID)
	availSub10OnSub20, err := apiKeySvc.GetAvailableGroups(ctxSub20, 101)
	require.NoError(t, err)
	for _, g := range availSub10OnSub20 {
		require.Nil(t, g.SubsiteID, "subsite 10 user on subsite 20 host must not see self-operated groups")
	}
	availSub10, err := apiKeySvc.GetAvailableGroups(ctxSub10, 101)
	require.NoError(t, err)
	require.Len(t, availSub10, 1)
	require.Equal(t, grp10.ID, availSub10[0].ID)

	// Main-site admin_group / admin_account must reject self-operated groups/accounts
	adminSvc := &adminServiceImpl{
		cfg:         &config.Config{},
		groupRepo:   grpRepo,
		accountRepo: accRepo,
	}
	require.ErrorIs(t, adminSvc.ValidateAccountGroupBindings(ctx, []int64{grp10.ID}), ErrSubsiteSelfOperatedIsolation)
	_, err = adminSvc.GetGroup(ctx, grp10.ID)
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
	_, err = adminSvc.UpdateGroup(ctx, grp10.ID, &UpdateGroupInput{})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
	_, err = adminSvc.UpdateAccount(ctx, acc10.ID, &UpdateAccountInput{})
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)
	_, err = adminSvc.DuplicateAccount(ctx, acc10.ID, "admin", "k1")
	require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation)

	// 4. Credential-Origin Binding: same origin preserves stored secret; origin change wipes secret unless re-supplied.
	accOrig, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:     "sub10-origin-test",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak-orig",
			"base_url": "https://1.1.1.1/v1",
		},
	})
	require.NoError(t, err)
	sameOriginCreds := map[string]any{"base_url": "https://1.1.1.1/v1/responses"}
	sameOriginUpd, err := consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, accOrig.ID, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: sameOriginCreds,
	})
	require.NoError(t, err)
	require.Equal(t, "test-key-must-not-leak-orig", sameOriginUpd.Credentials["api_key"])

	// Switching origin without re-supplying api_key MUST reject with SELF_OPERATED_SECRET_REQUIRED_ON_ORIGIN_CHANGE (never exfiltrate or save empty-secret account).
	diffOriginCreds := map[string]any{"base_url": "https://8.8.8.8/v1"}
	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, accOrig.ID, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: diffOriginCreds,
	})
	require.Error(t, err)
	require.Equal(t, "SELF_OPERATED_SECRET_REQUIRED_ON_ORIGIN_CHANGE", infraerrors.Reason(err))

	// Switching origin WITH newly supplied api_key succeeds with the new secret.
	diffOriginWithNewKey := map[string]any{
		"base_url": "https://8.8.8.8/v1",
		"api_key":  "test-key-must-not-leak-new",
	}
	newOriginUpd, err := consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, accOrig.ID, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: diffOriginWithNewKey,
	})
	require.NoError(t, err)
	require.Equal(t, "test-key-must-not-leak-new", newOriginUpd.Credentials["api_key"])

	// 5. Platform Consistency Guard: cross-platform account<->group binding & changing platform on bound group rejected.
	anthAcc, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "sub10-anth",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-anth"},
	})
	require.NoError(t, err)
	// Cannot bind Anthropic account into OpenAI group (grp10).
	_, err = consoleSvc.BindOwnerSelfOperatedGroupAccounts(ctx, sub10, grp10.ID, []int64{anthAcc.ID})
	require.Error(t, err)
	require.Equal(t, "SELF_OPERATED_PLATFORM_MISMATCH", infraerrors.Reason(err))
	// Cannot create Anthropic group pre-bound with OpenAI account.
	_, err = consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name:                    "sub10-anth-bad",
		Platform:                PlatformAnthropic,
		RateMultiplier:          1.0,
		SelfOperatedFundingMode: SubsiteFundingModeBonusOnly,
		AccountIDs:              []int64{acc10.ID},
	})
	require.Error(t, err)
	require.Equal(t, "SELF_OPERATED_PLATFORM_MISMATCH", infraerrors.Reason(err))
	// Cannot create Anthropic account pre-bound to OpenAI group.
	_, err = consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "sub10-anth-bad-acc",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-anth2"},
		GroupIDs:    []int64{grp10.ID},
	})
	require.Error(t, err)
	require.Equal(t, "SELF_OPERATED_PLATFORM_MISMATCH", infraerrors.Reason(err))
	// Cannot change group platform while accounts are bound.
	grpRepo.mu.Lock()
	grpRepo.groups[grp10.ID].AccountCount = 1
	grpRepo.mu.Unlock()
	_, err = consoleSvc.UpdateOwnerSelfOperatedGroup(ctx, sub10, grp10.ID, SubsiteSelfOperatedGroupUpdateInput{
		Platform: r1r2PtrStr(PlatformAnthropic),
	})
	require.Error(t, err)
	require.Equal(t, "SELF_OPERATED_PLATFORM_MISMATCH", infraerrors.Reason(err))
}

func TestSubsiteR2_SelfOperatedExtraCustomBaseURLAndBedrockRegionHardening(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[10] = &Subsite{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	accRepo := newR1R2AccountRepo()
	grpRepo := newR1R2GroupRepo()
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)
	sub10 := subRepo.subsites[10]

	restoreOutbound := SetAdminOutboundAllowPrivateForTest(false)
	defer restoreOutbound()

	// 1. Extra["custom_base_url"] pointing to private/metadata or non-string must be rejected on create.
	for _, badVal := range []any{
		"http://127.0.0.1:8080/v1",
		"https://169.254.169.254/latest/meta-data",
		"http://10.0.0.5:9000",
		12345,
	} {
		_, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
			Name:        "bad-extra-url",
			Platform:    PlatformAnthropic,
			Type:        AccountTypeOAuth,
			Credentials: map[string]any{"access_token": "test-key-must-not-leak"},
			Extra: map[string]any{
				"custom_base_url_enabled": true,
				"custom_base_url":         badVal,
			},
		})
		require.Error(t, err, "bad custom_base_url=%v", badVal)
		require.Equal(t, "SUBSITE_ACCOUNT_SSRF_REJECTED", infraerrors.Reason(err))
	}

	// 2. Bedrock aws_region authority injection must be rejected on create; valid region succeeds.
	_, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:     "bad-bedrock-region",
		Platform: PlatformAnthropic,
		Type:     AccountTypeBedrock,
		Credentials: map[string]any{
			"aws_access_key_id":     "test-akid",
			"aws_secret_access_key": "test-secret",
			"aws_region":            "us-east-1@127.0.0.1#",
		},
	})
	require.Error(t, err)
	require.Equal(t, "SUBSITE_ACCOUNT_SSRF_REJECTED", infraerrors.Reason(err))

	validBedrock, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:     "ok-bedrock-region",
		Platform: PlatformAnthropic,
		Type:     AccountTypeBedrock,
		Credentials: map[string]any{
			"aws_access_key_id":     "test-akid",
			"aws_secret_access_key": "test-secret",
			"aws_region":            "us-west-2",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "us-west-2", validBedrock.Credentials["aws_region"])

	// 3. Create valid account with public Extra["custom_base_url"] and verify update SSRF + credential-origin binding.
	acc, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "sub10-custom-relay",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "test-key-must-not-leak-orig"},
		Extra: map[string]any{
			"custom_base_url_enabled": true,
			"custom_base_url":         "https://1.1.1.1/v1",
		},
	})
	require.NoError(t, err)

	// Reject private Extra["custom_base_url"] on update (even when custom_base_url_enabled is false).
	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, acc.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{
			"custom_base_url_enabled": false,
			"custom_base_url":         "http://127.0.0.1:18080/v1",
		},
	})
	require.Error(t, err)
	require.Equal(t, "SUBSITE_ACCOUNT_SSRF_REJECTED", infraerrors.Reason(err))

	// Same-origin path update keeps stored access_token.
	sameUpd, err := consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, acc.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{
			"custom_base_url_enabled": true,
			"custom_base_url":         "https://1.1.1.1:443/v2",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "test-key-must-not-leak-orig", sameUpd.Credentials["access_token"])

	// Switching Extra["custom_base_url"] to a different public origin without re-entering credentials MUST fail.
	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, acc.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{
			"custom_base_url_enabled": true,
			"custom_base_url":         "https://8.8.8.8/v1",
		},
	})
	require.Error(t, err)
	require.Equal(t, "SELF_OPERATED_SECRET_REQUIRED_ON_ORIGIN_CHANGE", infraerrors.Reason(err))

	// Switching Extra["custom_base_url"] origin WITH newly supplied credentials succeeds and replaces secret.
	diffUpd, err := consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, acc.ID, SubsiteSelfOperatedAccountUpdateInput{
		Credentials: map[string]any{"access_token": "test-key-must-not-leak-new"},
		Extra: map[string]any{
			"custom_base_url_enabled": true,
			"custom_base_url":         "https://8.8.8.8/v1",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "test-key-must-not-leak-new", diffUpd.Credentials["access_token"])
	require.Equal(t, "https://8.8.8.8/v1", diffUpd.Extra["custom_base_url"])

	// Enabling custom_base_url on an account that previously had none without re-supplying secret MUST fail.
	accNoCustom, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "sub10-no-custom",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Credentials: map[string]any{"access_token": "test-key-must-not-leak-oauth"},
	})
	require.NoError(t, err)
	_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, accNoCustom.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: map[string]any{
			"custom_base_url_enabled": true,
			"custom_base_url":         "https://1.1.1.1/v1",
		},
	})
	require.Error(t, err)
	require.Equal(t, "SELF_OPERATED_SECRET_REQUIRED_ON_ORIGIN_CHANGE", infraerrors.Reason(err))
}

type r1r2LoadReaderStub struct {
	loads map[int64]*AccountLoadInfo
	err   error
	calls int
}

func (s *r1r2LoadReaderStub) GetAccountsLoadBatch(_ context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	out := make(map[int64]*AccountLoadInfo, len(accounts))
	for _, a := range accounts {
		if info, ok := s.loads[a.ID]; ok {
			out[a.ID] = info
		}
	}
	return out, nil
}

func TestSubsiteR2_StripAdminOnlyExtraKeysOnCreateAndUpdate(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[10] = &Subsite{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	accRepo := newR1R2AccountRepo()
	grpRepo := newR1R2GroupRepo()
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)
	sub10 := subRepo.subsites[10]

	forbiddenKeys := map[string]any{
		"enable_tls_fingerprint":                     true,
		"tls_fingerprint_profile_id":                 int64(7),
		"web_search_emulation":                       true,
		"quota_notify_daily_enabled":                 true,
		"quota_notify_daily_threshold":               50.0,
		"quota_notify_weekly_threshold_type":         "percentage",
		"quota_notify_total_enabled":                 true,
		"mixed_scheduling":                           true,
		GrokMediaEligibleExtraKey:                    true,
		OpenAIAutoResetCreditEnabledExtraKey:         true,
		OpenAIAutoResetCredit5hThresholdExtraKey:     0.8,
		OpenAIAutoResetCredit7dThresholdExtraKey:     0.9,
		OpenAIAutoResetCreditExpiryEnabledExtraKey:   true,
		OpenAIAutoResetCreditExpiryMinutesExtraKey:   60,
		OpenAIAutoResetCreditStateExtraKey:           map[string]any{"status": "success"},
		"openai_auto_reset_credit_enabled":           true,
		"openai_auto_reset_credit_custom_probe_flag": true,
	}

	createExtra := map[string]any{
		"pool_mode":               "session",
		"upstream_request_id_hdr": "X-Upstream-Req-ID",
	}
	for k, v := range forbiddenKeys {
		createExtra[k] = v
	}

	acc, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "sub10-strip-test",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-strip"},
		Extra:       createExtra,
	})
	require.NoError(t, err)
	require.Equal(t, "session", acc.Extra["pool_mode"])
	for k := range forbiddenKeys {
		require.NotContains(t, acc.Extra, k, "create must strip admin-only extra key %q", k)
	}

	updateExtra := map[string]any{
		"pool_mode": "sticky",
	}
	for k, v := range forbiddenKeys {
		updateExtra[k] = v
	}
	updated, err := consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, acc.ID, SubsiteSelfOperatedAccountUpdateInput{
		Extra: updateExtra,
	})
	require.NoError(t, err)
	require.Equal(t, "sticky", updated.Extra["pool_mode"])
	for k := range forbiddenKeys {
		require.NotContains(t, updated.Extra, k, "update must strip admin-only extra key %q", k)
	}
}

func TestSubsiteR2_ListAccountsFiltersSortIsolationAndConcurrency(t *testing.T) {
	ctx := context.Background()
	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[10] = &Subsite{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive}
	subRepo.subsites[20] = &Subsite{ID: 20, OwnerUserID: 2, Status: SubsiteStatusActive}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	accRepo := newR1R2AccountRepo()
	grpRepo := newR1R2GroupRepo()
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	sub10 := subRepo.subsites[10]
	sub20 := subRepo.subsites[20]

	mainGrp := &Group{Name: "main-grp", Platform: PlatformOpenAI, Status: StatusActive, RateMultiplier: 1.0}
	require.NoError(t, grpRepo.Create(ctx, mainGrp))
	grp10, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name:                    "sub10-grp",
		Platform:                PlatformOpenAI,
		RateMultiplier:          1.2,
		SelfOperatedFundingMode: SubsiteFundingModeBalanceOnly,
	})
	require.NoError(t, err)
	grp20, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub20, SubsiteSelfOperatedGroupCreateInput{
		Name:                    "sub20-grp",
		Platform:                PlatformOpenAI,
		RateMultiplier:          1.2,
		SelfOperatedFundingMode: SubsiteFundingModeBalanceOnly,
	})
	require.NoError(t, err)

	accBound, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "sub10-bound",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-b"},
		GroupIDs:    []int64{grp10.ID},
	})
	require.NoError(t, err)
	accUngrouped, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "sub10-ungrouped",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-u"},
	})
	require.NoError(t, err)

	// Fail-closed isolation on foreign/main/unknown group_id
	for _, badGroupID := range []int64{mainGrp.ID, grp20.ID, 999999} {
		_, _, err := consoleSvc.ListOwnerSelfOperatedAccountsWithFilters(ctx, sub10, pagination.PaginationParams{Page: 1, PageSize: 20}, SubsiteAccountListFilter{
			GroupID: badGroupID,
		})
		require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation, "group_id=%d must fail closed", badGroupID)
	}

	// Negative group_id other than AccountListGroupUngrouped rejected
	_, _, err = consoleSvc.ListOwnerSelfOperatedAccountsWithFilters(ctx, sub10, pagination.PaginationParams{Page: 1, PageSize: 20}, SubsiteAccountListFilter{
		GroupID: -42,
	})
	require.Error(t, err)
	require.Equal(t, "INVALID_GROUP_FILTER", infraerrors.Reason(err))

	// Valid owned group_id + sort + normalized upstream_host
	items, _, err := consoleSvc.ListOwnerSelfOperatedAccountsWithFilters(ctx, sub10, pagination.PaginationParams{
		Page:      1,
		PageSize:  20,
		SortBy:    "priority",
		SortOrder: "desc",
	}, SubsiteAccountListFilter{
		GroupID:      grp10.ID,
		UpstreamHost: "https://API.Relay.Example:443/v1",
	})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, accBound.ID, items[0].ID)
	require.Equal(t, "priority", accRepo.lastListParams.SortBy)
	require.Equal(t, "desc", accRepo.lastListParams.SortOrder)
	require.Equal(t, "api.relay.example", accRepo.lastListFilter.UpstreamHost)
	require.Equal(t, "api.relay.example", accRepo.lastListUpstreamCtx)

	// Ungrouped filter
	ungroupedItems, _, err := consoleSvc.ListOwnerSelfOperatedAccountsWithFilters(ctx, sub10, pagination.PaginationParams{Page: 1, PageSize: 20}, SubsiteAccountListFilter{
		GroupID: AccountListGroupUngrouped,
	})
	require.NoError(t, err)
	require.Len(t, ungroupedItems, 1)
	require.Equal(t, accUngrouped.ID, ungroupedItems[0].ID)

	// Concurrency enrichment: nil degrades gracefully
	counts, ok := consoleSvc.LoadOwnerSelfOperatedAccountsConcurrency(ctx, []Account{*accBound, *accUngrouped})
	require.False(t, ok)
	require.Nil(t, counts)

	// Concurrency enrichment: error degrades gracefully
	errStub := &r1r2LoadReaderStub{err: errors.New("redis down")}
	consoleSvc.SetConcurrencyService(errStub)
	counts, ok = consoleSvc.LoadOwnerSelfOperatedAccountsConcurrency(ctx, []Account{*accBound, *accUngrouped})
	require.False(t, ok)
	require.Nil(t, counts)
	require.Equal(t, 1, errStub.calls)

	// Concurrency enrichment: live counts populated (missing ID defaults to 0)
	okStub := &r1r2LoadReaderStub{
		loads: map[int64]*AccountLoadInfo{
			accBound.ID: {AccountID: accBound.ID, CurrentConcurrency: 3, LoadRate: 60},
		},
	}
	consoleSvc.SetConcurrencyService(okStub)
	counts, ok = consoleSvc.LoadOwnerSelfOperatedAccountsConcurrency(ctx, []Account{*accBound, *accUngrouped})
	require.True(t, ok)
	require.Equal(t, 3, counts[accBound.ID])
	require.Equal(t, 0, counts[accUngrouped.ID])
}

type r1r2UserSubRepo struct {
	UserSubscriptionRepository
}

func (r *r1r2UserSubRepo) ListActiveByUserID(_ context.Context, _ int64) ([]UserSubscription, error) {
	return nil, nil
}

func r1r2PtrStr(s string) *string { return &s }

type r1r2DeleteForSubsiteGroupRepo struct {
	*r1r2GroupRepo
	deletedForSubsite []struct {
		groupID   int64
		subsiteID int64
	}
}

func (r *r1r2DeleteForSubsiteGroupRepo) DeleteForSubsite(_ context.Context, id, subsiteID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, ok := r.groups[id]
	if !ok || g.SubsiteID == nil || *g.SubsiteID != subsiteID {
		return ErrGroupNotFound
	}
	delete(r.groups, id)
	delete(r.groupAccts, id)
	r.deletedForSubsite = append(r.deletedForSubsite, struct {
		groupID   int64
		subsiteID int64
	}{groupID: id, subsiteID: subsiteID})
	return nil
}

func TestSubsiteSelfOperatedDeleteGroup_CleansAccountBindingsAndPreservesIsolation(t *testing.T) {
	ctx := context.Background()
	sub10 := &Subsite{ID: 10, OwnerUserID: 1, Status: SubsiteStatusActive}
	sub20 := &Subsite{ID: 20, OwnerUserID: 2, Status: SubsiteStatusActive}

	baseGrpRepo := newR1R2GroupRepo()
	grpRepo := &r1r2DeleteForSubsiteGroupRepo{r1r2GroupRepo: baseGrpRepo}
	accRepo := newR1R2AccountRepo()
	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[10] = sub10
	subRepo.subsites[20] = sub20
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)

	mainGrp := &Group{Name: "main-openai", Platform: PlatformOpenAI, Status: StatusActive, SubscriptionType: SubscriptionTypeStandard, RateMultiplier: 1}
	require.NoError(t, grpRepo.Create(ctx, mainGrp))
	grp10Old, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name: "sub10-old", Platform: PlatformOpenAI, RateMultiplier: 1, SelfOperatedFundingMode: SubsiteFundingModeBalanceOnly,
	})
	require.NoError(t, err)
	grp10Live, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub10, SubsiteSelfOperatedGroupCreateInput{
		Name: "sub10-live", Platform: PlatformOpenAI, RateMultiplier: 1, SelfOperatedFundingMode: SubsiteFundingModeBalanceOnly,
	})
	require.NoError(t, err)
	grp20, err := consoleSvc.CreateOwnerSelfOperatedGroup(ctx, sub20, SubsiteSelfOperatedGroupCreateInput{
		Name: "sub20-other", Platform: PlatformOpenAI, RateMultiplier: 1, SelfOperatedFundingMode: SubsiteFundingModeBalanceOnly,
	})
	require.NoError(t, err)

	acc, err := consoleSvc.CreateOwnerSelfOperatedAccount(ctx, sub10, 1, SubsiteSelfOperatedAccountCreateInput{
		Name:        "sub10-acc",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-del"},
		GroupIDs:    []int64{grp10Old.ID, grp10Live.ID},
	})
	require.NoError(t, err)
	require.NoError(t, grpRepo.BindAccountsToGroup(ctx, grp10Old.ID, []int64{acc.ID}))

	// Deleting grp10Old must invoke scoped cascade delete (DeleteForSubsite), not bare Delete.
	require.NoError(t, consoleSvc.DeleteOwnerSelfOperatedGroup(ctx, sub10, grp10Old.ID))
	require.Len(t, grpRepo.deletedForSubsite, 1)
	require.Equal(t, grp10Old.ID, grpRepo.deletedForSubsite[0].groupID)
	require.Equal(t, sub10.ID, grpRepo.deletedForSubsite[0].subsiteID)
	require.Empty(t, grpRepo.groupAccts[grp10Old.ID])

	// Updating the account with its remaining owned live group succeeds cleanly.
	updated, err := consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, acc.ID, SubsiteSelfOperatedAccountUpdateInput{
		GroupIDs: &[]int64{grp10Live.ID},
	})
	require.NoError(t, err)
	require.Equal(t, []int64{grp10Live.ID}, updated.GroupIDs)

	// Explicitly submitting deleted, main-site, or foreign-subsite group IDs still fails closed.
	for _, badID := range []int64{grp10Old.ID, mainGrp.ID, grp20.ID} {
		_, err = consoleSvc.UpdateOwnerSelfOperatedAccount(ctx, sub10, acc.ID, SubsiteSelfOperatedAccountUpdateInput{
			GroupIDs: &[]int64{badID},
		})
		require.ErrorIs(t, err, ErrSubsiteSelfOperatedIsolation, "bad group_id=%d must be rejected", badID)
	}
}
