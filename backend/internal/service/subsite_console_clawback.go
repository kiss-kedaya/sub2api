package service

import (
	"context"
	"fmt"
	"math"
	"strconv"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

// SubsiteUserClawbackPreview summarizes a customer's offline clawback eligibility
// across Channel A (subsite bonus wallet) and Channel B (owner net-funded main balance).
type SubsiteUserClawbackPreview struct {
	UserID             int64   `json:"user_id"`
	UserEmail          string  `json:"user_email"`
	Username           string  `json:"username"`
	BonusBalance       float64 `json:"bonus_balance"`
	UserBalance        float64 `json:"user_balance"`
	UnsettledBalance   float64 `json:"unsettled_balance"`
	AvailableBalance   float64 `json:"available_balance"`
	OwnerNetFunded     float64 `json:"owner_net_funded"`
	MaxBalanceClawback float64 `json:"max_balance_clawback"`
	OwnerDebtBalance   float64 `json:"owner_debt_balance"`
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
	SubsiteID      int64
	OwnerUserID    int64
	ActorUserID    int64
	TargetUserID   int64
	Amount         decimal.Decimal
	ZeroOut        bool
	Reason         string
	IdempotencyKey string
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

// SubsiteBalanceClawbackInput defines Channel B owner-funded main balance clawback parameters.
type SubsiteBalanceClawbackInput struct {
	Amount         float64 `json:"amount"`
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
	Reason         string
	IdempotencyKey string
}

// SubsiteBalanceClawbackResult is returned by POST /api/v1/subsite-admin/users/:id/balance-clawback.
type SubsiteBalanceClawbackResult struct {
	UserID                  int64   `json:"user_id"`
	DeductedAmount          float64 `json:"deducted_amount"`
	BeforeBalance           float64 `json:"before_balance"`
	AfterBalance            float64 `json:"after_balance"`
	TargetSpendableBalance  float64 `json:"-"`
	DebtOffset              float64 `json:"debt_offset"`
	OwnerRefunded           float64 `json:"owner_refunded"`
	OwnerNetFundedRemaining float64 `json:"owner_net_funded_remaining"`
	MaxDeductibleRemaining  float64 `json:"max_deductible_remaining"`
	IdempotentReplay        bool    `json:"idempotent_replay"`
}

// SubsiteOfflineClawbackRepository is an optional SubsiteRepository extension for
// Channel A & B offline customer clawbacks.
type SubsiteOfflineClawbackRepository interface {
	GetSubsiteUserClawbackPreview(ctx context.Context, subsiteID, ownerUserID, userID int64) (*SubsiteUserClawbackPreview, error)
	ClawbackUserBonusAtomic(ctx context.Context, input SubsiteBonusClawbackAtomicInput) (*SubsiteBonusClawbackResult, error)
	ClawbackUserBalanceAtomic(ctx context.Context, input SubsiteBalanceClawbackAtomicInput) (*SubsiteBalanceClawbackResult, error)
}

func (s *SubsiteConsoleService) clawbackRepo() (SubsiteOfflineClawbackRepository, error) {
	repo, ok := s.repo().(SubsiteOfflineClawbackRepository)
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

// ClawbackUserBalance executes Channel B owner-net-funded balance clawback,
// offsetting subsite debt_balance first before crediting owner users.balance.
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
	if math.IsNaN(input.Amount) || math.IsInf(input.Amount, 0) || input.Amount <= 0 || input.Amount > SubsiteMaxMonetaryAmount {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "clawback amount must be positive and within allowed bounds")
	}
	amtDec := decimal.NewFromFloat(input.Amount).Truncate(8)
	if amtDec.LessThanOrEqual(decimal.Zero) {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "clawback amount must be positive")
	}

	if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, targetUserID); err != nil {
		return nil, err
	}
	repo, err := s.clawbackRepo()
	if err != nil {
		return nil, err
	}

	res, err := repo.ClawbackUserBalanceAtomic(ctx, SubsiteBalanceClawbackAtomicInput{
		SubsiteID:      subsite.ID,
		OwnerUserID:    subsite.OwnerUserID,
		ActorUserID:    actorUserID,
		TargetUserID:   targetUserID,
		Amount:         amtDec,
		Reason:         reason,
		IdempotencyKey: idempKey,
	})
	if err != nil {
		return nil, err
	}

	// Sync target legacy balance cache:
	// - In merge-settlement mode, do NOT invalidate billing:balance:{uid} (which
	//   could resurrect unsettled queued charges) and do NOT apply relative
	//   deductions (which could double-deduct across cache fills or replays).
	//   Instead publish the target user's current authoritative spendable balance
	//   monotonically via SetBalanceCacheAtMost on both initial commit and replay.
	// - Outside merge-settlement mode, idempotent invalidation is always safe on
	//   both initial commit and replay.
	if s.billingCache != nil {
		targetEventID := fmt.Sprintf("subsite_clawback:%d:target:%s", subsite.ID, idempKey)
		if s.billingCache.mergeSettlementEnabled() {
			targetSpendable := res.TargetSpendableBalance
			if targetSpendable < 0 {
				targetSpendable = 0
			}
			syncCommittedLiveBalanceAdjustmentWith(
				func(syncCtx context.Context) error {
					return s.billingCache.SetBalanceCacheAtMost(syncCtx, targetUserID, targetSpendable)
				},
				targetUserID,
				targetEventID,
				-res.DeductedAmount,
			)
		} else {
			syncCommittedLiveBalanceAdjustment(
				s.billingCache,
				targetUserID,
				targetEventID,
				-res.DeductedAmount,
			)
		}
	}
	if res.OwnerRefunded > 0 {
		syncCommittedLiveBalanceAdjustment(
			s.billingCache,
			subsite.OwnerUserID,
			fmt.Sprintf("subsite_clawback:%d:owner:%s", subsite.ID, idempKey),
			res.OwnerRefunded,
		)
	}
	s.invalidateAuthCache(ctx, targetUserID)
	if res.OwnerRefunded > 0 {
		s.invalidateAuthCache(ctx, subsite.OwnerUserID)
	}
	if !res.IdempotentReplay {
		s.RecordAuditLog(ctx, subsite.ID, actorUserID, "user_balance_clawback", "user", strconv.FormatInt(targetUserID, 10), map[string]any{
			"user_id":         targetUserID,
			"deducted_amount": res.DeductedAmount,
			"before_balance":  res.BeforeBalance,
			"after_balance":   res.AfterBalance,
			"debt_offset":     res.DebtOffset,
			"owner_refunded":  res.OwnerRefunded,
			"reason":          reason,
			"idempotency_key": idempKey,
		}, clientIP)
	}
	return res, nil
}
