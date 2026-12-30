package service

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
	"golang.org/x/sync/errgroup"
)

var (
	ErrAffiliateProfileNotFound        = infraerrors.NotFound("AFFILIATE_PROFILE_NOT_FOUND", "affiliate profile not found")
	ErrAffiliateCodeInvalid            = infraerrors.BadRequest("AFFILIATE_CODE_INVALID", "invalid affiliate code")
	ErrAffiliateCodeTaken              = infraerrors.Conflict("AFFILIATE_CODE_TAKEN", "affiliate code already in use")
	ErrAffiliateCodeLimit              = infraerrors.BadRequest("AFFILIATE_CODE_LIMIT_REACHED", "custom affiliate code limit reached")
	ErrAffiliateAlreadyBound           = infraerrors.Conflict("AFFILIATE_ALREADY_BOUND", "affiliate inviter already bound")
	ErrAffiliateQuotaEmpty             = infraerrors.BadRequest("AFFILIATE_QUOTA_EMPTY", "no affiliate quota available to transfer")
	ErrAffiliateWalletUnifiedToSubsite = infraerrors.Conflict("AFFILIATE_WALLET_UNIFIED_TO_SUBSITE", "affiliate rebate wallet is unified into your subsite commission wallet")
)

const (
	AffiliateWalletModeAffiliate = "affiliate"
	AffiliateWalletModeSubsite   = "subsite"
)

const (
	affiliateInviteesLimit = 100
	// AffiliateCodeMinLength / AffiliateCodeMaxLength bound both system-generated
	// 12-char codes and admin-customized codes (e.g. "VIP2026").
	AffiliateCodeMinLength = 4
	AffiliateCodeMaxLength = 32
	// MaxUserAffiliateCodes limits the extra custom codes a user may hold.
	// The default code in user_affiliates.aff_code does not count towards it,
	// so a user ends up with at most MaxUserAffiliateCodes+1 usable codes.
	MaxUserAffiliateCodes = 9
)

// UserAffiliateCode is one extra invitation code owned by a user. The default
// code lives in user_affiliates.aff_code and is not represented here.
type UserAffiliateCode struct {
	ID             int64     `json:"id"`
	UserID         int64     `json:"user_id"`
	Code           string    `json:"code"`
	IsCustom       bool      `json:"is_custom"`
	CreatedByAdmin bool      `json:"created_by_admin"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	InviteCount    int       `json:"invite_count"`
	RebateAmount   float64   `json:"rebate_amount"`
	Retired        bool      `json:"retired,omitempty"`
}

// AffiliateCodeStat is the invite count and accrued rebate of one code.
type AffiliateCodeStat struct {
	InviteCount  int
	RebateAmount float64
}

// UserAffiliateCodeQuota reports how many extra codes a user may still create.
type UserAffiliateCodeQuota struct {
	Max   int `json:"max"`
	Used  int `json:"used"`
	Limit int `json:"limit"`
}

// affiliateCodeValidChar accepts uppercase letters, digits, underscore and dash.
// All input passes through strings.ToUpper before validation, so lowercase from
// users is normalized — admins may supply mixed case in their UI.
var affiliateCodeValidChar = func() [256]bool {
	var tbl [256]bool
	for c := byte('A'); c <= 'Z'; c++ {
		tbl[c] = true
	}
	for c := byte('0'); c <= '9'; c++ {
		tbl[c] = true
	}
	tbl['_'] = true
	tbl['-'] = true
	return tbl
}()

// isValidAffiliateCodeFormat validates code format for both binding (user input)
// and admin updates. Caller is expected to upper-case the input first.
func isValidAffiliateCodeFormat(code string) bool {
	if len(code) < AffiliateCodeMinLength || len(code) > AffiliateCodeMaxLength {
		return false
	}
	for i := 0; i < len(code); i++ {
		if !affiliateCodeValidChar[code[i]] {
			return false
		}
	}
	return true
}

type AffiliateSummary struct {
	UserID               int64     `json:"user_id"`
	AffCode              string    `json:"aff_code"`
	AffCodeCustom        bool      `json:"aff_code_custom"`
	AffRebateRatePercent *float64  `json:"aff_rebate_rate_percent,omitempty"`
	InviterID            *int64    `json:"inviter_id,omitempty"`
	AffCount             int       `json:"aff_count"`
	AffQuota             float64   `json:"aff_quota"`
	AffFrozenQuota       float64   `json:"aff_frozen_quota"`
	AffHistoryQuota      float64   `json:"aff_history_quota"`
	AffPendingWithdrawal float64   `json:"aff_pending_withdrawal"`
	AffTotalWithdrawn    float64   `json:"aff_total_withdrawn"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type AffiliateInvitee struct {
	UserID      int64      `json:"user_id"`
	Email       string     `json:"email"`
	Username    string     `json:"username"`
	CreatedAt   *time.Time `json:"created_at,omitempty"`
	TotalRebate float64    `json:"total_rebate"`
}

type AffiliateDetail struct {
	UserID               int64    `json:"user_id"`
	AffCode              string   `json:"aff_code"`
	InviterID            *int64   `json:"inviter_id,omitempty"`
	AffCount             int      `json:"aff_count"`
	AffQuota             float64  `json:"aff_quota"`
	AffFrozenQuota       float64  `json:"aff_frozen_quota"`
	AffHistoryQuota      float64  `json:"aff_history_quota"`
	AffPendingWithdrawal float64  `json:"aff_pending_withdrawal,omitempty"`
	AffTotalWithdrawn    float64  `json:"aff_total_withdrawn,omitempty"`
	PaidWithdrawn        *float64 `json:"paid_withdrawn,omitempty"`
	ClawbackDeducted     *float64 `json:"clawback_deducted,omitempty"`
	// WalletMode indicates whether invite rebates settle into the standalone
	// main-site affiliate wallet ("affiliate") or are unified into the user's
	// active/suspended subsite commission wallet ("subsite").
	WalletMode                   string                         `json:"wallet_mode,omitempty"`
	UnifiedSubsiteID             *int64                         `json:"unified_subsite_id,omitempty"`
	WithdrawalEnabled            *bool                          `json:"withdrawal_enabled,omitempty"`
	MinWithdrawalAmount          *float64                       `json:"min_withdrawal_amount,omitempty"`
	HasWithdrawalHistory         *bool                          `json:"has_withdrawal_history,omitempty"`
	DebtBalance                  *float64                       `json:"debt_balance,omitempty"`
	LegacyPendingWithdrawalCount *int64                         `json:"legacy_pending_withdrawal_count,omitempty"`
	UnifiedWalletSummary         *AffiliateUnifiedWalletSummary `json:"unified_wallet_summary,omitempty"`
	// EffectiveRebateRatePercent 是当前用户作为邀请人时实际生效的返利比例：
	// 优先用户自己的专属比例（aff_rebate_rate_percent），否则回退到全局比例。
	// 用于在用户的 /affiliate 页面直观展示「分享后能拿到多少」。
	EffectiveRebateRatePercent float64            `json:"effective_rebate_rate_percent"`
	Invitees                   []AffiliateInvitee `json:"invitees"`
	AffCodeInviteCount         int                `json:"aff_code_invite_count"`
	AffCodeRebateAmount        float64            `json:"aff_code_rebate_amount"`
	// CustomCodes 是默认码之外、用户自建或管理员代建的邀请码。
	CustomCodes     []UserAffiliateCode    `json:"custom_codes"`
	CustomCodeQuota UserAffiliateCodeQuota `json:"custom_code_quota"`
}

// AffiliateWalletMergeResult describes the outcome of atomically merging an
// active/suspended subsite owner's affiliate quota into their subsite wallet.
type AffiliateWalletMergeResult struct {
	OwnerUserID        int64
	SubsiteID          int64
	MergedAvailable    float64
	MergedFrozen       float64
	MigratedFrozenRows int
	DebtOffset         float64
	BalanceOffset      float64
	Merged             bool
}

// AffiliateBatchWalletMergeResult summarizes a batch idempotent convergence
// across all active/suspended subsite owners with residual affiliate balances.
type AffiliateBatchWalletMergeResult struct {
	ScannedOwners     int
	MergedOwners      int
	TotalMergedAvail  float64
	TotalMergedFrozen float64
	TotalMigratedRows int
	TotalDebtOffset   float64
	BalanceOffsets    map[int64]float64 `json:"-"`
}

// AffiliateSubsiteWalletMerger is an optional AffiliateRepository extension for
// idempotently merging a subsite owner's affiliate wallet into subsite_wallets.
type AffiliateSubsiteWalletMerger interface {
	MergeOwnerAffiliateWalletIntoSubsiteAtomic(ctx context.Context, ownerUserID int64) (*AffiliateWalletMergeResult, error)
	MergeAllActiveSubsiteOwnerAffiliateWallets(ctx context.Context) (*AffiliateBatchWalletMergeResult, error)
}

// SubsiteCommissionSubsiteThawer is an optional SubsiteRepository extension
// allowing per-subsite lazy commission thaw before wallet reads/transfers/withdrawals.
type SubsiteCommissionSubsiteThawer interface {
	ThawDueCommissionsForSubsiteAtomic(ctx context.Context, subsiteID int64, now time.Time, batchLimit int) (*SubsiteThawResult, error)
}

type AffiliateRepository interface {
	EnsureUserAffiliate(ctx context.Context, userID int64) (*AffiliateSummary, error)
	GetAffiliateByCode(ctx context.Context, code string) (*AffiliateSummary, error)
	BindInviter(ctx context.Context, userID, inviterID int64, code string) (bool, error)
	AccrueQuota(ctx context.Context, inviterID, inviteeUserID int64, amount float64, freezeHours int, sourceOrderID *int64) (bool, error)
	GetAccruedRebateFromInvitee(ctx context.Context, inviterID, inviteeUserID int64) (float64, error)
	ThawFrozenQuota(ctx context.Context, userID int64) (float64, error)
	TransferQuotaToBalance(ctx context.Context, userID int64) (float64, float64, error)
	ListInvitees(ctx context.Context, inviterID int64, limit int) ([]AffiliateInvitee, error)

	// 管理端：用户级专属配置
	UpdateUserAffCode(ctx context.Context, userID int64, newCode string) error
	ResetUserAffCode(ctx context.Context, userID int64) (string, error)
	// 用户自定义邀请码（默认码之外的额外码）
	ListUserAffiliateCodes(ctx context.Context, userID int64) ([]UserAffiliateCode, error)
	ListAffiliateCodeStats(ctx context.Context, userID int64) (map[string]AffiliateCodeStat, error)
	CountUserAffiliateCodes(ctx context.Context, userID int64) (int, error)
	CreateUserAffiliateCode(ctx context.Context, userID int64, code string, isCustom, byAdmin bool) (*UserAffiliateCode, error)
	DeleteUserAffiliateCode(ctx context.Context, userID, codeID int64) (bool, error)
	DeleteUserAffiliateCodeByCode(ctx context.Context, userID int64, code string) (bool, error)
	SetUserRebateRate(ctx context.Context, userID int64, ratePercent *float64) error
	BatchSetUserRebateRate(ctx context.Context, userIDs []int64, ratePercent *float64) error
	ListUsersWithCustomSettings(ctx context.Context, filter AffiliateAdminFilter) ([]AffiliateAdminEntry, int64, error)
	ListAffiliateInviteRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateInviteRecord, int64, error)
	ListAffiliateRebateRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateRebateRecord, int64, error)
	ListAffiliateTransferRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateTransferRecord, int64, error)
	GetAffiliateUserOverview(ctx context.Context, userID int64) (*AffiliateUserOverview, error)
}

