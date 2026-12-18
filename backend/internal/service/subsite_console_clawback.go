package service

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

const (
	SubsiteDisableReclaimModeNone         = "none"
	SubsiteDisableReclaimModeOwnerFunded  = "owner_funded"
	SubsiteDisableReclaimModeAllAvailable = "all_available"

	subsiteBonusHeldLookupTimeout       = 2 * time.Second
	subsiteClawbackBalanceSyncNamespace = "subsite_clawback"
	subsiteDisableReclaimSyncNamespace  = "subsite_disable_reclaim"
	subsiteDisableReclaimBalanceKeyPref = "dr:b:"
	subsiteDisableReclaimBonusKeyPref   = "dr:g:"
)

// IsReservedSubsiteClawbackIdempotencyKey reports whether key uses an internal
// prefix reserved for combined disable-and-reclaim clawback ledger rows.
func IsReservedSubsiteClawbackIdempotencyKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return strings.HasPrefix(lower, subsiteDisableReclaimBalanceKeyPref) ||
		strings.HasPrefix(lower, subsiteDisableReclaimBonusKeyPref)
}

// NormalizeSubsiteDisableReclaimMode normalizes and validates the disable reclaim mode.
func NormalizeSubsiteDisableReclaimMode(raw string) (string, error) {
	mode := strings.TrimSpace(strings.ToLower(raw))
	switch mode {
	case "", SubsiteDisableReclaimModeNone:
		return SubsiteDisableReclaimModeNone, nil
	case SubsiteDisableReclaimModeOwnerFunded:
		return SubsiteDisableReclaimModeOwnerFunded, nil
	case SubsiteDisableReclaimModeAllAvailable:
		return SubsiteDisableReclaimModeAllAvailable, nil
	default:
		return "", infraerrors.BadRequest("INVALID_RECLAIM_MODE", "reclaim_mode must be none, owner_funded, or all_available")
	}
}

// SubsiteUserClawbackPreview summarizes a customer's offline clawback eligibility
// across Channel A (subsite bonus wallet) and Channel B (two-tier main balance:
// refundable owner net-funded tier + non-refundable forfeited accounting tier).
type SubsiteUserClawbackPreview struct {
	UserID                       int64   `json:"user_id"`
	UserEmail                    string  `json:"user_email"`
	Username                     string  `json:"username"`
	Status                       string  `json:"status"`
	BalanceDisabled              bool    `json:"balance_disabled"`
	BonusBalance                 float64 `json:"bonus_balance"`
	UserBalance                  float64 `json:"user_balance"`
	UnsettledBalance             float64 `json:"unsettled_balance"`
	AvailableBalance             float64 `json:"available_balance"`
	OwnerNetFunded               float64 `json:"owner_net_funded"`
	AllowOnlineBalanceClawback   bool    `json:"allow_online_balance_clawback"`
	OnlineReclaimableBalance     float64 `json:"online_reclaimable_balance"`
	ProtectedPreMigrationBalance float64 `json:"protected_pre_migration_balance,omitempty"`
	MaxRefundableClawback        float64 `json:"max_refundable_clawback"`
	ForfeitableBalance           float64 `json:"forfeitable_balance"`
	MaxBalanceClawback           float64 `json:"max_balance_clawback"`
	OwnerDebtBalance             float64 `json:"owner_debt_balance"`
}

// SubsiteClawbackBalanceDelta records a post-commit live balance-cache delta
// for an additional user affected inside an atomic clawback transaction
// (e.g., an inviter whose balance was debited or owner excess rebate refund).
type SubsiteClawbackBalanceDelta struct {
	UserID int64
	Delta  float64
}

// SubsiteBonusClawbackInput defines Channel A bonus clawback request parameters.
type SubsiteBonusClawbackInput struct {
	Amount         float64 `json:"amount"`
	ZeroOut        bool    `json:"zero_out"`
	Reason         string  `json:"reason"`
	IdempotencyKey string  `json:"idempotency_key"`
}

// SubsiteBonusClawbackAtomicInput is the normalized repository input for Channel A.
type SubsiteBonusClawbackAtomicInput struct {
	SubsiteID       int64
	OwnerUserID     int64
	ActorUserID     int64
	TargetUserID    int64
	Amount          decimal.Decimal
	ZeroOut         bool
	Reason          string
	IdempotencyKey  string
	BonusHeldAmount decimal.Decimal
	// BonusHeldLookup, when non-nil, is invoked inside the DB transaction AFTER
	// locking the target's subsite_bonus_wallets row FOR UPDATE so the active
	// inflight bonus hold is read against the same locked wallet state.
	BonusHeldLookup func(ctx context.Context) (decimal.Decimal, error)
}

// SubsiteBonusClawbackResult is returned by POST /api/v1/subsite-admin/users/:id/bonus-clawback.
type SubsiteBonusClawbackResult struct {
	UserID           int64   `json:"user_id"`
	DeductedAmount   float64 `json:"deducted_amount"`
	BeforeBalance    float64 `json:"before_balance"`
	AfterBalance     float64 `json:"after_balance"`
	ZeroOut          bool    `json:"zero_out"`
	IdempotentReplay bool    `json:"idempotent_replay"`
}

