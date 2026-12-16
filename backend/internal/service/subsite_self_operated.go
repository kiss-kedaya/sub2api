package service

import (
	"context"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
)

// SubsiteUserInviteRate stores a subsite-scoped per-user invite rebate rate override (%).
type SubsiteUserInviteRate struct {
	SubsiteID   int64     `json:"subsite_id"`
	UserID      int64     `json:"user_id"`
	RatePercent float64   `json:"rate_percent"`
	UpdatedBy   *int64    `json:"updated_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// SubsiteInviteRebateConfigUpdateInput updates invite rebate toggle & default rate on a subsite.
type SubsiteInviteRebateConfigUpdateInput struct {
	InviteRebateEnabled     *bool
	InviteRebateRatePercent *float64
	ClearInviteRatePercent  bool
}

// SubsiteBonusWallet represents a subsite-scoped bonus balance wallet for self-operated consumption.
type SubsiteBonusWallet struct {
	SubsiteID     int64           `json:"subsite_id"`
	UserID        int64           `json:"user_id"`
	Balance       decimal.Decimal `json:"balance"`
	TotalRedeemed decimal.Decimal `json:"total_redeemed"`
	TotalConsumed decimal.Decimal `json:"total_consumed"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// SubsiteBonusLedgerEntry is an immutable audit record of a subsite bonus balance change.
type SubsiteBonusLedgerEntry struct {
	ID            int64           `json:"id"`
	SubsiteID     int64           `json:"subsite_id"`
	UserID        int64           `json:"user_id"`
	Action        string          `json:"action"`
	Amount        decimal.Decimal `json:"amount"`
	BalanceBefore decimal.Decimal `json:"balance_before"`
	BalanceAfter  decimal.Decimal `json:"balance_after"`
	RedeemCodeID  *int64          `json:"redeem_code_id,omitempty"`
	RequestID     *string         `json:"request_id,omitempty"`
	UsageLogID    *int64          `json:"usage_log_id,omitempty"`
	GroupID       *int64          `json:"group_id,omitempty"`
	Remark        string          `json:"remark,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
}

// SubsiteBonusLedgerFilter filters paginated subsite bonus ledger queries.
type SubsiteBonusLedgerFilter struct {
	SubsiteID int64
	UserID    int64
	Action    string
	Params    pagination.PaginationParams
}

// SubsiteBonusCreditInput credits bonus balance into (subsite_id, user_id) atomically on redeem.
type SubsiteBonusCreditInput struct {
	SubsiteID    int64
	UserID       int64
	Amount       decimal.Decimal
	RedeemCodeID int64
	Remark       string
}

// SubsiteBonusDebitInput debits bonus balance for self-operated consumption.
// When AllowPartialClamp is true, a deficit clamps the actual deduction to the available
// wallet balance instead of returning ErrSubsiteBonusInsufficient.
type SubsiteBonusDebitInput struct {
	SubsiteID         int64
	UserID            int64
	Amount            decimal.Decimal
	RequestID         string
	Action            string
	UsageLogID        *int64
	GroupID           *int64
	Remark            string
	AllowPartialClamp bool
}

// SubsiteBonusMutationResult returns the applied mutation outcome for bonus credit/debit.
type SubsiteBonusMutationResult struct {
	Applied       bool            `json:"applied"`
	Deducted      decimal.Decimal `json:"deducted"`
	BalanceBefore decimal.Decimal `json:"balance_before"`
	BalanceAfter  decimal.Decimal `json:"balance_after"`
	LedgerID      int64           `json:"ledger_id,omitempty"`
}

// SubsiteBonusRepository manages subsite_bonus_wallets and subsite_bonus_ledger persistence.
type SubsiteBonusRepository interface {
	GetWallet(ctx context.Context, subsiteID, userID int64) (*SubsiteBonusWallet, error)
	GetBalance(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error)
	CreditFromRedeemAtomic(ctx context.Context, input SubsiteBonusCreditInput) (*SubsiteBonusMutationResult, error)
	DebitForConsumptionAtomic(ctx context.Context, input SubsiteBonusDebitInput) (*SubsiteBonusMutationResult, error)
	ListLedger(ctx context.Context, filter SubsiteBonusLedgerFilter) ([]SubsiteBonusLedgerEntry, *pagination.PaginationResult, error)
}

// SubsiteSelfOperatedSnapshot preserves immutable self-operated billing context on a request.
type SubsiteSelfOperatedSnapshot struct {
	SubsiteID      int64
	GroupID        int64
	FundingMode    string
	BonusDeducted  float64
	EffectiveRate  *float64
	IsSelfOperated bool
}

type subsiteSelfOperatedSnapshotCtxKey struct{}

// WithSubsiteSelfOperatedSnapshot attaches a SubsiteSelfOperatedSnapshot to ctx.
func WithSubsiteSelfOperatedSnapshot(ctx context.Context, snap *SubsiteSelfOperatedSnapshot) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if snap == nil {
		return ctx
	}
	copySnap := *snap
	return context.WithValue(ctx, subsiteSelfOperatedSnapshotCtxKey{}, &copySnap)
}

// ClearSubsiteSelfOperatedSnapshot explicitly clears any SubsiteSelfOperatedSnapshot
// inherited from a parent context (e.g., when routing switches from a self-operated
// group to a non-self-operated group).
func ClearSubsiteSelfOperatedSnapshot(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, subsiteSelfOperatedSnapshotCtxKey{}, (*SubsiteSelfOperatedSnapshot)(nil))
}

// SelectedGroupIDFromContext returns the active selected group ID bound via
// ctxkey.Group, or 0 if no group is bound on ctx.
func SelectedGroupIDFromContext(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	if group, ok := ctx.Value(ctxkey.Group).(*Group); ok && group != nil && group.ID > 0 {
		return group.ID
	}
	return 0
}

// SubsiteSelfOperatedSnapshotMatchesGroup verifies that snap is an active
// self-operated snapshot matching selectedGroupID (falling back to ctxkey.Group
// when selectedGroupID <= 0). Prevents stale snapshots from leaking across groups.
func SubsiteSelfOperatedSnapshotMatchesGroup(ctx context.Context, snap *SubsiteSelfOperatedSnapshot, selectedGroupID int64) bool {
	if snap == nil || !snap.IsSelfOperated {
		return false
	}
	if selectedGroupID <= 0 {
		selectedGroupID = SelectedGroupIDFromContext(ctx)
	}
	if selectedGroupID > 0 && snap.GroupID != selectedGroupID {
		return false
	}
	if ctx != nil {
		if group, ok := ctx.Value(ctxkey.Group).(*Group); ok && group != nil && group.ID > 0 {
			if (selectedGroupID <= 0 || group.ID == selectedGroupID) && !group.IsSelfOperated() {
				return false
			}
		}
	}
	return true
}

// SubsiteSelfOperatedSnapshotFromContext retrieves the attached SubsiteSelfOperatedSnapshot, if any.
func SubsiteSelfOperatedSnapshotFromContext(ctx context.Context) (*SubsiteSelfOperatedSnapshot, bool) {
	if ctx == nil {
		return nil, false
	}
	snap, ok := ctx.Value(subsiteSelfOperatedSnapshotCtxKey{}).(*SubsiteSelfOperatedSnapshot)
	if !ok || snap == nil {
		return nil, false
	}
	return snap, true
}

// ResolveSubsiteSelfOperatedSnapshot captures immutable self-operated routing and billing
// policy from group at request admission.
func ResolveSubsiteSelfOperatedSnapshot(group *Group, effectiveRate *float64) *SubsiteSelfOperatedSnapshot {
	if group == nil || !group.IsSelfOperated() {
		return nil
	}
	mode := group.NormalizedSelfOperatedFundingMode()
	var rateCopy *float64
	if effectiveRate != nil {
		v := *effectiveRate
		rateCopy = &v
	} else {
		v := group.RateMultiplier
		rateCopy = &v
	}
	return &SubsiteSelfOperatedSnapshot{
		SubsiteID:      *group.SubsiteID,
		GroupID:        group.ID,
		FundingMode:    mode,
		EffectiveRate:  rateCopy,
		IsSelfOperated: true,
	}
}

// ResolveSubsiteSelfOperatedSnapshotForAPIKey captures immutable self-operated
// routing and billing policy for apiKey/group at request admission, honoring
// L2 per-user subsite_user_group_rates overrides when subsiteSvc is available.
func ResolveSubsiteSelfOperatedSnapshotForAPIKey(
	ctx context.Context,
	subsiteSvc *SubsiteService,
	apiKey *APIKey,
	group *Group,
) *SubsiteSelfOperatedSnapshot {
	if group == nil && apiKey != nil {
		group = apiKey.Group
	}
	if group == nil || !group.IsSelfOperated() {
		return nil
	}
	var effectiveRate *float64
	if subsiteSvc != nil && apiKey != nil && (apiKey.TeamID == nil || *apiKey.TeamID <= 0) {
		userID := apiKey.UserID
		if userID <= 0 && apiKey.User != nil {
			userID = apiKey.User.ID
		}
		if userID > 0 && group.ID > 0 {
			res := subsiteSvc.ResolveSubsiteRate(ctx, apiKey.User, group, userID, group.ID, group.RateMultiplier)
			if res.Applied {
				r := res.EffectiveRate
				effectiveRate = &r
			}
		}
	}
	return ResolveSubsiteSelfOperatedSnapshot(group, effectiveRate)
}

// SubsiteSelfOperatedSnapshotForBilling returns the request-start frozen self-operated
// snapshot if already present on ctx for the matching group, or resolves it from apiKey.Group.
func SubsiteSelfOperatedSnapshotForBilling(ctx context.Context, apiKey *APIKey, resolvedRate *float64) *SubsiteSelfOperatedSnapshot {
	var keyGroupID int64
	var keyGroup *Group
	if apiKey != nil {
		keyGroup = apiKey.Group
		if apiKey.GroupID != nil {
			keyGroupID = *apiKey.GroupID
		} else if apiKey.Group != nil {
			keyGroupID = apiKey.Group.ID
		}
	}
	if snap, ok := SubsiteSelfOperatedSnapshotFromContext(ctx); ok && snap != nil && snap.IsSelfOperated {
		if snap.GroupID == 0 || keyGroupID == 0 || snap.GroupID == keyGroupID {
			copySnap := *snap
			if copySnap.FundingMode == "" {
				copySnap.FundingMode = SubsiteFundingModeBonusOnly
			} else {
				copySnap.FundingMode = strings.ToLower(strings.TrimSpace(copySnap.FundingMode))
			}
			if copySnap.EffectiveRate == nil && resolvedRate != nil {
				v := *resolvedRate
				copySnap.EffectiveRate = &v
			}
			return &copySnap
		}
	}
	return ResolveSubsiteSelfOperatedSnapshot(keyGroup, resolvedRate)
}

// IsSelfOperatedBonusOnly reports whether snap enforces isolated bonus-wallet billing.
func IsSelfOperatedBonusOnly(snap *SubsiteSelfOperatedSnapshot) bool {
	return snap != nil && snap.IsSelfOperated && snap.FundingMode == SubsiteFundingModeBonusOnly
}

// IsSelfOperatedBalanceOnly reports whether snap enforces personal users.balance + 4%/96% settlement.
func IsSelfOperatedBalanceOnly(snap *SubsiteSelfOperatedSnapshot) bool {
	return snap != nil && snap.IsSelfOperated && snap.FundingMode == SubsiteFundingModeBalanceOnly
}

// SubsiteBatchItemResult captures the per-item outcome of a subsite batch operation.
type SubsiteBatchItemResult struct {
	ID      int64  `json:"id"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// SubsiteBatchUpdateResult captures the aggregate outcome of a subsite batch operation.
type SubsiteBatchUpdateResult struct {
	Total            int                      `json:"total"`
	SuccessCount     int                      `json:"success_count"`
	FailedCount      int                      `json:"failed_count"`
	SuccessIDs       []int64                  `json:"success_ids"`
	FailedIDs        []int64                  `json:"failed_ids"`
	Results          []SubsiteBatchItemResult `json:"results,omitempty"`
	RefundedAmount   *float64                 `json:"refunded_amount,omitempty"`
	ReclaimedBalance *float64                 `json:"reclaimed_balance,omitempty"`
	ReclaimedBonus   *float64                 `json:"reclaimed_bonus,omitempty"`
	DebtOffset       *float64                 `json:"debt_offset,omitempty"`
	OwnerRefunded    *float64                 `json:"owner_refunded,omitempty"`
	ForfeitedAmount  *float64                 `json:"forfeited_amount,omitempty"`
}

// SubsiteScopedGroupRepository exposes subsite-scoped group queries without modifying GroupRepository.
type SubsiteScopedGroupRepository interface {
	ListBySubsiteID(ctx context.Context, subsiteID int64, params pagination.PaginationParams, platform, status, search string) ([]Group, *pagination.PaginationResult, error)
	ListAllSelfOperated(ctx context.Context, subsiteID *int64, params pagination.PaginationParams, platform, status, search string) ([]Group, *pagination.PaginationResult, error)
	GetByIDForSubsite(ctx context.Context, id, subsiteID int64) (*Group, error)
	ListSelfOperatedActiveBySubsite(ctx context.Context, subsiteID int64) ([]Group, error)
}

// SubsiteSelfOperatedDuplicateGroupRepository atomically clones an owned self-operated group.
type SubsiteSelfOperatedDuplicateGroupRepository interface {
	CreateFromSourceForSubsite(ctx context.Context, group *Group, sourceGroupID, subsiteID int64) error
}

// SubsiteSelfOperatedBatchGroupRepository atomically executes batch mutations on owned self-operated groups.
type SubsiteSelfOperatedBatchGroupRepository interface {
	BatchUpdateForSubsite(ctx context.Context, subsiteID int64, ids []int64, action, fundingMode string) (*SubsiteBatchUpdateResult, error)
}

// SubsiteSelfOperatedDeleteGroupRepository atomically cascades join-table cleanup and soft-deletes an owned self-operated group.
type SubsiteSelfOperatedDeleteGroupRepository interface {
	DeleteForSubsite(ctx context.Context, id, subsiteID int64) error
}

// SubsiteSelfOperatedSortOrderGroupRepository atomically updates sort_order only on
// non-deleted groups strictly owned by subsiteID.
type SubsiteSelfOperatedSortOrderGroupRepository interface {
	UpdateSortOrdersForSubsite(ctx context.Context, subsiteID int64, updates []GroupSortOrderUpdate) error
}

// GroupTombstoneOwnerLookup inspects group tenant ownership including soft-deleted rows
// so callers can prune confirmed same-tenant tombstones without bypassing cross-tenant isolation.
type GroupTombstoneOwnerLookup interface {
	GetOwnershipIncludingDeleted(ctx context.Context, id int64) (subsiteID *int64, deleted bool, exists bool, err error)
}

// AccountTombstoneOwnerLookup inspects account tenant ownership including soft-deleted rows
// so callers can prune confirmed same-tenant tombstones without bypassing cross-tenant isolation.
type AccountTombstoneOwnerLookup interface {
	GetOwnershipIncludingDeleted(ctx context.Context, id int64) (subsiteID *int64, deleted bool, exists bool, err error)
}

// SubsiteAccountListFilter captures optional read filters for subsite self-operated account queries.
type SubsiteAccountListFilter struct {
	Platform           string
	AccountType        string
	Status             string
	Search             string
	GroupID            int64 // 0 = all, AccountListGroupUngrouped = ungrouped, >0 = verified subsite-owned group ID
	UpstreamHost       string
	HasUpstreamBalance bool
}

// SubsiteScopedAccountRepository exposes subsite-scoped account queries without modifying AccountRepository.
type SubsiteScopedAccountRepository interface {
	ListBySubsiteID(ctx context.Context, subsiteID int64, params pagination.PaginationParams, platform, accountType, status, search string) ([]Account, *pagination.PaginationResult, error)
	ListAllSelfOperated(ctx context.Context, subsiteID *int64, params pagination.PaginationParams, platform, accountType, status, search string) ([]Account, *pagination.PaginationResult, error)
	GetByIDForSubsite(ctx context.Context, id, subsiteID int64) (*Account, error)
}

// SubsiteFilteredAccountRepository extends SubsiteScopedAccountRepository with group_id and upstream_host filtering.
type SubsiteFilteredAccountRepository interface {
	ListBySubsiteIDWithFilters(ctx context.Context, subsiteID int64, params pagination.PaginationParams, filter SubsiteAccountListFilter) ([]Account, *pagination.PaginationResult, error)
}

// SubsiteOverviewAccountReader fetches lightweight read-only account projections for
// subsite overview aggregation without selecting or decrypting credentials/credentials_cipher
// or loading proxies.
type SubsiteOverviewAccountReader interface {
	ListOverviewProjectionBySubsiteID(ctx context.Context, subsiteID int64, limit int) ([]Account, error)
}

// SubsiteAccountLoadReader reads live account concurrency loads for subsite console views.
type SubsiteAccountLoadReader interface {
	GetAccountsLoadBatch(ctx context.Context, accounts []AccountWithConcurrency) (map[int64]*AccountLoadInfo, error)
}

// SubsiteSelfOperatedBatchAccountRepository atomically executes batch mutations on owned self-operated accounts.
type SubsiteSelfOperatedBatchAccountRepository interface {
	BatchUpdateForSubsite(ctx context.Context, subsiteID int64, ids []int64, action string, schedulable *bool) (*SubsiteBatchUpdateResult, error)
}