// AffiliateAdminFilter 列表筛选条件
type AffiliateAdminFilter struct {
	Search   string
	Page     int
	PageSize int
}

// AffiliateAdminEntry 专属用户列表条目
type AffiliateAdminEntry struct {
	UserID               int64    `json:"user_id"`
	Email                string   `json:"email"`
	Username             string   `json:"username"`
	AffCode              string   `json:"aff_code"`
	AffCodeCustom        bool     `json:"aff_code_custom"`
	AffRebateRatePercent *float64 `json:"aff_rebate_rate_percent,omitempty"`
	AffCount             int      `json:"aff_count"`
}

type AffiliateRecordFilter struct {
	Search       string
	Action       string
	SourceType   string
	Status       string
	Page         int
	PageSize     int
	StartAt      *time.Time
	EndAt        *time.Time
	EndExclusive bool
	SortBy       string
	SortDesc     bool
}

type AffiliateInviteRecord struct {
	InviterID       int64     `json:"inviter_id"`
	InviterEmail    string    `json:"inviter_email"`
	InviterUsername string    `json:"inviter_username"`
	InviteeID       int64     `json:"invitee_id"`
	InviteeEmail    string    `json:"invitee_email"`
	InviteeUsername string    `json:"invitee_username"`
	AffCode         string    `json:"aff_code"`
	TotalRebate     float64   `json:"total_rebate"`
	CreatedAt       time.Time `json:"created_at"`
}

type AffiliateRebateRecord struct {
	ID                       int64      `json:"id"`
	Action                   string     `json:"action"`
	SourceType               string     `json:"source_type"`
	Status                   string     `json:"status"`
	FrozenUntil              *time.Time `json:"frozen_until,omitempty"`
	SubsiteID                *int64     `json:"subsite_id,omitempty"`
	PlatformAmount           float64    `json:"platform_amount"`
	SubsiteOwnerExcessAmount float64    `json:"subsite_owner_excess_amount"`
	OrderID                  int64      `json:"order_id"`
	OutTradeNo               string     `json:"out_trade_no"`
	InviterID                int64      `json:"inviter_id"`
	InviterEmail             string     `json:"inviter_email"`
	InviterUsername          string     `json:"inviter_username"`
	InviteeID                int64      `json:"invitee_id"`
	InviteeEmail             string     `json:"invitee_email"`
	InviteeUsername          string     `json:"invitee_username"`
	OrderAmount              float64    `json:"order_amount"`
	PayAmount                float64    `json:"pay_amount"`
	RebateAmount             float64    `json:"rebate_amount"`
	PaymentType              string     `json:"payment_type"`
	OrderStatus              string     `json:"order_status"`
	CreatedAt                time.Time  `json:"created_at"`
}

type AffiliateTransferRecord struct {
	LedgerID            int64     `json:"ledger_id"`
	UserID              int64     `json:"user_id"`
	UserEmail           string    `json:"user_email"`
	Username            string    `json:"username"`
	Amount              float64   `json:"amount"`
	BalanceAfter        *float64  `json:"balance_after,omitempty"`
	AvailableQuotaAfter *float64  `json:"available_quota_after,omitempty"`
	FrozenQuotaAfter    *float64  `json:"frozen_quota_after,omitempty"`
	HistoryQuotaAfter   *float64  `json:"history_quota_after,omitempty"`
	SnapshotAvailable   bool      `json:"snapshot_available"`
	CurrentBalance      float64   `json:"-"`
	RemainingQuota      float64   `json:"-"`
	FrozenQuota         float64   `json:"-"`
	HistoryQuota        float64   `json:"-"`
	CreatedAt           time.Time `json:"created_at"`
}

type AffiliateUserOverview struct {
	UserID              int64   `json:"user_id"`
	Email               string  `json:"email"`
	Username            string  `json:"username"`
	AffCode             string  `json:"aff_code"`
	RebateRatePercent   float64 `json:"rebate_rate_percent"`
	RebateRateCustom    bool    `json:"-"`
	InvitedCount        int     `json:"invited_count"`
	RebatedInviteeCount int     `json:"rebated_invitee_count"`
	AvailableQuota      float64 `json:"available_quota"`
	HistoryQuota        float64 `json:"history_quota"`
	AffCodeInviteCount  int     `json:"aff_code_invite_count"`
	AffCodeRebateAmount float64 `json:"aff_code_rebate_amount"`
	// CustomCodes 是默认码之外、用户自建或管理员代建的邀请码。
	CustomCodes     []UserAffiliateCode    `json:"custom_codes"`
	CustomCodeQuota UserAffiliateCodeQuota `json:"custom_code_quota"`
}

type AffiliateService struct {
	repo                   AffiliateRepository
	settingService         *SettingService
	authCacheInvalidator   APIKeyAuthCacheInvalidator
	billingCacheService    *BillingCacheService
	subsiteService         *SubsiteService
	onUserBalanceChangedMu sync.RWMutex
	onUserBalanceChanged   func(userID int64)
}

// SetOnUserBalanceChanged registers a non-blocking callback invoked whenever
// affiliate accruals, reversals, or quota transfers mutate an inviter's or
// subsite owner's balance/quota so process-local /api/v1/auth/me caches refresh immediately.
func (s *AffiliateService) SetOnUserBalanceChanged(fn func(userID int64)) {
	if s == nil {
		return
	}
	s.onUserBalanceChangedMu.Lock()
	s.onUserBalanceChanged = fn
	s.onUserBalanceChangedMu.Unlock()
}

// SetSubsiteService attaches SubsiteService for anti-arbitrage mutual exclusion
// (suppressing recharge affiliate rebates when a subsite is in spread_only mode).
func (s *AffiliateService) SetSubsiteService(subsiteService *SubsiteService) {
	if s == nil {
		return
	}
	s.subsiteService = subsiteService
}

// affiliateUserSettingsAtomic is implemented by the SQL repository so the
// admin's two optional settings are committed together. The fallback keeps
// lightweight test repositories compatible while production uses one tx.
type affiliateUserSettingsAtomic interface {
	UpdateUserSettings(ctx context.Context, userID int64, affCode *string, ratePercent *float64, clearRate bool) error
	ClearUserSettings(ctx context.Context, userID int64) error
}

type affiliateBatchRateCounter interface {
	BatchSetUserRebateRateCount(ctx context.Context, userIDs []int64, ratePercent *float64) (int, error)
}

func NewAffiliateService(repo AffiliateRepository, settingService *SettingService, authCacheInvalidator APIKeyAuthCacheInvalidator, billingCacheService *BillingCacheService) *AffiliateService {
	return &AffiliateService{
		repo:                 repo,
		settingService:       settingService,
		authCacheInvalidator: authCacheInvalidator,
		billingCacheService:  billingCacheService,
	}
}

// IsEnabled reports whether the affiliate (邀请返利) feature is turned on.
func (s *AffiliateService) IsEnabled(ctx context.Context) bool {
	if s == nil || s.settingService == nil {
		return AffiliateEnabledDefault
	}
	return s.settingService.IsAffiliateEnabled(ctx)
}

func (s *AffiliateService) EnsureUserAffiliate(ctx context.Context, userID int64) (*AffiliateSummary, error) {
	if userID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_USER", "invalid user")
	}
	if s == nil || s.repo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.EnsureUserAffiliate(ctx, userID)
}

func (s *AffiliateService) syncBalanceDebtOffsetPostCommit(ctx context.Context, userID int64, eventTag string, balanceOffset float64) {
	if s == nil || userID <= 0 || balanceOffset <= 0 {
		return
	}
	syncCommittedLiveBalanceAdjustment(
		s.billingCacheService,
		userID,
		newLiveBalanceAdjustmentEventID(eventTag),
		balanceOffset,
	)
	detachCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(detachCtx, userID)
	}
	s.invalidateAffiliateCaches(detachCtx, userID)
}

// MergeOwnerAffiliateWallet idempotently merges an active/suspended subsite
// owner's residual affiliate balances into their unified subsite commission wallet.
func (s *AffiliateService) MergeOwnerAffiliateWallet(ctx context.Context, ownerUserID int64) (*AffiliateWalletMergeResult, error) {
	if s == nil || s.repo == nil || ownerUserID <= 0 {
		return &AffiliateWalletMergeResult{OwnerUserID: ownerUserID}, nil
	}
	merger, ok := s.repo.(AffiliateSubsiteWalletMerger)
	if !ok || merger == nil {
		return &AffiliateWalletMergeResult{OwnerUserID: ownerUserID}, nil
	}
	res, err := merger.MergeOwnerAffiliateWalletIntoSubsiteAtomic(ctx, ownerUserID)
	if err != nil {
		return nil, err
	}
	if res != nil && res.BalanceOffset > 0 {
		s.syncBalanceDebtOffsetPostCommit(ctx, ownerUserID, "affiliate-merge-debt-offset", res.BalanceOffset)
	}
	return res, nil
}

// MergeAllActiveSubsiteOwnerAffiliateWallets batch-merges residual affiliate
// balances for active/suspended subsite owners in independent short transactions.
func (s *AffiliateService) MergeAllActiveSubsiteOwnerAffiliateWallets(ctx context.Context) (*AffiliateBatchWalletMergeResult, error) {
	if s == nil || s.repo == nil {
		return &AffiliateBatchWalletMergeResult{}, nil
	}
	merger, ok := s.repo.(AffiliateSubsiteWalletMerger)
	if !ok || merger == nil {
		return &AffiliateBatchWalletMergeResult{}, nil
	}
	batch, err := merger.MergeAllActiveSubsiteOwnerAffiliateWallets(ctx)
	if batch != nil && len(batch.BalanceOffsets) > 0 {
		for uid, offset := range batch.BalanceOffsets {
			if uid > 0 && offset > 0 {
				s.syncBalanceDebtOffsetPostCommit(ctx, uid, "affiliate-batch-merge-debt-offset", offset)
			}
		}
	}
	return batch, err
}