// SubsiteBalanceClawbackInput defines Channel B two-tier main balance clawback parameters.
type SubsiteBalanceClawbackInput struct {
	Amount         float64 `json:"amount"`
	ZeroOut        bool    `json:"zero_out"`
	Reason         string  `json:"reason"`
	IdempotencyKey string  `json:"idempotency_key"`
}

// SubsiteBalanceClawbackAtomicInput is the normalized repository input for Channel B.
type SubsiteBalanceClawbackAtomicInput struct {
	SubsiteID      int64
	OwnerUserID    int64
	ActorUserID    int64
	TargetUserID   int64
	Amount         decimal.Decimal
	ZeroOut        bool
	Reason         string
	IdempotencyKey string
}

// SubsiteBalanceClawbackResult is returned by POST /api/v1/subsite-admin/users/:id/balance-clawback.
type SubsiteBalanceClawbackResult struct {
	UserID                      int64                         `json:"user_id"`
	DeductedAmount              float64                       `json:"deducted_amount"`
	BeforeBalance               float64                       `json:"before_balance"`
	AfterBalance                float64                       `json:"after_balance"`
	TargetSpendableBalance      float64                       `json:"-"`
	OwnerBalance                *float64                      `json:"-"`
	ZeroOut                     bool                          `json:"zero_out"`
	DebtOffset                  float64                       `json:"debt_offset"`
	OwnerRefunded               float64                       `json:"owner_refunded"`
	OnlineClawedBack            float64                       `json:"online_clawed_back,omitempty"`
	ForfeitedAmount             float64                       `json:"forfeited_amount"`
	OwnerNetFundedRemaining     float64                       `json:"owner_net_funded_remaining"`
	OnlineReclaimableRemaining  float64                       `json:"online_reclaimable_remaining,omitempty"`
	MaxRefundableRemaining      float64                       `json:"max_refundable_remaining"`
	MaxDeductibleRemaining      float64                       `json:"max_deductible_remaining"`
	RebateReversed              float64                       `json:"rebate_reversed,omitempty"`
	RebateBalanceDeducted       float64                       `json:"-"`
	OnlineRebateBalanceDeducted float64                       `json:"-"`
	OnlineRebateBalanceDeltas   []SubsiteClawbackBalanceDelta `json:"-"`
	ReplayAffectedInviterIDs    []int64                       `json:"-"`
	IdempotentReplay            bool                          `json:"idempotent_replay"`
}