func (s *AffiliateService) GetAffiliateDetail(ctx context.Context, userID int64) (*AffiliateDetail, error) {
	// Detect subsite end-users (active subsite host context OR bound to a subsite)
	// upfront to preserve strict white-label isolation and skip main-site owner
	// wallet unification / withdrawal fields. Fail closed if subsite membership
	// cannot be resolved so transient store failures never leak main-site fields.
	isSubsiteEndUser := false
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.ID > 0 {
		isSubsiteEndUser = true
	} else if s != nil && s.subsiteService != nil {
		subID, subErr := s.subsiteService.GetUserSubsiteIDCached(ctx, userID)
		if subErr != nil {
			return nil, ErrServiceUnavailable.WithCause(subErr)
		}
		if subID != nil && *subID > 0 {
			isSubsiteEndUser = true
		}
	}

	var unifiedSubsiteID int64
	if !isSubsiteEndUser && s != nil && s.subsiteService != nil && s.subsiteService.Repository() != nil {
		// Lightweight read-only ownership check FIRST so normal main-site users
		// never open a write tx + advisory lock on the read hot path.
		if sub, subErr := s.subsiteService.Repository().GetSubsiteByOwnerUserID(ctx, userID); subErr == nil && sub != nil &&
			(sub.Status == SubsiteStatusActive || sub.Status == SubsiteStatusSuspended) {
			unifiedSubsiteID = sub.ID
		}
	}

	summary, err := s.EnsureUserAffiliate(ctx, userID)
	if err != nil {
		return nil, err
	}

	if s != nil && s.repo != nil {
		if unifiedSubsiteID > 0 {
			// Only open the write merge tx + advisory lock when residual balance exists.
			if summary.AffQuota > 0 || summary.AffFrozenQuota > 0 {
				if mergeRes, mErr := s.MergeOwnerAffiliateWallet(ctx, userID); mErr == nil && mergeRes != nil && mergeRes.Merged {
					if refreshed, rErr := s.EnsureUserAffiliate(ctx, userID); rErr == nil && refreshed != nil {
						summary = refreshed
					}
				}
			}
			// Best-effort lazy thaw on the unified subsite commission wallet.
			if s.subsiteService != nil && s.subsiteService.Repository() != nil {
				if thawer, ok := s.subsiteService.Repository().(SubsiteCommissionSubsiteThawer); ok && thawer != nil {
					_, _ = thawer.ThawDueCommissionsForSubsiteAtomic(ctx, unifiedSubsiteID, time.Now().UTC(), 200)
				}
			}
		} else if summary.AffFrozenQuota > 0 {
			// Lazy thaw: move any matured frozen quota to available before reading
			// (only open write tx when frozen quota > 0).
			if thawed, tErr := s.repo.ThawFrozenQuota(ctx, userID); tErr == nil && thawed > 0 {
				if refreshed, rErr := s.EnsureUserAffiliate(ctx, userID); rErr == nil && refreshed != nil {
					summary = refreshed
				}
			}
		}
	}

	invitees, err := s.listInvitees(ctx, userID)
	if err != nil {
		return nil, err
	}
	customCodes, quota, err := s.ListUserAffiliateCodes(ctx, userID)
	if err != nil {
		return nil, err
	}
	defCount, defRebate, customCodes := s.attachAffiliateCodeStats(ctx, userID, summary.AffCode, customCodes)
	effectiveRate, err := s.resolveEffectiveRebateRatePercentForUser(ctx, summary)
	if err != nil {
		return nil, err
	}
	walletMode := ""
	var unifiedSubsiteIDPtr *int64
	var pendingWithdrawal, totalWithdrawn float64
	var (
		withdrawalEnabledPtr            *bool
		minWithdrawalAmountPtr          *float64
		hasWithdrawalHistoryPtr         *bool
		debtBalancePtr                  *float64
		paidWithdrawnPtr                *float64
		clawbackDeductedPtr             *float64
		legacyPendingWithdrawalCountPtr *int64
		unifiedWalletSummary            *AffiliateUnifiedWalletSummary
	)
	if !isSubsiteEndUser {
		walletMode = AffiliateWalletModeAffiliate
		pendingWithdrawal = summary.AffPendingWithdrawal
		totalWithdrawn = summary.AffTotalWithdrawn
		if unifiedSubsiteID > 0 {
			walletMode = AffiliateWalletModeSubsite
			idCopy := unifiedSubsiteID
			unifiedSubsiteIDPtr = &idCopy
		}
		withdrawalEnabled := AffiliateWithdrawalEnabledDefault
		minWithdrawalAmount := AffiliateMinWithdrawalAmountDefault
		if s != nil && s.settingService != nil {
			withdrawalEnabled = s.settingService.IsAffiliateWithdrawalEnabled(ctx)
			minWithdrawalAmount = s.settingService.GetAffiliateMinWithdrawalAmount(ctx)
		}
		withdrawalEnabledPtr = &withdrawalEnabled
		minWithdrawalAmountPtr = &minWithdrawalAmount

		hasHistory := false
		var debtBal float64
		paidWithdrawn := totalWithdrawn
		var clawbackDeducted float64
		var legacyPending int64
		if s != nil && s.subsiteService != nil && s.subsiteService.Repository() != nil {
			if pRepo, ok := s.subsiteService.Repository().(PayoutWithdrawalRepository); ok && pRepo != nil {
				if snap, sErr := pRepo.GetAffiliateWithdrawalSnapshot(ctx, userID, unifiedSubsiteID); sErr == nil && snap != nil {
					hasHistory = snap.HasWithdrawalHistory
					debtBal = snap.DebtBalance
					paidWithdrawn = snap.PaidWithdrawn
					clawbackDeducted = snap.ClawbackDeducted
					legacyPending = snap.LegacyPendingWithdrawalCount
					if walletMode == AffiliateWalletModeSubsite {
						unifiedWalletSummary = snap.UnifiedWalletSummary
					}
				}
			}
		}
		hasWithdrawalHistoryPtr = &hasHistory
		debtBalancePtr = &debtBal
		paidWithdrawnPtr = &paidWithdrawn
		clawbackDeductedPtr = &clawbackDeducted
		legacyPendingWithdrawalCountPtr = &legacyPending
	}
	return &AffiliateDetail{
		UserID:                       summary.UserID,
		AffCode:                      summary.AffCode,
		InviterID:                    summary.InviterID,
		AffCount:                     summary.AffCount,
		AffQuota:                     summary.AffQuota,
		AffFrozenQuota:               summary.AffFrozenQuota,
		AffPendingWithdrawal:         pendingWithdrawal,
		AffTotalWithdrawn:            totalWithdrawn,
		PaidWithdrawn:                paidWithdrawnPtr,
		ClawbackDeducted:             clawbackDeductedPtr,
		AffHistoryQuota:              summary.AffHistoryQuota,
		WalletMode:                   walletMode,
		UnifiedSubsiteID:             unifiedSubsiteIDPtr,
		WithdrawalEnabled:            withdrawalEnabledPtr,
		MinWithdrawalAmount:          minWithdrawalAmountPtr,
		HasWithdrawalHistory:         hasWithdrawalHistoryPtr,
		DebtBalance:                  debtBalancePtr,
		LegacyPendingWithdrawalCount: legacyPendingWithdrawalCountPtr,
		UnifiedWalletSummary:         unifiedWalletSummary,
		EffectiveRebateRatePercent:   effectiveRate,
		Invitees:                     invitees,
		AffCodeInviteCount:           defCount,
		AffCodeRebateAmount:          defRebate,
		CustomCodes:                  customCodes,
		CustomCodeQuota:              quota,
	}, nil
}

func (s *AffiliateService) BindInviterByCode(ctx context.Context, userID int64, rawCode string) error {
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	if code == "" {
		return nil
	}
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	// 总开关关闭时，注册阶段静默忽略 aff 参数（不报错，避免阻断注册流程）
	if !s.IsEnabled(ctx) {
		return nil
	}
	// 分站关闭邀请返利时，静默忽略显式下游 aff 参数（交由分站归属流程回退绑定站长，不阻断注册）
	if s.subsiteService != nil && s.subsiteService.Repository() != nil {
		inviteeSubID, subErr := s.subsiteService.GetUserSubsiteIDCached(ctx, userID)
		if subErr != nil {
			return subErr
		}
		if inviteeSubID != nil && *inviteeSubID > 0 {
			sub, getSubErr := s.subsiteService.Repository().GetSubsiteByID(ctx, *inviteeSubID)
			if getSubErr != nil && !errors.Is(getSubErr, ErrSubsiteNotFound) {
				return getSubErr
			}
			if sub != nil && sub.Status != SubsiteStatusClosed && !sub.IsInviteRebateEnabled() {
				return nil
			}
		}
	}
	if !isValidAffiliateCodeFormat(code) {
		return ErrAffiliateCodeInvalid
	}

	selfSummary, err := s.repo.EnsureUserAffiliate(ctx, userID)
	if err != nil {
		return err
	}
	if selfSummary.InviterID != nil {
		return nil
	}

	inviterSummary, err := s.repo.GetAffiliateByCode(ctx, code)
	if err != nil {
		if errors.Is(err, ErrAffiliateProfileNotFound) {
			return ErrAffiliateCodeInvalid
		}
		return err
	}
	if inviterSummary == nil || inviterSummary.UserID <= 0 {
		return ErrAffiliateCodeInvalid
	}
	if err := s.validateInviterBinding(ctx, userID, inviterSummary.UserID); err != nil {
		return err
	}

	bound, err := s.repo.BindInviter(ctx, userID, inviterSummary.UserID, code)
	if err != nil {
		return err
	}
	// 同一个用户并发重复提交同一个码：库内 WHERE inviter_id IS NULL 只让一行成功。
	// 失败的那次不再报冲突，也不再加邀请人数。
	if !bound {
		return nil
	}
	return nil
}

// ResolveAffiliateInviterIDByCode resolves a valid affiliate code to its owner user ID.
// Returns (0, nil) when the code is empty, malformed, or does not match any user.
func (s *AffiliateService) ResolveAffiliateInviterIDByCode(ctx context.Context, rawCode string) (int64, error) {
	if s == nil || s.repo == nil {
		return 0, nil
	}
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	if code == "" || !isValidAffiliateCodeFormat(code) {
		return 0, nil
	}
	summary, err := s.repo.GetAffiliateByCode(ctx, code)
	if err != nil {
		if errors.Is(err, ErrAffiliateProfileNotFound) {
			return 0, nil
		}
		return 0, err
	}
	if summary == nil || summary.UserID <= 0 {
		return 0, nil
	}
	return summary.UserID, nil
}

// BindInviterIfEmpty atomically binds inviterID for userID only if the user has
// no existing inviter. Used by subsite registration attribution so new subsite
// users are locked to the subsite owner without ever stealing existing users.
func (s *AffiliateService) BindInviterIfEmpty(ctx context.Context, userID, inviterID int64) (bool, error) {
	if s == nil || s.repo == nil || userID <= 0 || inviterID <= 0 {
		return false, nil
	}
	if userID == inviterID {
		return false, ErrSubsiteAffiliateCycle
	}
	selfSummary, err := s.repo.EnsureUserAffiliate(ctx, userID)
	if err != nil {
		return false, err
	}
	if selfSummary != nil && selfSummary.InviterID != nil {
		return false, nil
	}
	if err := s.validateInviterBinding(ctx, userID, inviterID); err != nil {
		return false, err
	}
	inviterSummary, err := s.repo.EnsureUserAffiliate(ctx, inviterID)
	if err != nil {
		return false, err
	}
	if inviterSummary == nil || strings.TrimSpace(inviterSummary.AffCode) == "" {
		return false, nil
	}
	return s.repo.BindInviter(ctx, userID, inviterID, inviterSummary.AffCode)
}

const affiliateMaxCycleHops = 16

// validateInviterBinding enforces anti-abuse invariants before binding inviterID -> inviteeUserID:
//  1. Self-invite, mutual invites, and multi-hop cycles (up to 16 hops) return ErrSubsiteAffiliateCycle.
//  2. Main-site users cannot bind a subsite-scoped inviter, and subsite users can only bind an
//     inviter belonging to the same subsite or that subsite's owner.
func (s *AffiliateService) validateInviterBinding(ctx context.Context, inviteeUserID, inviterID int64) error {
	if inviteeUserID <= 0 || inviterID <= 0 {
		return ErrAffiliateCodeInvalid
	}
	if inviteeUserID == inviterID {
		return ErrSubsiteAffiliateCycle
	}

	cur := inviterID
	visited := make(map[int64]struct{}, affiliateMaxCycleHops)
	visited[cur] = struct{}{}
	for hop := 0; hop < affiliateMaxCycleHops; hop++ {
		summary, err := s.repo.EnsureUserAffiliate(ctx, cur)
		if err != nil {
			if errors.Is(err, ErrAffiliateProfileNotFound) {
				break
			}
			return err
		}
		if summary == nil || summary.InviterID == nil || *summary.InviterID <= 0 {
			break
		}
		next := *summary.InviterID
		if next == inviteeUserID {
			return ErrSubsiteAffiliateCycle
		}
		if _, seen := visited[next]; seen {
			return ErrSubsiteAffiliateCycle
		}
		visited[next] = struct{}{}
		cur = next
	}

	if s.subsiteService != nil && s.subsiteService.Repository() != nil {
		inviteeSubID, err := s.subsiteService.GetUserSubsiteIDCached(ctx, inviteeUserID)
		if err != nil {
			return err
		}
		inviterSubID, err := s.subsiteService.GetUserSubsiteIDCached(ctx, inviterID)
		if err != nil {
			return err
		}
		if inviteeSubID == nil || *inviteeSubID <= 0 {
			if inviterSubID != nil && *inviterSubID > 0 {
				return ErrSubsiteUserNotMember
			}
			return nil
		}
		sub, err := s.subsiteService.Repository().GetSubsiteByID(ctx, *inviteeSubID)
		if err != nil {
			if errors.Is(err, ErrSubsiteNotFound) {
				return ErrSubsiteUserNotMember
			}
			return err
		}
		if sub != nil && sub.Status != SubsiteStatusClosed {
			sameSubsite := inviterSubID != nil && *inviterSubID == sub.ID
			isSubsiteOwner := inviterID == sub.OwnerUserID
			if !sameSubsite && !isSubsiteOwner {
				return ErrSubsiteUserNotMember
			}
		}
	}
	return nil
}

// AffiliateRebateReversalDetail reports the breakdown of a single order rebate
// clawback across affiliate frozen quota, available quota, inviter balance, and
// any proportional refund back to a subsite owner's commission/balance.
type AffiliateRebateReversalDetail struct {
	InviterID                int64
	SubsiteID                *int64
	OwnerUserID              int64
	Accrued                  float64
	AlreadyReversed          float64
	TotalReversed            float64
	QuotaDeducted            float64
	FrozenDeducted           float64
	BalanceDeducted          float64
	OwnerCommissionRefunded  float64
	OwnerBalanceRefunded     float64
	ExtraOwnerBalanceRefunds []AffiliateOwnerBalanceRefund
}

// AffiliateSubsiteSplitAccrualInput carries split-funded accrual inputs when an
// invitee belongs to an active subsite with custom invite rebate rates.
type AffiliateSubsiteSplitAccrualInput struct {
	InviterID             int64
	InviteeUserID         int64
	SubsiteID             int64
	OwnerUserID           int64
	PlatformAmount        decimal.Decimal
	OwnerExcessAmount     decimal.Decimal
	EffectiveRatePercent  float64
	BaselineRatePercent   float64
	FreezeHours           int
	SourceOrderID         *int64
	PerInviteeCap         float64
	InsufficientFundsNote string
}

// AffiliateSubsiteSplitAccrualResult reports what was actually committed inside
// AccrueSubsiteSplitQuotaWithCap so the caller can synchronize owner live balance
// and caches after transaction commit.
type AffiliateSubsiteSplitAccrualResult struct {
	TotalAccrued            float64
	PlatformAmount          float64
	OwnerExcessAmount       float64
	OwnerCommissionDeducted float64
	OwnerBalanceDeducted    float64
	OwnerInsufficientFunds  bool
}

// AffiliateRebateAccrualDetail captures both the accrued total and any post-commit
// subsite owner balance deduction that requires live-balance/cache sync after Commit.
type AffiliateRebateAccrualDetail struct {
	TotalAccrued            float64
	SubsiteID               *int64
	OwnerUserID             int64
	OwnerCommissionDeducted float64
	OwnerBalanceDeducted    float64
	OwnerInsufficientFunds  bool
}

type affiliateSubsiteSplitAccruer interface {
	AccrueSubsiteSplitQuotaWithCap(ctx context.Context, input AffiliateSubsiteSplitAccrualInput) (AffiliateSubsiteSplitAccrualResult, error)
}

const (
	SubsiteOwnerRebateSourceRedeemCode      = "redeem_code"
	SubsiteOwnerRebateSourceSubUserTransfer = "sub_user_transfer"
)

// SubsiteOwnerOfflineRebateInput carries inputs for Option A: subsite owner
// invite rebate accrued on offline customer funding in hybrid mode
// (balance-funded redeem codes and balance/commission-funded sub-user transfers).
type SubsiteOwnerOfflineRebateInput struct {
	SubsiteID     int64
	OwnerUserID   int64
	TargetUserID  int64
	FundingSource string
	SourceType    string
	SourceRefID   string
	Principal     decimal.Decimal
}

// SubsiteOwnerOfflineRebateResult reports the outcome of an Option A accrual.
type SubsiteOwnerOfflineRebateResult struct {
	Applied           bool
	RebatedPrincipal  float64
	RebateAmount      float64
	RatePercent       float64
	Frozen            bool
	AffiliateLedgerID int64
}

// AffiliateSubsiteOwnerOfflineRebateRepoInput is the normalized repository input
// for atomic Option A accrual with all anti-arbitrage locks enforced in PG.
type AffiliateSubsiteOwnerOfflineRebateRepoInput struct {
	SubsiteID     int64
	OwnerUserID   int64
	TargetUserID  int64
	FundingSource string
	SourceType    string
	SourceRefID   string
	Principal     decimal.Decimal
	RatePercent   float64
	FreezeHours   int
	PerInviteeCap float64
}

type affiliateSubsiteOwnerOfflineAccruer interface {
	AccrueSubsiteOwnerOfflineRebate(ctx context.Context, input AffiliateSubsiteOwnerOfflineRebateRepoInput) (SubsiteOwnerOfflineRebateResult, error)
}

// affiliateRebateReverser is the optional repository capability used by
// refunds to claw back a rebate. Repositories without it are a no-op.
type affiliateRebateReverser interface {
	ReverseQuotaForOrder(ctx context.Context, sourceOrderID int64, ratio float64) (float64, error)
}

// affiliateRebateDetailedReverser extends affiliateRebateReverser with inviter
// and balance-deduction breakdown so the service can synchronize live balance
// caches and auth caches when the clawback hits users.balance.
type affiliateRebateDetailedReverser interface {
	ReverseQuotaForOrderDetailed(ctx context.Context, sourceOrderID int64, ratio float64) (AffiliateRebateReversalDetail, error)
}

// affiliateQuotaCappedAccruer is implemented by the SQL repository so the
// per-invitee rebate cap is enforced inside the same transaction under the
// inviter's row lock, preventing concurrent orders from overshooting the cap.
type affiliateQuotaCappedAccruer interface {
	AccrueQuotaWithCap(ctx context.Context, inviterID, inviteeUserID int64, amount float64, freezeHours int, sourceOrderID *int64, perInviteeCap float64) (float64, error)
}

// ReverseInviteRebateForOrder reverses the rebate accrued for a refunded order.
// Reversals always run even if new affiliate accruals are currently disabled,
// because previously accrued rebates from a refunded order must still be
// clawed back.
func (s *AffiliateService) ReverseInviteRebateForOrder(ctx context.Context, sourceOrderID int64, ratio float64) (float64, error) {
	detail, err := s.ReverseInviteRebateForOrderDetailed(ctx, sourceOrderID, ratio)
	if err != nil {
		return 0, err
	}
	return detail.TotalReversed, nil
}