// SubsiteDisableAndReclaimInput defines POST /api/v1/subsite-admin/users/:id/disable-and-reclaim input.
type SubsiteDisableAndReclaimInput struct {
	ReclaimMode    string `json:"reclaim_mode"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
}

// SubsiteDisableAndReclaimAtomicInput is the normalized repository input for atomic disable + reclaim.
type SubsiteDisableAndReclaimAtomicInput struct {
	SubsiteID       int64
	OwnerUserID     int64
	ActorUserID     int64
	TargetUserID    int64
	ReclaimMode     string
	Reason          string
	IdempotencyKey  string
	BonusHeldAmount decimal.Decimal
	// BonusHeldLookup, when non-nil, is invoked inside the DB transaction AFTER
	// locking the target's subsite_bonus_wallets row FOR UPDATE so the active
	// inflight bonus hold is read against the same locked wallet state.
	BonusHeldLookup func(ctx context.Context) (decimal.Decimal, error)
}

// SubsiteDisableAndReclaimResult is returned by POST /api/v1/subsite-admin/users/:id/disable-and-reclaim.
type SubsiteDisableAndReclaimResult struct {
	UserID                      int64                         `json:"user_id"`
	Status                      string                        `json:"status"`
	ReclaimMode                 string                        `json:"reclaim_mode"`
	BalanceDeducted             float64                       `json:"balance_deducted"`
	BeforeBalance               float64                       `json:"before_balance"`
	AfterBalance                float64                       `json:"after_balance"`
	TargetSpendableBalance      float64                       `json:"-"`
	OwnerBalance                *float64                      `json:"-"`
	BonusDeducted               float64                       `json:"bonus_deducted"`
	BeforeBonusBalance          float64                       `json:"before_bonus_balance"`
	AfterBonusBalance           float64                       `json:"after_bonus_balance"`
	DebtOffset                  float64                       `json:"debt_offset"`
	OwnerRefunded               float64                       `json:"owner_refunded"`
	OnlineClawedBack            float64                       `json:"online_clawed_back,omitempty"`
	ForfeitedAmount             float64                       `json:"forfeited_amount"`
	RebateReversed              float64                       `json:"rebate_reversed,omitempty"`
	RebateBalanceDeducted       float64                       `json:"-"`
	OnlineRebateBalanceDeducted float64                       `json:"-"`
	OnlineRebateBalanceDeltas   []SubsiteClawbackBalanceDelta `json:"-"`
	ReplayAffectedInviterIDs    []int64                       `json:"-"`
	IdempotentReplay            bool                          `json:"idempotent_replay"`
	User                        *SubsiteUserSummary           `json:"-"`
}

// SubsiteOfflineClawbackRepository is an optional SubsiteRepository extension for
// Channel A & B offline customer clawbacks.
type SubsiteOfflineClawbackRepository interface {
	GetSubsiteUserClawbackPreview(ctx context.Context, subsiteID, ownerUserID, userID int64) (*SubsiteUserClawbackPreview, error)
	ClawbackUserBonusAtomic(ctx context.Context, input SubsiteBonusClawbackAtomicInput) (*SubsiteBonusClawbackResult, error)
	ClawbackUserBalanceAtomic(ctx context.Context, input SubsiteBalanceClawbackAtomicInput) (*SubsiteBalanceClawbackResult, error)
}

// SubsiteUserBalanceControlRepository is an optional SubsiteRepository extension for
// independent user balance freeze/unfreeze and atomic disable + reclaim operations.
type SubsiteUserBalanceControlRepository interface {
	UpdateSubsiteUserBalanceDisabled(ctx context.Context, subsiteID, userID int64, disabled bool) error
	DisableSubsiteUserAndReclaimAtomic(ctx context.Context, input SubsiteDisableAndReclaimAtomicInput) (*SubsiteDisableAndReclaimResult, error)
}

func (s *SubsiteConsoleService) clawbackRepo() (SubsiteOfflineClawbackRepository, error) {
	repo, ok := s.repo().(SubsiteOfflineClawbackRepository)
	if !ok || repo == nil {
		return nil, ErrServiceUnavailable
	}
	return repo, nil
}

func (s *SubsiteConsoleService) balanceControlRepo() (SubsiteUserBalanceControlRepository, error) {
	repo, ok := s.repo().(SubsiteUserBalanceControlRepository)
	if !ok || repo == nil {
		return nil, ErrServiceUnavailable
	}
	return repo, nil
}

// GetOwnerUserClawbackPreview returns Channel A & B clawback balances and limits
// for an owned customer user.
func (s *SubsiteConsoleService) GetOwnerUserClawbackPreview(
	ctx context.Context,
	subsite *Subsite,
	targetUserID int64,
) (*SubsiteUserClawbackPreview, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	repo, err := s.clawbackRepo()
	if err != nil {
		return nil, err
	}
	return repo.GetSubsiteUserClawbackPreview(ctx, subsite.ID, subsite.OwnerUserID, targetUserID)
}

// SubsiteUserConcurrencyReader reads live in-flight gateway request counts for a user.
type SubsiteUserConcurrencyReader interface {
	GetUserConcurrency(ctx context.Context, userID int64) (int, error)
}

// acquireUserInflightBalanceFence atomically installs a short-lived user inflight
// balance fence (blocking concurrent wallet mutations and new gateway balance
// admissions even when BILLING_BALANCE_PREAUTHORIZATION_ENABLED=false) and then
// verifies the debited user holds zero active gateway concurrency slots in Redis.
// Fails closed on any Redis/fence error or active request/fence conflict.
func (s *SubsiteConsoleService) acquireUserInflightBalanceFence(ctx context.Context, userID int64) (func(), error) {
	noop := func() {}
	if s == nil || userID <= 0 {
		return noop, nil
	}
	release := noop
	if s.billingCache != nil {
		acquired, rel, err := s.billingCache.AcquireUserInflightBalanceFence(ctx, userID, defaultInflightBalanceFenceTTL)
		if err != nil {
			return noop, ErrServiceUnavailable.WithCause(err)
		}
		if !acquired {
			return noop, ErrUserInflightRequestsActive
		}
		if rel != nil {
			release = rel
		}
	}
	if s.concurrencySvc != nil {
		if userReader, ok := s.concurrencySvc.(SubsiteUserConcurrencyReader); ok && userReader != nil {
			activeSlots, err := userReader.GetUserConcurrency(ctx, userID)
			if err != nil {
				release()
				return noop, ErrServiceUnavailable.WithCause(err)
			}
			if activeSlots > 0 {
				release()
				return noop, ErrUserInflightRequestsActive
			}
		}
	}
	return release, nil
}

func (s *SubsiteConsoleService) newSubsiteBonusHeldLookup(subsiteID, targetUserID int64) func(context.Context) (decimal.Decimal, error) {
	if s == nil || s.billingCache == nil {
		return nil
	}
	return func(lookupCtx context.Context) (decimal.Decimal, error) {
		redisCtx, cancel := context.WithTimeout(lookupCtx, subsiteBonusHeldLookupTimeout)
		defer cancel()
		held, hErr := s.billingCache.SubsiteBonusHeldTotal(redisCtx, subsiteID, targetUserID)
		if hErr != nil {
			return decimal.Zero, ErrServiceUnavailable.WithCause(hErr)
		}
		if held <= 0 {
			return decimal.Zero, nil
		}
		return decimal.NewFromFloat(held).Truncate(8), nil
	}
}

// ClawbackUserBonus executes Channel A atomic deduction from a customer's
// subsite_bonus_wallets without altering total_consumed.
func (s *SubsiteConsoleService) ClawbackUserBonus(
	ctx context.Context,
	subsite *Subsite,
	actorUserID, targetUserID int64,
	input SubsiteBonusClawbackInput,
	clientIP string,
) (*SubsiteBonusClawbackResult, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if actorUserID <= 0 || actorUserID != subsite.OwnerUserID {
		return nil, infraerrors.Forbidden("SUBSITE_NOT_OWNER", "actor must be the subsite owner")
	}
	if subsite.Status != SubsiteStatusActive {
		return nil, ErrSubsiteInactive
	}
	reason := SanitizeSubsitePlainText(input.Reason, 500)
	if reason == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "clawback reason is required")
	}
	idempKey := SanitizeSubsitePlainText(input.IdempotencyKey, 128)
	if idempKey == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key is required")
	}
	if IsReservedSubsiteClawbackIdempotencyKey(idempKey) {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key uses a reserved prefix")
	}

	amtDec := decimal.Zero
	if !input.ZeroOut {
		if math.IsNaN(input.Amount) || math.IsInf(input.Amount, 0) || input.Amount <= 0 || input.Amount > SubsiteMaxMonetaryAmount {
			return nil, infraerrors.BadRequest("INVALID_AMOUNT", "clawback amount must be positive and within allowed bounds")
		}
		amtDec = decimal.NewFromFloat(input.Amount).Truncate(8)
		if amtDec.LessThanOrEqual(decimal.Zero) {
			return nil, infraerrors.BadRequest("INVALID_AMOUNT", "clawback amount must be positive")
		}
	}

	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	repo, err := s.clawbackRepo()
	if err != nil {
		return nil, err
	}

	res, err := repo.ClawbackUserBonusAtomic(ctx, SubsiteBonusClawbackAtomicInput{
		SubsiteID:       subsite.ID,
		OwnerUserID:     subsite.OwnerUserID,
		ActorUserID:     actorUserID,
		TargetUserID:    targetUserID,
		Amount:          amtDec,
		ZeroOut:         input.ZeroOut,
		Reason:          reason,
		IdempotencyKey:  idempKey,
		BonusHeldLookup: s.newSubsiteBonusHeldLookup(subsite.ID, targetUserID),
	})
	if err != nil {
		return nil, err
	}
	s.invalidateSubsiteBonusBalanceCache(ctx, subsite.ID, targetUserID)

	if !res.IdempotentReplay {
		s.RecordAuditLog(ctx, subsite.ID, actorUserID, "user_bonus_clawback", "user", strconv.FormatInt(targetUserID, 10), map[string]any{
			"user_id":         targetUserID,
			"deducted_amount": res.DeductedAmount,
			"before_balance":  res.BeforeBalance,
			"after_balance":   res.AfterBalance,
			"zero_out":        res.ZeroOut,
			"reason":          reason,
			"idempotency_key": idempKey,
		}, clientIP)
	}
	return res, nil
}

// ClawbackUserBalance executes Channel B two-tier main balance clawback:
//   - Tier 1 (up to owner_net_funded): offsets subsite debt_balance first, then credits owner users.balance.
//   - Tier 2 (above owner_net_funded, e.g. online self-recharged funds): deducted from target user for
//     accounting/zero-out only — NEVER credited to owner or used to offset debt.
func (s *SubsiteConsoleService) ClawbackUserBalance(
	ctx context.Context,
	subsite *Subsite,
	actorUserID, targetUserID int64,
	input SubsiteBalanceClawbackInput,
	clientIP string,
) (*SubsiteBalanceClawbackResult, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if actorUserID <= 0 || actorUserID != subsite.OwnerUserID {
		return nil, infraerrors.Forbidden("SUBSITE_NOT_OWNER", "actor must be the subsite owner")
	}
	if subsite.Status != SubsiteStatusActive {
		return nil, ErrSubsiteInactive
	}
	reason := SanitizeSubsitePlainText(input.Reason, 500)
	if reason == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "clawback reason is required")
	}
	idempKey := SanitizeSubsitePlainText(input.IdempotencyKey, 128)
	if idempKey == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key is required")
	}
	if IsReservedSubsiteClawbackIdempotencyKey(idempKey) {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key uses a reserved prefix")
	}
	amtDec := decimal.Zero
	if !input.ZeroOut {
		if math.IsNaN(input.Amount) || math.IsInf(input.Amount, 0) || input.Amount <= 0 || input.Amount > SubsiteMaxMonetaryAmount {
			return nil, infraerrors.BadRequest("INVALID_AMOUNT", "clawback amount must be positive and within allowed bounds")
		}
		amtDec = decimal.NewFromFloat(input.Amount).Truncate(8)
		if amtDec.LessThanOrEqual(decimal.Zero) {
			return nil, infraerrors.BadRequest("INVALID_AMOUNT", "clawback amount must be positive")
		}
	}

	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	repo, err := s.clawbackRepo()
	if err != nil {
		return nil, err
	}

	releaseFence, err := s.acquireUserInflightBalanceFence(ctx, targetUserID)
	if err != nil {
		return nil, err
	}
	defer releaseFence()

	res, err := repo.ClawbackUserBalanceAtomic(ctx, SubsiteBalanceClawbackAtomicInput{
		SubsiteID:      subsite.ID,
		OwnerUserID:    subsite.OwnerUserID,
		ActorUserID:    actorUserID,
		TargetUserID:   targetUserID,
		Amount:         amtDec,
		ZeroOut:        input.ZeroOut,
		Reason:         reason,
		IdempotencyKey: idempKey,
	})
	if err != nil {
		return nil, err
	}

	if res.IdempotentReplay {
		s.syncClawbackBalanceCaches(ctx, subsiteClawbackBalanceSyncNamespace, subsite.ID, subsite.OwnerUserID, targetUserID, idempKey, res.DeductedAmount, res.TargetSpendableBalance, 0, 0)
		s.syncReplayOwnerBalanceCache(ctx, subsite.ID, subsite.OwnerUserID, res.OwnerRefunded, res.DebtOffset, res.OwnerBalance)
		s.invalidateReplayAffectedInviterCaches(ctx, subsite.ID, subsite.OwnerUserID, targetUserID, res.ReplayAffectedInviterIDs)
	} else {
		ownerOfflineRebateBalDeducted := math.Max(0, res.RebateBalanceDeducted-res.OnlineRebateBalanceDeducted)
		s.syncClawbackBalanceCaches(ctx, subsiteClawbackBalanceSyncNamespace, subsite.ID, subsite.OwnerUserID, targetUserID, idempKey, res.DeductedAmount, res.TargetSpendableBalance, res.OwnerRefunded, ownerOfflineRebateBalDeducted, res.OnlineRebateBalanceDeltas...)
	}
	if !res.IdempotentReplay {
		auditDetail := map[string]any{
			"user_id":          targetUserID,
			"deducted_amount":  res.DeductedAmount,
			"before_balance":   res.BeforeBalance,
			"after_balance":    res.AfterBalance,
			"zero_out":         res.ZeroOut,
			"debt_offset":      res.DebtOffset,
			"owner_refunded":   res.OwnerRefunded,
			"forfeited_amount": res.ForfeitedAmount,
			"reason":           reason,
			"idempotency_key":  idempKey,
		}
		if res.OnlineClawedBack > 0 {
			auditDetail["online_clawed_back"] = res.OnlineClawedBack
		}
		if res.RebateReversed > 0 {
			auditDetail["rebate_reversed"] = res.RebateReversed
		}
		if res.RebateBalanceDeducted > 0 {
			auditDetail["rebate_balance_deducted"] = res.RebateBalanceDeducted
		}
		s.RecordAuditLog(ctx, subsite.ID, actorUserID, "user_balance_clawback", "user", strconv.FormatInt(targetUserID, 10), auditDetail, clientIP)
	}
	return res, nil
}

// UpdateOwnerUserBalanceDisabled freezes or unfreezes a downstream user's balance
// without disabling their account login, billing views, or ticket access.
func (s *SubsiteConsoleService) UpdateOwnerUserBalanceDisabled(
	ctx context.Context,
	subsite *Subsite,
	actorUserID, targetUserID int64,
	disabled bool,
	reason string,
	clientIP string,
) (*SubsiteUserSummary, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if actorUserID <= 0 || actorUserID != subsite.OwnerUserID {
		return nil, infraerrors.Forbidden("SUBSITE_NOT_OWNER", "actor must be the subsite owner")
	}
	if subsite.Status != SubsiteStatusActive {
		return nil, ErrSubsiteInactive
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	bcRepo, err := s.balanceControlRepo()
	if err != nil {
		return nil, err
	}
	if err := bcRepo.UpdateSubsiteUserBalanceDisabled(ctx, subsite.ID, targetUserID, disabled); err != nil {
		return nil, err
	}

	// PG commit succeeded: write audit log immediately so a subsequent Redis
	// invalidation outage can neither mask the committed state nor drop audit trail.
	cleanReason := SanitizeSubsitePlainText(reason, 500)
	auditDetail := map[string]any{
		"user_id":          targetUserID,
		"balance_disabled": disabled,
	}
	if cleanReason != "" {
		auditDetail["reason"] = cleanReason
	}
	s.RecordAuditLog(ctx, subsite.ID, actorUserID, "subsite.user.balance_disabled.update", "user", strconv.FormatInt(targetUserID, 10), auditDetail, clientIP)

	// Evict the Redis balance-freeze bit atomically (INCR epoch + DEL) before
	// invalidating auth cache so delayed out-of-order writes and concurrent
	// cache-miss fills cannot publish stale state. Failure here is logged only
	// (outbox/TTL reconciles) instead of returning a false 503 after PG commit.
	if s.billingCache != nil {
		if invErr := s.billingCache.InvalidateUserBalanceDisabled(ctx, targetUserID); invErr != nil {
			slog.Warn("subsite balance_disabled cache invalidation failed after PG commit",
				"subsite_id", subsite.ID, "user_id", targetUserID, "balance_disabled", disabled, "error", invErr)
		}
	}
	// Do NOT revoke login sessions: user keeps read-only billing/ticket access while
	// gateway/API auth caches are immediately invalidated so spending stops at once.
	s.invalidateAuthCache(ctx, targetUserID)
	return s.GetOwnerUser(ctx, subsite, targetUserID)
}

// DisableOwnerUserAndReclaim atomically disables a downstream user account and
// optionally reclaims their balance (owner_funded or all_available) in a single transaction.
func (s *SubsiteConsoleService) DisableOwnerUserAndReclaim(
	ctx context.Context,
	subsite *Subsite,
	actorUserID, targetUserID int64,
	input SubsiteDisableAndReclaimInput,
	clientIP string,
) (*SubsiteDisableAndReclaimResult, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if actorUserID <= 0 || actorUserID != subsite.OwnerUserID {
		return nil, infraerrors.Forbidden("SUBSITE_NOT_OWNER", "actor must be the subsite owner")
	}
	if subsite.Status != SubsiteStatusActive {
		return nil, ErrSubsiteInactive
	}
	mode, err := NormalizeSubsiteDisableReclaimMode(input.ReclaimMode)
	if err != nil {
		return nil, err
	}
	reason := SanitizeSubsitePlainText(input.Reason, 500)
	if mode != SubsiteDisableReclaimModeNone && reason == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "reason is required when reclaiming balance")
	}
	// Reject overly long keys instead of silently truncating (prevents distinct keys
	// sharing a 110-char prefix from colliding into an accidental idempotent replay).
	rawKey := strings.TrimSpace(input.IdempotencyKey)
	if mode != SubsiteDisableReclaimModeNone {
		if len(rawKey) > 110 {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key must be at most 110 characters")
		}
	}
	idempKey := SanitizeSubsitePlainText(rawKey, 110)
	if mode != SubsiteDisableReclaimModeNone && idempKey == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key is required when reclaiming balance")
	}
	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	bcRepo, err := s.balanceControlRepo()
	if err != nil {
		return nil, err
	}

	if mode == SubsiteDisableReclaimModeOwnerFunded || mode == SubsiteDisableReclaimModeAllAvailable {
		releaseFence, fenceErr := s.acquireUserInflightBalanceFence(ctx, targetUserID)
		if fenceErr != nil {
			return nil, fenceErr
		}
		defer releaseFence()
	}

	var bonusHeldLookup func(context.Context) (decimal.Decimal, error)
	if mode == SubsiteDisableReclaimModeAllAvailable {
		bonusHeldLookup = s.newSubsiteBonusHeldLookup(subsite.ID, targetUserID)
	}

	res, err := bcRepo.DisableSubsiteUserAndReclaimAtomic(ctx, SubsiteDisableAndReclaimAtomicInput{
		SubsiteID:       subsite.ID,
		OwnerUserID:     subsite.OwnerUserID,
		ActorUserID:     actorUserID,
		TargetUserID:    targetUserID,
		ReclaimMode:     mode,
		Reason:          reason,
		IdempotencyKey:  idempKey,
		BonusHeldLookup: bonusHeldLookup,
	})
	if err != nil {
		return nil, err
	}
	if res.BonusDeducted > 0 || mode == SubsiteDisableReclaimModeAllAvailable {
		s.invalidateSubsiteBonusBalanceCache(ctx, subsite.ID, targetUserID)
	}

	if res.IdempotentReplay {
		if res.BalanceDeducted > 0 {
			s.syncClawbackBalanceCaches(ctx, subsiteDisableReclaimSyncNamespace, subsite.ID, subsite.OwnerUserID, targetUserID, idempKey, res.BalanceDeducted, res.TargetSpendableBalance, 0, 0)
		}
	} else {
		ownerOfflineRebateBalDeducted := math.Max(0, res.RebateBalanceDeducted-res.OnlineRebateBalanceDeducted)
		extraBalanceDeltas := res.OnlineRebateBalanceDeltas
		if res.BalanceDeducted > 0 || res.OwnerRefunded > 0 || ownerOfflineRebateBalDeducted > 0 || len(extraBalanceDeltas) > 0 {
			s.syncClawbackBalanceCaches(ctx, subsiteDisableReclaimSyncNamespace, subsite.ID, subsite.OwnerUserID, targetUserID, idempKey, res.BalanceDeducted, res.TargetSpendableBalance, res.OwnerRefunded, ownerOfflineRebateBalDeducted, extraBalanceDeltas...)
		}
	}
	// On delayed replay, never revoke sessions if the owner has already re-enabled
	// the account; still revoke when the account remains disabled so a partial
	// post-commit revocation can recover safely.
	if !res.IdempotentReplay || res.Status == StatusDisabled {
		revokeReason := reason
		if revokeReason == "" {
			revokeReason = "subsite_owner_disable_and_reclaim"
		}
		s.revokeUserAccessEverywhere(ctx, targetUserID, revokeReason)
	}
	if res.IdempotentReplay {
		s.syncReplayOwnerBalanceCache(ctx, subsite.ID, subsite.OwnerUserID, res.OwnerRefunded, res.DebtOffset, res.OwnerBalance)
		s.invalidateReplayAffectedInviterCaches(ctx, subsite.ID, subsite.OwnerUserID, targetUserID, res.ReplayAffectedInviterIDs)
	} else if res.OwnerRefunded > 0 || math.Max(0, res.RebateBalanceDeducted-res.OnlineRebateBalanceDeducted) > 0 {
		s.invalidateAuthCache(ctx, subsite.OwnerUserID)
	}
	if !res.IdempotentReplay {
		auditDetail := map[string]any{
			"user_id":          targetUserID,
			"reclaim_mode":     res.ReclaimMode,
			"balance_deducted": res.BalanceDeducted,
			"before_balance":   res.BeforeBalance,
			"after_balance":    res.AfterBalance,
			"bonus_deducted":   res.BonusDeducted,
			"debt_offset":      res.DebtOffset,
			"owner_refunded":   res.OwnerRefunded,
			"forfeited_amount": res.ForfeitedAmount,
			"reason":           reason,
			"idempotency_key":  idempKey,
		}
		if res.OnlineClawedBack > 0 {
			auditDetail["online_clawed_back"] = res.OnlineClawedBack
		}
		if res.RebateReversed > 0 {
			auditDetail["rebate_reversed"] = res.RebateReversed
		}
		if res.RebateBalanceDeducted > 0 {
			auditDetail["rebate_balance_deducted"] = res.RebateBalanceDeducted
		}
		s.RecordAuditLog(ctx, subsite.ID, actorUserID, "subsite.user.disable_and_reclaim", "user", strconv.FormatInt(targetUserID, 10), auditDetail, clientIP)
	}
	if fresh, gErr := s.GetOwnerUser(ctx, subsite, targetUserID); gErr == nil {
		res.User = fresh
	}
	return res, nil
}

func subsiteClawbackLiveEventID(eventNamespace string, subsiteID int64, role, idempKey string) string {
	ns := strings.TrimSpace(eventNamespace)
	if ns == "" {
		ns = subsiteClawbackBalanceSyncNamespace
	}
	return fmt.Sprintf("%s:%d:%s:%s", ns, subsiteID, role, idempKey)
}

func (s *SubsiteConsoleService) invalidateSubsiteBonusBalanceCache(ctx context.Context, subsiteID, targetUserID int64) {
	if s == nil || subsiteID <= 0 || targetUserID <= 0 {
		return
	}
	if s.billingCache != nil {
		_ = s.billingCache.InvalidateSubsiteBonusBalance(ctx, subsiteID, targetUserID)
		return
	}
	if s.subsiteService != nil {
		s.subsiteService.InvalidateBonusBalanceCache(ctx, subsiteID, targetUserID)
	}
}

func (s *SubsiteConsoleService) syncClawbackBalanceCaches(
	ctx context.Context,
	eventNamespace string,
	subsiteID, ownerUserID, targetUserID int64,
	idempKey string,
	deductedAmount, targetSpendableBalance, ownerRefunded, rebateBalanceDeducted float64,
	extraDeltas ...SubsiteClawbackBalanceDelta,
) {
	if s.billingCache != nil && deductedAmount > 0 {
		targetEventID := subsiteClawbackLiveEventID(eventNamespace, subsiteID, "target", idempKey)
		if s.billingCache.mergeSettlementEnabled() {
			targetSpendable := targetSpendableBalance
			if targetSpendable < 0 {
				targetSpendable = 0
			}
			syncCommittedLiveBalanceAdjustmentWith(
				func(syncCtx context.Context) error {
					return s.billingCache.SetBalanceCacheAtMost(syncCtx, targetUserID, targetSpendable)
				},
				targetUserID,
				targetEventID,
				-deductedAmount,
			)
		} else {
			syncCommittedLiveBalanceAdjustment(
				s.billingCache,
				targetUserID,
				targetEventID,
				-deductedAmount,
			)
		}
	}
	// Combine ownerRefunded, offline rebateBalanceDeducted, and any online-rebate
	// owner deltas into a single net delta so merge-settlement mode never executes
	// a DEL followed by a relative DECRBYFLOAT.
	ownerNetDelta := decimal.NewFromFloat(ownerRefunded).Sub(decimal.NewFromFloat(rebateBalanceDeducted)).Truncate(8)
	extraByUser := make(map[int64]decimal.Decimal)
	for _, d := range extraDeltas {
		if d.UserID <= 0 || math.IsNaN(d.Delta) || math.IsInf(d.Delta, 0) || d.Delta == 0 {
			continue
		}
		dec := decimal.NewFromFloat(d.Delta).Truncate(8)
		if dec.IsZero() {
			continue
		}
		if d.UserID == ownerUserID {
			ownerNetDelta = ownerNetDelta.Add(dec).Truncate(8)
			continue
		}
		if d.UserID == targetUserID {
			continue
		}
		extraByUser[d.UserID] = extraByUser[d.UserID].Add(dec).Truncate(8)
	}
	if !ownerNetDelta.IsZero() {
		netFloat, _ := ownerNetDelta.Float64()
		syncCommittedLiveBalanceAdjustment(
			s.billingCache,
			ownerUserID,
			subsiteClawbackLiveEventID(eventNamespace, subsiteID, "owner", idempKey),
			netFloat,
		)
	}
	for uid, deltaDec := range extraByUser {
		if deltaDec.IsZero() {
			continue
		}
		deltaFloat, _ := deltaDec.Float64()
		syncCommittedLiveBalanceAdjustment(
			s.billingCache,
			uid,
			subsiteClawbackLiveEventID(eventNamespace, subsiteID, fmt.Sprintf("aff:%d", uid), idempKey),
			deltaFloat,
		)
		s.invalidateAuthCache(ctx, uid)
	}
	s.invalidateAuthCache(ctx, targetUserID)
	if ownerRefunded > 0 || rebateBalanceDeducted > 0 || !ownerNetDelta.IsZero() {
		s.invalidateAuthCache(ctx, ownerUserID)
	}
}

// syncReplayOwnerBalanceCache reconciles ownerUserID's live balance and auth
// caches on idempotent clawback replays without computing a relative ownerNetDelta
// from res.OwnerRefunded alone (which drops offline rebate balance deductions).
// Under merge-settlement mode it strictly uses monotonic SetBalanceCacheAtMost so
// a replay heals crashed negative deductions without ever DEL-ing in-flight charges.
func (s *SubsiteConsoleService) syncReplayOwnerBalanceCache(
	ctx context.Context,
	subsiteID, ownerUserID int64,
	ownerRefunded, debtOffset float64,
	ownerBalance *float64,
) {
	if s == nil || ownerUserID <= 0 {
		return
	}
	if ownerRefunded <= 0 && debtOffset <= 0 {
		return
	}
	if s.billingCache != nil {
		var (
			bal    float64
			hasBal bool
		)
		if ownerBalance != nil && !math.IsNaN(*ownerBalance) && !math.IsInf(*ownerBalance, 0) {
			bal = *ownerBalance
			hasBal = true
		} else if s.userRepo != nil {
			if u, uErr := s.userRepo.GetByID(ctx, ownerUserID); uErr == nil && u != nil && !math.IsNaN(u.Balance) && !math.IsInf(u.Balance, 0) {
				bal = u.Balance
				hasBal = true
			}
		}
		clamped := false
		if hasBal {
			if setErr := s.billingCache.SetBalanceCacheAtMost(ctx, ownerUserID, bal); setErr == nil {
				clamped = true
			} else {
				slog.Warn("subsite clawback replay owner balance clamp failed",
					"subsite_id", subsiteID, "owner_user_id", ownerUserID, "error", setErr)
			}
		}
		if !clamped && !s.billingCache.mergeSettlementEnabled() && ownerRefunded > 0 {
			if invErr := s.billingCache.InvalidateUserBalance(ctx, ownerUserID); invErr != nil {
				slog.Warn("subsite clawback replay owner balance cache invalidation failed",
					"subsite_id", subsiteID, "owner_user_id", ownerUserID, "error", invErr)
			}
		}
	}
	s.invalidateAuthCache(ctx, ownerUserID)
}

// invalidateReplayAffectedInviterCaches performs idempotent post-replay cache
// invalidation/clamping for any third-party inviter whose affiliate balance may
// have been debited during the original online clawback transaction, preventing
// stale balance/auth caches if the original request crashed right after commit.
func (s *SubsiteConsoleService) invalidateReplayAffectedInviterCaches(
	ctx context.Context,
	subsiteID, ownerUserID, targetUserID int64,
	inviterIDs []int64,
) {
	if s == nil || len(inviterIDs) == 0 {
		return
	}
	seen := make(map[int64]struct{}, len(inviterIDs))
	for _, uid := range inviterIDs {
		if uid <= 0 || uid == targetUserID || uid == ownerUserID {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		if s.billingCache != nil {
			clamped := false
			if s.billingCache.mergeSettlementEnabled() && s.userRepo != nil {
				if u, uErr := s.userRepo.GetByID(ctx, uid); uErr == nil && u != nil && !math.IsNaN(u.Balance) && !math.IsInf(u.Balance, 0) {
					if setErr := s.billingCache.SetBalanceCacheAtMost(ctx, uid, u.Balance); setErr == nil {
						clamped = true
					} else {
						slog.Warn("subsite clawback replay inviter balance clamp failed",
							"subsite_id", subsiteID, "inviter_user_id", uid, "error", setErr)
					}
				}
			}
			if !clamped {
				if invErr := s.billingCache.InvalidateUserBalance(ctx, uid); invErr != nil {
					slog.Warn("subsite clawback replay inviter balance cache invalidation failed",
						"subsite_id", subsiteID, "inviter_user_id", uid, "error", invErr)
				}
			}
		}
		s.invalidateAuthCache(ctx, uid)
	}
}