// ReverseInviteRebateForOrderDetailed reverses the rebate accrued for a refunded
// order and synchronizes inviter live balance + auth caches whenever the
// clawback had to deduct from users.balance (e.g. after transfer to balance).
func (s *AffiliateService) ReverseInviteRebateForOrderDetailed(ctx context.Context, sourceOrderID int64, ratio float64) (AffiliateRebateReversalDetail, error) {
	if s == nil || s.repo == nil || sourceOrderID <= 0 || ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return AffiliateRebateReversalDetail{}, nil
	}
	if ratio > 1 {
		ratio = 1
	}
	if detailed, ok := s.repo.(affiliateRebateDetailedReverser); ok {
		detail, err := detailed.ReverseQuotaForOrderDetailed(ctx, sourceOrderID, ratio)
		if err != nil {
			return AffiliateRebateReversalDetail{}, err
		}
		if detail.InviterID > 0 && detail.BalanceDeducted > 0 {
			syncCommittedLiveBalanceAdjustment(
				s.billingCacheService,
				detail.InviterID,
				newLiveBalanceAdjustmentEventID("affiliate-refund-reversal"),
				-detail.BalanceDeducted,
			)
			cacheCtx, cancel := detachPaymentMoneyContext(ctx, liveBalanceAdjustmentTimeout)
			s.invalidateAffiliateCaches(cacheCtx, detail.InviterID)
			cancel()
		}
		if detail.OwnerUserID > 0 && detail.OwnerBalanceRefunded > 0 {
			syncCommittedLiveBalanceAdjustment(
				s.billingCacheService,
				detail.OwnerUserID,
				newLiveBalanceAdjustmentEventID("affiliate-owner-rebate-reversal"),
				detail.OwnerBalanceRefunded,
			)
			cacheCtx, cancel := detachPaymentMoneyContext(ctx, liveBalanceAdjustmentTimeout)
			s.invalidateAffiliateCaches(cacheCtx, detail.OwnerUserID)
			cancel()
		}
		return detail, nil
	}
	reverser, ok := s.repo.(affiliateRebateReverser)
	if !ok {
		return AffiliateRebateReversalDetail{}, nil
	}
	reversed, err := reverser.ReverseQuotaForOrder(ctx, sourceOrderID, ratio)
	if err != nil {
		return AffiliateRebateReversalDetail{}, err
	}
	return AffiliateRebateReversalDetail{TotalReversed: reversed}, nil
}

func (s *AffiliateService) AccrueInviteRebate(ctx context.Context, inviteeUserID int64, baseRechargeAmount float64) (float64, error) {
	return s.AccrueInviteRebateForOrder(ctx, inviteeUserID, baseRechargeAmount, nil)
}

func (s *AffiliateService) AccrueInviteRebateForOrder(ctx context.Context, inviteeUserID int64, baseRechargeAmount float64, sourceOrderID *int64) (float64, error) {
	detail, err := s.AccrueInviteRebateForOrderDetailed(ctx, inviteeUserID, baseRechargeAmount, sourceOrderID)
	if err != nil {
		return 0, err
	}
	return detail.TotalAccrued, nil
}

// NotifyCommittedRebateAccrual synchronizes owner live balance and auth caches
// after an outer transaction wrapping AccrueInviteRebateForOrderDetailed commits.
func (s *AffiliateService) NotifyCommittedRebateAccrual(ctx context.Context, detail AffiliateRebateAccrualDetail) {
	if s == nil {
		return
	}
	if detail.OwnerUserID > 0 && detail.OwnerBalanceDeducted > 0 {
		syncCommittedLiveBalanceAdjustment(
			s.billingCacheService,
			detail.OwnerUserID,
			newLiveBalanceAdjustmentEventID("affiliate-owner-rebate-excess"),
			-detail.OwnerBalanceDeducted,
		)
		cacheCtx, cancel := detachPaymentMoneyContext(ctx, liveBalanceAdjustmentTimeout)
		s.invalidateAffiliateCaches(cacheCtx, detail.OwnerUserID)
		cancel()
	}
}

func (s *AffiliateService) AccrueInviteRebateForOrderDetailed(ctx context.Context, inviteeUserID int64, baseRechargeAmount float64, sourceOrderID *int64) (AffiliateRebateAccrualDetail, error) {
	if s == nil || s.repo == nil {
		return AffiliateRebateAccrualDetail{}, nil
	}
	if inviteeUserID <= 0 || baseRechargeAmount <= 0 || math.IsNaN(baseRechargeAmount) || math.IsInf(baseRechargeAmount, 0) {
		return AffiliateRebateAccrualDetail{}, nil
	}
	// 总开关关闭时，新充值不再产生返利
	if !s.IsEnabled(ctx) {
		return AffiliateRebateAccrualDetail{}, nil
	}

	inviteeSummary, err := s.repo.EnsureUserAffiliate(ctx, inviteeUserID)
	if err != nil {
		return AffiliateRebateAccrualDetail{}, err
	}
	if inviteeSummary == nil || inviteeSummary.InviterID == nil || *inviteeSummary.InviterID <= 0 {
		return AffiliateRebateAccrualDetail{}, nil
	}
	// Prevent self-accrual even on corrupt/legacy rows.
	if *inviteeSummary.InviterID == inviteeUserID {
		return AffiliateRebateAccrualDetail{}, nil
	}

	// 加载邀请人 profile
	inviterSummary, err := s.repo.EnsureUserAffiliate(ctx, *inviteeSummary.InviterID)
	if err != nil {
		return AffiliateRebateAccrualDetail{}, err
	}
	if inviterSummary == nil {
		return AffiliateRebateAccrualDetail{}, nil
	}
	// 有效期检查：超过返利有效期后不再产生返利
	if s.settingService != nil {
		if durationDays := s.settingService.GetAffiliateRebateDurationDays(ctx); durationDays > 0 {
			if time.Now().After(inviteeSummary.CreatedAt.AddDate(0, 0, durationDays)) {
				return AffiliateRebateAccrualDetail{}, nil
			}
		}
	}

	var perInviteeCap float64
	var freezeHours int
	if s.settingService != nil {
		perInviteeCap = s.settingService.GetAffiliateRebatePerInviteeCap(ctx)
		freezeHours = s.settingService.GetAffiliateRebateFreezeHours(ctx)
	}

	// Subsite split-funded path when invitee belongs to an active/non-closed subsite.
	if s.subsiteService != nil && s.subsiteService.Repository() != nil {
		inviteeSubID, subErr := s.subsiteService.GetUserSubsiteIDCached(ctx, inviteeUserID)
		if subErr != nil {
			return AffiliateRebateAccrualDetail{}, subErr
		}
		if inviteeSubID != nil && *inviteeSubID > 0 {
			sub, getSubErr := s.subsiteService.Repository().GetSubsiteByID(ctx, *inviteeSubID)
			if getSubErr != nil && !errors.Is(getSubErr, ErrSubsiteNotFound) {
				return AffiliateRebateAccrualDetail{}, getSubErr
			}
			if sub != nil && sub.Status != SubsiteStatusClosed {
				isSubsiteOwnerInviter := *inviteeSummary.InviterID == sub.OwnerUserID
				if isSubsiteAdminSpreadOnly(sub) {
					return AffiliateRebateAccrualDetail{}, nil
				}
				if !isSubsiteOwnerInviter && !sub.IsInviteRebateEnabled() {
					return AffiliateRebateAccrualDetail{}, nil
				}
				baselineRate := clampAffiliateRebateRate(s.globalRebateRatePercent(ctx))
				baseDec := decimal.NewFromFloat(baseRechargeAmount)
				hundred := decimal.NewFromInt(100)
				baseRateDec := decimal.NewFromFloat(baselineRate)

				var platRateDec, excessRateDec decimal.Decimal
				var effectiveCreditRate float64
				if isSubsiteOwnerInviter {
					// Subsite owners always earn the pure platform-funded baseline rate on
					// their own direct invitees, regardless of their subsite's downstream
					// invite switch, unified rate (higher or lower), or per-user overrides,
					// and never self-fund owner excess from their own wallet/balance.
					platRateDec = baseRateDec
					excessRateDec = decimal.Zero
					effectiveCreditRate = baselineRate
				} else {
					effectiveRate := baselineRate
					// Precedence for subsite invitees: per-user override > subsite unified > global baseline.
					userOverride, rateErr := s.subsiteService.Repository().GetSubsiteUserInviteRate(ctx, sub.ID, *inviteeSummary.InviterID)
					if rateErr != nil {
						return AffiliateRebateAccrualDetail{}, rateErr
					}
					if userOverride != nil && !math.IsNaN(userOverride.RatePercent) && !math.IsInf(userOverride.RatePercent, 0) {
						effectiveRate = clampAffiliateRebateRate(userOverride.RatePercent)
					} else if sub.InviteRebateRatePercent != nil && !math.IsNaN(*sub.InviteRebateRatePercent) && !math.IsInf(*sub.InviteRebateRatePercent, 0) {
						effectiveRate = clampAffiliateRebateRate(*sub.InviteRebateRatePercent)
					}
					effDec := decimal.NewFromFloat(effectiveRate)
					platRateDec = effDec
					if platRateDec.GreaterThan(baseRateDec) {
						platRateDec = baseRateDec
					}
					excessRateDec = effDec.Sub(platRateDec)
					if excessRateDec.IsNegative() {
						excessRateDec = decimal.Zero
					}
					effectiveCreditRate = effectiveRate
				}
				platformAmtDec := baseDec.Mul(platRateDec).Div(hundred).Truncate(8)
				ownerExcessAmtDec := baseDec.Mul(excessRateDec).Div(hundred).Truncate(8)
				if platformAmtDec.LessThanOrEqual(decimal.Zero) && ownerExcessAmtDec.LessThanOrEqual(decimal.Zero) {
					return AffiliateRebateAccrualDetail{}, nil
				}

				if splitAccruer, ok := s.repo.(affiliateSubsiteSplitAccruer); ok {
					res, splitErr := splitAccruer.AccrueSubsiteSplitQuotaWithCap(ctx, AffiliateSubsiteSplitAccrualInput{
						InviterID:            *inviteeSummary.InviterID,
						InviteeUserID:        inviteeUserID,
						SubsiteID:            sub.ID,
						OwnerUserID:          sub.OwnerUserID,
						PlatformAmount:       platformAmtDec,
						OwnerExcessAmount:    ownerExcessAmtDec,
						EffectiveRatePercent: effectiveCreditRate,
						BaselineRatePercent:  baselineRate,
						FreezeHours:          freezeHours,
						SourceOrderID:        sourceOrderID,
						PerInviteeCap:        perInviteeCap,
					})
					if splitErr != nil {
						return AffiliateRebateAccrualDetail{}, splitErr
					}
					subIDCopy := sub.ID
					detail := AffiliateRebateAccrualDetail{
						TotalAccrued:            res.TotalAccrued,
						SubsiteID:               &subIDCopy,
						OwnerUserID:             sub.OwnerUserID,
						OwnerCommissionDeducted: res.OwnerCommissionDeducted,
						OwnerBalanceDeducted:    res.OwnerBalanceDeducted,
						OwnerInsufficientFunds:  res.OwnerInsufficientFunds,
					}
					if dbent.TxFromContext(ctx) == nil {
						s.NotifyCommittedRebateAccrual(ctx, detail)
					}
					return detail, nil
				}

				// Fallback for stub repos that don't implement split SQL funding: accrue platform share.
				platFloat, _ := platformAmtDec.Float64()
				if platFloat <= 0 {
					return AffiliateRebateAccrualDetail{}, nil
				}
				if cappedRepo, ok := s.repo.(affiliateQuotaCappedAccruer); ok {
					applied, capErr := cappedRepo.AccrueQuotaWithCap(ctx, *inviteeSummary.InviterID, inviteeUserID, platFloat, freezeHours, sourceOrderID, perInviteeCap)
					return AffiliateRebateAccrualDetail{TotalAccrued: applied}, capErr
				}
				if perInviteeCap > 0 {
					existing, capErr := s.repo.GetAccruedRebateFromInvitee(ctx, *inviteeSummary.InviterID, inviteeUserID)
					if capErr != nil {
						return AffiliateRebateAccrualDetail{}, capErr
					}
					if existing >= perInviteeCap {
						return AffiliateRebateAccrualDetail{}, nil
					}
					rem := floorAffiliateQuotaRemaining(perInviteeCap, existing)
					if rem <= 0 {
						return AffiliateRebateAccrualDetail{}, nil
					}
					if platFloat > rem {
						platFloat = rem
					}
				}
				applied, accErr := s.repo.AccrueQuota(ctx, *inviteeSummary.InviterID, inviteeUserID, platFloat, freezeHours, sourceOrderID)
				if accErr != nil || !applied {
					return AffiliateRebateAccrualDetail{}, accErr
				}
				return AffiliateRebateAccrualDetail{TotalAccrued: platFloat}, nil
			}
		}
	}

	rebateRatePercent := s.resolveRebateRatePercent(ctx, inviterSummary)
	rebate := roundTo(baseRechargeAmount*(rebateRatePercent/100), 8)
	if rebate <= 0 {
		return AffiliateRebateAccrualDetail{}, nil
	}

	if cappedRepo, ok := s.repo.(affiliateQuotaCappedAccruer); ok {
		applied, err := cappedRepo.AccrueQuotaWithCap(ctx, *inviteeSummary.InviterID, inviteeUserID, rebate, freezeHours, sourceOrderID, perInviteeCap)
		return AffiliateRebateAccrualDetail{TotalAccrued: applied}, err
	}

	// Fallback for lightweight unit-test repositories that do not implement AccrueQuotaWithCap.
	if perInviteeCap > 0 {
		existing, err := s.repo.GetAccruedRebateFromInvitee(ctx, *inviteeSummary.InviterID, inviteeUserID)
		if err != nil {
			return AffiliateRebateAccrualDetail{}, err
		}
		if existing >= perInviteeCap {
			return AffiliateRebateAccrualDetail{}, nil
		}
		remaining := floorAffiliateQuotaRemaining(perInviteeCap, existing)
		if remaining <= 0 {
			return AffiliateRebateAccrualDetail{}, nil
		}
		if rebate > remaining {
			rebate = remaining
		}
	}

	applied, err := s.repo.AccrueQuota(ctx, *inviteeSummary.InviterID, inviteeUserID, rebate, freezeHours, sourceOrderID)
	if err != nil {
		return AffiliateRebateAccrualDetail{}, err
	}
	if !applied {
		return AffiliateRebateAccrualDetail{}, nil
	}
	return AffiliateRebateAccrualDetail{TotalAccrued: rebate}, nil
}

// AccrueSubsiteOwnerOfflineRebate is the single shared core entry point for
// Option A subsite owner offline funding invite rebates (balance redeem code
// redemptions and direct balance/commission-funded sub-user transfers).
//
// Fail-closed: any ineligible condition returns (zero, nil) and never fails the
// caller's already-committed redeem or transfer. Enforces:
//   - Platform affiliate enabled & positive baseline rate (pure platform-funded, owner_excess = 0)
//   - Active subsite in hybrid mode (never spread_only, pending, suspended, or closed)
//   - Lock #1: funding_source == "balance" (redeem_code or sub_user_transfer) OR
//     funding_source == "commission" strictly for sub_user_transfer (with wallet.DebtBalance == 0),
//     target != owner, target belongs to subsite, target's direct inviter == owner,
//     within affiliate_rebate_duration_days, and owner has NO upstream inviter
//   - Lock #2 (atomic in repo under owner advisory + user_affiliates FOR UPDATE):
//     strict origin-segregated headroom (ownerExtCash for balance; anti-loop
//     net thawed consumption commission headroom across distributed & self-operated
//     groups for commission), live target retention headroom, per-invitee cap,
//     and (source_type, source_ref_id) idempotency.
func (s *AffiliateService) AccrueSubsiteOwnerOfflineRebate(ctx context.Context, input SubsiteOwnerOfflineRebateInput) (SubsiteOwnerOfflineRebateResult, error) {
	if s == nil || s.repo == nil || s.subsiteService == nil || s.subsiteService.Repository() == nil {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	if input.SubsiteID <= 0 || input.TargetUserID <= 0 {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	fundingSource := strings.TrimSpace(strings.ToLower(input.FundingSource))
	sourceType := strings.TrimSpace(strings.ToLower(input.SourceType))
	if sourceType != SubsiteOwnerRebateSourceRedeemCode && sourceType != SubsiteOwnerRebateSourceSubUserTransfer {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	if fundingSource != "balance" && (fundingSource != "commission" || sourceType != SubsiteOwnerRebateSourceSubUserTransfer) {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	sourceRefID := strings.TrimSpace(input.SourceRefID)
	maxSourceRefLen := 128
	if fundingSource == "commission" {
		// Repository prefixes commission-funded refs with "comm:" for zero-DDL origin segregation.
		maxSourceRefLen = 123
	}
	if sourceRefID == "" || len(sourceRefID) > maxSourceRefLen || strings.HasPrefix(strings.ToLower(sourceRefID), "comm:") {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	principal := input.Principal.Truncate(8)
	if !principal.IsPositive() {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	if !s.IsEnabled(ctx) {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	baselineRate := clampAffiliateRebateRate(s.globalRebateRatePercent(ctx))
	if baselineRate <= 0 {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}

	sub, err := s.subsiteService.Repository().GetSubsiteByID(ctx, input.SubsiteID)
	if err != nil {
		if errors.Is(err, ErrSubsiteNotFound) {
			return SubsiteOwnerOfflineRebateResult{}, nil
		}
		return SubsiteOwnerOfflineRebateResult{}, err
	}
	if sub == nil || sub.Status != SubsiteStatusActive || sub.RebateMode != SubsiteRebateModeHybrid {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	ownerUserID := sub.OwnerUserID
	if ownerUserID <= 0 || (input.OwnerUserID > 0 && input.OwnerUserID != ownerUserID) {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	if input.TargetUserID == ownerUserID {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	if fundingSource == "commission" {
		wallet, wErr := s.subsiteService.Repository().GetWalletBySubsiteID(ctx, sub.ID)
		if wErr != nil {
			if errors.Is(wErr, ErrSubsiteNotFound) {
				return SubsiteOwnerOfflineRebateResult{}, nil
			}
			return SubsiteOwnerOfflineRebateResult{}, wErr
		}
		if wallet == nil || wallet.DebtBalance > 0 {
			return SubsiteOwnerOfflineRebateResult{}, nil
		}
	}

	targetSubID, subErr := s.subsiteService.GetUserSubsiteIDCached(ctx, input.TargetUserID)
	if subErr != nil {
		return SubsiteOwnerOfflineRebateResult{}, subErr
	}
	if targetSubID == nil || *targetSubID != sub.ID {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}

	inviteeSummary, err := s.repo.EnsureUserAffiliate(ctx, input.TargetUserID)
	if err != nil {
		return SubsiteOwnerOfflineRebateResult{}, err
	}
	if inviteeSummary == nil || inviteeSummary.InviterID == nil || *inviteeSummary.InviterID != ownerUserID {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	if s.settingService != nil {
		if durationDays := s.settingService.GetAffiliateRebateDurationDays(ctx); durationDays > 0 {
			if time.Now().After(inviteeSummary.CreatedAt.AddDate(0, 0, durationDays)) {
				return SubsiteOwnerOfflineRebateResult{}, nil
			}
		}
	}

	ownerSummary, err := s.repo.EnsureUserAffiliate(ctx, ownerUserID)
	if err != nil {
		return SubsiteOwnerOfflineRebateResult{}, err
	}
	if ownerSummary == nil || (ownerSummary.InviterID != nil && *ownerSummary.InviterID > 0) {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}

	var perInviteeCap float64
	var freezeHours int
	if s.settingService != nil {
		perInviteeCap = s.settingService.GetAffiliateRebatePerInviteeCap(ctx)
		freezeHours = s.settingService.GetAffiliateRebateFreezeHours(ctx)
	}

	accruer, ok := s.repo.(affiliateSubsiteOwnerOfflineAccruer)
	if !ok {
		return SubsiteOwnerOfflineRebateResult{}, nil
	}
	return accruer.AccrueSubsiteOwnerOfflineRebate(ctx, AffiliateSubsiteOwnerOfflineRebateRepoInput{
		SubsiteID:     sub.ID,
		OwnerUserID:   ownerUserID,
		TargetUserID:  input.TargetUserID,
		FundingSource: fundingSource,
		SourceType:    sourceType,
		SourceRefID:   sourceRefID,
		Principal:     principal,
		RatePercent:   baselineRate,
		FreezeHours:   freezeHours,
		PerInviteeCap: perInviteeCap,
	})
}

// resolveRebateRatePercent returns the inviter's exclusive rate when set,
// otherwise the global setting value (clamped to [Min, Max]).
func (s *AffiliateService) resolveRebateRatePercent(ctx context.Context, inviter *AffiliateSummary) float64 {
	if inviter != nil && inviter.AffRebateRatePercent != nil {
		v := *inviter.AffRebateRatePercent
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return s.globalRebateRatePercent(ctx)
		}
		return clampAffiliateRebateRate(v)
	}
	return s.globalRebateRatePercent(ctx)
}

// resolveSubsiteAffiliateContext identifies whether userID should be evaluated
// under a non-closed subsite's invite-rebate settings (either as a downstream
// member of that subsite or as the subsite owner viewing their own subsite domain).
func (s *AffiliateService) resolveSubsiteAffiliateContext(ctx context.Context, userID int64) (*Subsite, bool, error) {
	if s == nil || s.subsiteService == nil || s.subsiteService.Repository() == nil || userID <= 0 {
		return nil, false, nil
	}
	subID, err := s.subsiteService.GetUserSubsiteIDCached(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	var targetSubsiteID int64
	if subID != nil && *subID > 0 {
		targetSubsiteID = *subID
	} else if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() && tenant.OwnerUserID == userID {
		targetSubsiteID = tenant.ID
	}
	if targetSubsiteID <= 0 {
		return nil, false, nil
	}
	sub, err := s.subsiteService.Repository().GetSubsiteByID(ctx, targetSubsiteID)
	if err != nil {
		if errors.Is(err, ErrSubsiteNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if sub == nil || sub.Status == SubsiteStatusClosed {
		return nil, false, nil
	}
	return sub, true, nil
}

// isSubsiteAdminSpreadOnly reports whether the platform admin explicitly locked
// the subsite to spread_only without enabling invite rebates. A subsite owner
// toggling invite_rebate_enabled=false on a hybrid subsite only disables
// downstream inviters and does not forfeit the owner's own platform baseline.
func isSubsiteAdminSpreadOnly(sub *Subsite) bool {
	if sub == nil {
		return false
	}
	return sub.RebateMode == SubsiteRebateModeSpreadOnly && !sub.IsInviteRebateEnabled()
}

// resolveEffectiveRebateRatePercentForUser aligns GetAffiliateDetail's displayed
// rebate percentage with AccrueInviteRebateForOrderDetailed:
//   - Subsite context: 0 when global affiliate is off or admin locked spread_only;
//     for the subsite owner, always the platform baseline rate (regardless of the
//     subsite's downstream invite switch/rate); for downstream inviters, 0 when
//     subsite invite rebate is off, otherwise per-user override > subsite unified >
//     global baseline.
//   - Main-site context: inviter's exclusive rate > global rate.
func (s *AffiliateService) resolveEffectiveRebateRatePercentForUser(ctx context.Context, summary *AffiliateSummary) (float64, error) {
	if summary == nil || summary.UserID <= 0 {
		return s.resolveRebateRatePercent(ctx, summary), nil
	}
	sub, inSubsite, err := s.resolveSubsiteAffiliateContext(ctx, summary.UserID)
	if err != nil {
		return 0, err
	}
	if !inSubsite || sub == nil {
		return s.resolveRebateRatePercent(ctx, summary), nil
	}
	if !s.IsEnabled(ctx) || isSubsiteAdminSpreadOnly(sub) {
		return 0, nil
	}
	baselineRate := clampAffiliateRebateRate(s.globalRebateRatePercent(ctx))
	if summary.UserID == sub.OwnerUserID {
		return baselineRate, nil
	}
	if !sub.IsInviteRebateEnabled() {
		return 0, nil
	}
	effectiveRate := baselineRate
	userOverride, err := s.subsiteService.Repository().GetSubsiteUserInviteRate(ctx, sub.ID, summary.UserID)
	if err != nil {
		return 0, err
	}
	if userOverride != nil && !math.IsNaN(userOverride.RatePercent) && !math.IsInf(userOverride.RatePercent, 0) {
		effectiveRate = clampAffiliateRebateRate(userOverride.RatePercent)
	} else if sub.InviteRebateRatePercent != nil && !math.IsNaN(*sub.InviteRebateRatePercent) && !math.IsInf(*sub.InviteRebateRatePercent, 0) {
		effectiveRate = clampAffiliateRebateRate(*sub.InviteRebateRatePercent)
	}
	return effectiveRate, nil
}

// globalRebateRatePercent reads the system-wide rebate rate via SettingService,
// returning the documented default when SettingService is unavailable.
func (s *AffiliateService) globalRebateRatePercent(ctx context.Context) float64 {
	if s == nil || s.settingService == nil {
		return AffiliateRebateRateDefault
	}
	return s.settingService.GetAffiliateRebateRatePercent(ctx)
}

func (s *AffiliateService) TransferAffiliateQuota(ctx context.Context, userID int64) (float64, float64, error) {
	if s == nil || s.repo == nil {
		return 0, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}

	transferred, balance, err := s.repo.TransferQuotaToBalance(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrAffiliateWalletUnifiedToSubsite) {
			// Best-effort lazy self-heal merge so any residual affiliate balance moves into subsite wallet.
			_, _ = s.MergeOwnerAffiliateWallet(ctx, userID)
		}
		return 0, 0, err
	}
	if transferred > 0 {
		syncCommittedLiveBalanceAdjustment(
			s.billingCacheService,
			userID,
			newLiveBalanceAdjustmentEventID("affiliate-transfer"),
			transferred,
		)
	}
	s.invalidateAffiliateCaches(ctx, userID)
	return transferred, balance, nil
}

func (s *AffiliateService) listInvitees(ctx context.Context, inviterID int64) ([]AffiliateInvitee, error) {
	if s == nil || s.repo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	invitees, err := s.repo.ListInvitees(ctx, inviterID, affiliateInviteesLimit)
	if err != nil {
		return nil, err
	}
	for i := range invitees {
		invitees[i].Email = maskEmail(invitees[i].Email)
	}
	return invitees, nil
}

func roundTo(v float64, scale int) float64 {
	factor := math.Pow10(scale)
	return math.Round(v*factor) / factor
}

func floorAffiliateQuotaRemaining(capVal, existing float64) float64 {
	if capVal <= 0 || math.IsNaN(capVal) || math.IsInf(capVal, 0) || math.IsNaN(existing) || math.IsInf(existing, 0) {
		return 0
	}
	rem := decimal.NewFromFloat(capVal).Sub(decimal.NewFromFloat(existing))
	if !rem.IsPositive() {
		return 0
	}
	v, _ := rem.Truncate(8).Float64()
	if v <= 0 {
		return 0
	}
	return v
}

func maskEmail(email string) string {
	email = strings.TrimSpace(email)
	if email == "" {
		return ""
	}
	at := strings.Index(email, "@")
	if at <= 0 || at >= len(email)-1 {
		return "***"
	}

	local := email[:at]
	domain := email[at+1:]
	dot := strings.LastIndex(domain, ".")

	maskedLocal := maskSegment(local)
	if dot <= 0 || dot >= len(domain)-1 {
		return maskedLocal + "@" + maskSegment(domain)
	}

	domainName := domain[:dot]
	tld := domain[dot:]
	return maskedLocal + "@" + maskSegment(domainName) + tld
}

func maskSegment(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return "***"
	}
	if len(r) == 1 {
		return string(r[0]) + "***"
	}
	return string(r[0]) + "***"
}

func (s *AffiliateService) invalidateAffiliateCaches(ctx context.Context, userID int64) {
	if s == nil || userID <= 0 {
		return
	}
	if s.authCacheInvalidator != nil {
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
	}
	s.onUserBalanceChangedMu.RLock()
	fn := s.onUserBalanceChanged
	s.onUserBalanceChangedMu.RUnlock()
	if fn != nil {
		fn(userID)
	}
}

// =========================
// Admin: 专属配置管理
// =========================

// validateExclusiveRate ensures a per-user override is finite and within
// [Min, Max]. nil is always valid (means "clear / fall back to global").
func validateExclusiveRate(ratePercent *float64) error {
	if ratePercent == nil {
		return nil
	}
	v := *ratePercent
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return infraerrors.BadRequest("INVALID_RATE", "invalid rebate rate")
	}
	if v < AffiliateRebateRateMin || v > AffiliateRebateRateMax {
		return infraerrors.BadRequest("INVALID_RATE", "rebate rate out of range")
	}
	return nil
}

// AdminUpdateUserAffCode 管理员改写用户的邀请码（专属邀请码）。
func (s *AffiliateService) AdminUpdateUserAffCode(ctx context.Context, userID int64, rawCode string) error {
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	code := strings.ToUpper(strings.TrimSpace(rawCode))
	if !isValidAffiliateCodeFormat(code) {
		return ErrAffiliateCodeInvalid
	}
	return s.repo.UpdateUserAffCode(ctx, userID, code)
}

// AdminUpdateUserSettings validates both fields before entering the repository
// transaction, preventing a valid code from being committed when the rate is
// rejected (and vice versa).
func (s *AffiliateService) AdminUpdateUserSettings(ctx context.Context, userID int64, rawCode *string, ratePercent *float64, clearRate bool) error {
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	var code *string
	if rawCode != nil {
		v := strings.ToUpper(strings.TrimSpace(*rawCode))
		if !isValidAffiliateCodeFormat(v) {
			return ErrAffiliateCodeInvalid
		}
		code = &v
	}
	if clearRate {
		ratePercent = nil
	} else if err := validateExclusiveRate(ratePercent); err != nil {
		return err
	}
	if code == nil && !clearRate && ratePercent == nil {
		return nil
	}
	if atomicRepo, ok := s.repo.(affiliateUserSettingsAtomic); ok {
		return atomicRepo.UpdateUserSettings(ctx, userID, code, ratePercent, clearRate)
	}
	if code != nil {
		if err := s.repo.UpdateUserAffCode(ctx, userID, *code); err != nil {
			return err
		}
	}
	if clearRate || ratePercent != nil {
		return s.repo.SetUserRebateRate(ctx, userID, ratePercent)
	}
	return nil
}

// AdminResetUserAffCode 重置用户邀请码为系统随机码。
func (s *AffiliateService) AdminResetUserAffCode(ctx context.Context, userID int64) (string, error) {
	if s == nil || s.repo == nil {
		return "", infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.ResetUserAffCode(ctx, userID)
}

// AdminClearUserSettings clears the rate and regenerates the code atomically.
func (s *AffiliateService) AdminClearUserSettings(ctx context.Context, userID int64) error {
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	if atomicRepo, ok := s.repo.(affiliateUserSettingsAtomic); ok {
		return atomicRepo.ClearUserSettings(ctx, userID)
	}
	if err := s.repo.SetUserRebateRate(ctx, userID, nil); err != nil {
		return err
	}
	_, err := s.repo.ResetUserAffCode(ctx, userID)
	return err
}

// AdminSetUserRebateRate 设置/清除用户专属返利比例。ratePercent==nil 表示清除。
func (s *AffiliateService) AdminSetUserRebateRate(ctx context.Context, userID int64, ratePercent *float64) error {
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	if err := validateExclusiveRate(ratePercent); err != nil {
		return err
	}
	return s.repo.SetUserRebateRate(ctx, userID, ratePercent)
}

// AdminBatchSetUserRebateRate 批量设置/清除用户专属返利比例。
func (s *AffiliateService) AdminBatchSetUserRebateRate(ctx context.Context, userIDs []int64, ratePercent *float64) error {
	_, err := s.AdminBatchSetUserRebateRateCount(ctx, userIDs, ratePercent)
	return err
}

// AdminBatchSetUserRebateRateCount returns rows actually updated, after
// dropping invalid IDs and de-duplicating the request.
func (s *AffiliateService) AdminBatchSetUserRebateRateCount(ctx context.Context, userIDs []int64, ratePercent *float64) (int, error) {
	if s == nil || s.repo == nil {
		return 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	if err := validateExclusiveRate(ratePercent); err != nil {
		return 0, err
	}
	cleaned := make([]int64, 0, len(userIDs))
	seen := make(map[int64]struct{}, len(userIDs))
	for _, uid := range userIDs {
		if uid > 0 {
			if _, ok := seen[uid]; ok {
				continue
			}
			seen[uid] = struct{}{}
			cleaned = append(cleaned, uid)
		}
	}
	if len(cleaned) == 0 {
		return 0, nil
	}
	if counter, ok := s.repo.(affiliateBatchRateCounter); ok {
		return counter.BatchSetUserRebateRateCount(ctx, cleaned, ratePercent)
	}
	if err := s.repo.BatchSetUserRebateRate(ctx, cleaned, ratePercent); err != nil {
		return 0, err
	}
	return len(cleaned), nil
}

// AdminListCustomUsers 列出有专属配置的用户。
func (s *AffiliateService) AdminListCustomUsers(ctx context.Context, filter AffiliateAdminFilter) ([]AffiliateAdminEntry, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.ListUsersWithCustomSettings(ctx, filter)
}

func (s *AffiliateService) AdminListInviteRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateInviteRecord, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.ListAffiliateInviteRecords(ctx, normalizeAffiliateRecordFilter(filter))
}

func (s *AffiliateService) AdminListRebateRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateRebateRecord, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	normalized, err := normalizeAdminAffiliateRebateFilter(filter)
	if err != nil {
		return nil, 0, err
	}
	return s.repo.ListAffiliateRebateRecords(ctx, normalized)
}

func (s *AffiliateService) AdminListTransferRecords(ctx context.Context, filter AffiliateRecordFilter) ([]AffiliateTransferRecord, int64, error) {
	if s == nil || s.repo == nil {
		return nil, 0, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	return s.repo.ListAffiliateTransferRecords(ctx, normalizeAffiliateRecordFilter(filter))
}

func (s *AffiliateService) AdminGetUserOverview(ctx context.Context, userID int64) (*AffiliateUserOverview, error) {
	if userID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_USER", "invalid user")
	}
	if s == nil || s.repo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}

	var (
		overview    *AffiliateUserOverview
		overviewErr error
		codes       []UserAffiliateCode
		quota       UserAffiliateCodeQuota
		listErr     error
		codeStats   map[string]AffiliateCodeStat
		statsErr    error
		wg          sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		overview, overviewErr = s.repo.GetAffiliateUserOverview(ctx, userID)
	}()
	go func() {
		defer wg.Done()
		codes, quota, listErr = s.ListUserAffiliateCodes(ctx, userID)
	}()
	go func() {
		defer wg.Done()
		codeStats, statsErr = s.repo.ListAffiliateCodeStats(ctx, userID)
	}()
	wg.Wait()

	if overviewErr != nil {
		return nil, overviewErr
	}
	if overview != nil {
		if !overview.RebateRateCustom {
			overview.RebateRatePercent = s.globalRebateRatePercent(ctx)
		}
		overview.RebateRatePercent = clampAffiliateRebateRate(overview.RebateRatePercent)
		if listErr == nil {
			overview.CustomCodes = codes
			overview.CustomCodeQuota = quota
		} else {
			codes = nil
		}
		var defCount int
		var defRebate float64
		var withStats []UserAffiliateCode
		if statsErr == nil {
			defCount, defRebate, withStats = applyAffiliateCodeStats(overview.AffCode, codes, codeStats)
		} else {
			withStats = codes
		}
		overview.AffCodeInviteCount = defCount
		overview.AffCodeRebateAmount = defRebate
		if listErr == nil {
			overview.CustomCodes = withStats
		}
	}
	return overview, nil
}

func normalizeAffiliateRecordFilter(filter AffiliateRecordFilter) AffiliateRecordFilter {
	filter.Page, filter.PageSize = normalizeAffiliatePagination(filter.Page, filter.PageSize)
	filter.Search = strings.TrimSpace(filter.Search)
	filter.SortBy = strings.TrimSpace(filter.SortBy)
	return filter
}

// ---------------------------------------------------------------------------
// 用户自定义邀请码
//
// 用户与管理员共用同一套校验：格式（4~32 位大写字母/数字/下划线/连字符）、
// 唯一性（默认码表 ∪ 自定义码表）、数量上限（MaxUserAffiliateCodes）。
// 差别只有 created_by_admin 标记与 HTTP 鉴权层。
// ---------------------------------------------------------------------------

func (s *AffiliateService) attachAffiliateCodeStats(ctx context.Context, userID int64, defaultCode string, codes []UserAffiliateCode) (int, float64, []UserAffiliateCode) {
	if s == nil || s.repo == nil {
		return 0, 0, codes
	}
	stats, err := s.repo.ListAffiliateCodeStats(ctx, userID)
	if err != nil {
		return 0, 0, codes
	}
	return applyAffiliateCodeStats(defaultCode, codes, stats)
}

// applyAffiliateCodeStats fills per-code invite counts. Codes that no longer
// exist stay visible as retired rows so historical invites and rebates are not
// dropped. Retired rows are not part of the create quota.
func applyAffiliateCodeStats(defaultCode string, codes []UserAffiliateCode, stats map[string]AffiliateCodeStat) (int, float64, []UserAffiliateCode) {
	if codes == nil {
		codes = []UserAffiliateCode{}
	}
	if stats == nil {
		stats = map[string]AffiliateCodeStat{}
	}
	defaultCode = strings.ToUpper(strings.TrimSpace(defaultCode))
	known := map[string]struct{}{defaultCode: {}}
	def := stats[defaultCode]
	for i := range codes {
		code := strings.ToUpper(strings.TrimSpace(codes[i].Code))
		codes[i].Code = code
		known[code] = struct{}{}
		st := stats[code]
		codes[i].InviteCount = st.InviteCount
		codes[i].RebateAmount = st.RebateAmount
	}
	retired := make([]string, 0)
	for code := range stats {
		if code == "" {
			continue
		}
		if _, ok := known[code]; ok {
			continue
		}
		retired = append(retired, code)
	}
	sort.Strings(retired)
	for _, code := range retired {
		st := stats[code]
		codes = append(codes, UserAffiliateCode{
			Code:         code,
			Retired:      true,
			InviteCount:  st.InviteCount,
			RebateAmount: st.RebateAmount,
		})
	}
	return def.InviteCount, def.RebateAmount, codes
}

// ListUserAffiliateCodes 返回用户的额外邀请码与剩余额度。
func (s *AffiliateService) ListUserAffiliateCodes(ctx context.Context, userID int64) ([]UserAffiliateCode, UserAffiliateCodeQuota, error) {
	if s == nil || s.repo == nil {
		return nil, UserAffiliateCodeQuota{}, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	var (
		items []UserAffiliateCode
		used  int
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		items, err = s.repo.ListUserAffiliateCodes(gctx, userID)
		return err
	})
	g.Go(func() error {
		var err error
		used, err = s.repo.CountUserAffiliateCodes(gctx, userID)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, UserAffiliateCodeQuota{}, err
	}
	return items, UserAffiliateCodeQuota{Max: MaxUserAffiliateCodes, Used: used, Limit: MaxUserAffiliateCodes - used}, nil
}

// CreateUserAffiliateCode 新建一个额外邀请码。byAdmin 决定 created_by_admin 标记。
// 数量与格式在进库前校验，唯一性交给 repo（并集检查 + 唯一索引兜底）。
func (s *AffiliateService) CreateUserAffiliateCode(ctx context.Context, userID int64, rawCode string, byAdmin bool) (*UserAffiliateCode, error) {
	if s == nil || s.repo == nil {
		return nil, infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	if userID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_USER", "invalid user")
	}
	code := NormalizeAffiliateCode(rawCode)
	if !isValidAffiliateCodeFormat(code) {
		return nil, ErrAffiliateCodeInvalid
	}
	if !byAdmin {
		sub, inSubsite, err := s.resolveSubsiteAffiliateContext(ctx, userID)
		if err != nil {
			return nil, err
		}
		if inSubsite && sub != nil {
			isOwner := userID == sub.OwnerUserID
			if isSubsiteAdminSpreadOnly(sub) || (!isOwner && !sub.IsInviteRebateEnabled()) {
				return nil, infraerrors.Forbidden("INVITE_REBATE_DISABLED", "invite rebate is disabled")
			}
		}
	}
	// 数量上限和跨表唯一都在 repo 的同一事务里加锁判断，这里不再先查一次。
	return s.repo.CreateUserAffiliateCode(ctx, userID, code, true, byAdmin)
}

// DeleteUserAffiliateCode 删除用户自己的一个额外邀请码。
func (s *AffiliateService) DeleteUserAffiliateCode(ctx context.Context, userID, codeID int64) error {
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	if codeID <= 0 {
		return infraerrors.BadRequest("INVALID_CODE_ID", "invalid affiliate code id")
	}
	deleted, err := s.repo.DeleteUserAffiliateCode(ctx, userID, codeID)
	if err != nil {
		return err
	}
	if !deleted {
		return infraerrors.NotFound("AFFILIATE_CODE_NOT_FOUND", "affiliate code not found")
	}
	return nil
}

// AdminDeleteUserAffiliateCode 管理端按 code 代删某个用户的额外邀请码。
func (s *AffiliateService) AdminDeleteUserAffiliateCode(ctx context.Context, userID int64, rawCode string) error {
	if s == nil || s.repo == nil {
		return infraerrors.ServiceUnavailable("SERVICE_UNAVAILABLE", "affiliate service unavailable")
	}
	code := NormalizeAffiliateCode(rawCode)
	if !isValidAffiliateCodeFormat(code) {
		return ErrAffiliateCodeInvalid
	}
	deleted, err := s.repo.DeleteUserAffiliateCodeByCode(ctx, userID, code)
	if err != nil {
		return err
	}
	if !deleted {
		return infraerrors.NotFound("AFFILIATE_CODE_NOT_FOUND", "affiliate code not found")
	}
	return nil
}

// NormalizeAffiliateCode 统一邀请码输入：去空格 + 转大写。
// 所有入口（用户、管理员、注册绑定）都走这里，保证比较语义一致。
func NormalizeAffiliateCode(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}
