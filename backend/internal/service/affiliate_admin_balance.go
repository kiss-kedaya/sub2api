package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/shopspring/decimal"
)

const (
	// Payment audit log action constants used for zero-DDL idempotent tracking
	// of admin-balance affiliate accruals and clawbacks (both Path 1 invitee
	// rebates and Path 2 subsite owner offline cash-cap reconciliations).
	AdminBalanceRebateAuditActionApplied                = "ADMIN_BALANCE_REBATE_APPLIED"
	AdminBalanceRebateAuditActionSkipped                = "ADMIN_BALANCE_REBATE_SKIPPED"
	AdminBalanceRebateAuditActionFailed                 = "ADMIN_BALANCE_REBATE_FAILED"
	AdminBalanceRebateAuditActionLedger                 = "ADMIN_BALANCE_REBATE_LEDGER"
	AdminBalanceRebateAuditActionReversed               = "ADMIN_BALANCE_REBATE_REVERSED"
	AdminBalanceRebateAuditActionReversalFailed         = "ADMIN_BALANCE_REBATE_REVERSAL_FAILED"
	AdminBalanceRebateAuditActionReversalLedger         = "ADMIN_BALANCE_REBATE_REVERSAL_LEDGER"
	AdminBalanceOwnerRebateAuditActionReversed          = "ADMIN_BALANCE_OWNER_REBATE_REVERSED"
	AdminBalanceOwnerRebateAuditActionReversalFailed    = "ADMIN_BALANCE_OWNER_REBATE_REVERSAL_FAILED"
	SubsiteCommissionDropOwnerRebateAuditActionReversed = "SUBSITE_COMMISSION_DROP_OWNER_REBATE_REVERSED"
)

// FormatAdminBalanceRebateSourceRef returns the canonical idempotency key for
// an admin_balance accrual (empty when no redeem_codes adjustment row exists).
func FormatAdminBalanceRebateSourceRef(adjustmentID int64) string {
	if adjustmentID <= 0 {
		return ""
	}
	return fmt.Sprintf("admin_balance:%d", adjustmentID)
}

// FormatAdminBalanceRebateRevokeRef returns the canonical idempotency key for
// an admin_balance invitee rebate clawback.
func FormatAdminBalanceRebateRevokeRef(adjustmentID int64) string {
	if adjustmentID <= 0 {
		return ""
	}
	return fmt.Sprintf("admin_balance_revoke:%d", adjustmentID)
}

// FormatAdminBalanceOwnerRebateRevokeRef returns the canonical idempotency key
// for a subsite owner offline-rebate clawback triggered by an admin balance
// reduction on the owner.
func FormatAdminBalanceOwnerRebateRevokeRef(adjustmentID int64) string {
	if adjustmentID <= 0 {
		return ""
	}
	return fmt.Sprintf("admin_balance_owner_revoke:%d", adjustmentID)
}

// FormatSubsiteCommissionDropOwnerRebateRevokeRef returns the canonical
// idempotency key for a subsite owner commission-funded offline-rebate clawback
// triggered when an order refund reverses underlying subsite commission.
// The returned key is deterministically bounded to <= 64 bytes so it always fits
// payment_audit_logs.order_id (VARCHAR(64)).
func FormatSubsiteCommissionDropOwnerRebateRevokeRef(subsiteID int64, refID string) string {
	trimmed := strings.TrimSpace(refID)
	if subsiteID <= 0 || trimmed == "" {
		return ""
	}
	raw := fmt.Sprintf("subsite_comm_drop_revoke:%d:%s", subsiteID, trimmed)
	if len(raw) <= 64 {
		return raw
	}
	sum := sha256.Sum256([]byte(trimmed))
	hashed := fmt.Sprintf("subsite_comm_drop_revoke:%d:h:%x", subsiteID, sum[:12])
	if len(hashed) <= 64 {
		return hashed
	}
	full := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("comm_drop:%x", full[:16])
}

// AffiliateOwnerBalanceRefund records a balance refund credited back to a
// subsite owner when a split-funded invite rebate is reversed.
type AffiliateOwnerBalanceRefund struct {
	OwnerUserID int64
	Amount      float64
}

// AffiliateAdminBalanceAccrualRepoInput carries normalized inputs for an atomic,
// idempotent admin_balance affiliate rebate accrual.
type AffiliateAdminBalanceAccrualRepoInput struct {
	AdjustmentID         int64
	SourceRefID          string
	InviterID            int64
	InviteeUserID        int64
	SubsiteID            *int64
	OwnerUserID          int64
	Principal            decimal.Decimal
	PlatformAmount       decimal.Decimal
	OwnerExcessAmount    decimal.Decimal
	EffectiveRatePercent float64
	BaselineRatePercent  float64
	FreezeHours          int
	PerInviteeCap        float64
}

// SubsiteOwnerOfflineRebateReversalDetail reports the outcome of reclaiming
// excess subsite owner offline rebates after the owner's external cash cap drops.
type SubsiteOwnerOfflineRebateReversalDetail struct {
	OwnerUserID       int64
	ExcessPrincipal   float64
	ReversedPrincipal float64
	TotalReversed     float64
	QuotaDeducted     float64
	FrozenDeducted    float64
	BalanceDeducted   float64
}

type affiliateAdminBalanceAccruer interface {
	AccrueAdminBalanceRebate(ctx context.Context, input AffiliateAdminBalanceAccrualRepoInput) (AffiliateSubsiteSplitAccrualResult, error)
}

type affiliateAdminBalanceReverser interface {
	ReverseAdminBalanceRebateDetailed(ctx context.Context, inviteeUserID int64, clawbackPrincipal decimal.Decimal, adjustmentID int64) (AffiliateRebateReversalDetail, error)
}

type affiliateSubsiteOwnerCashDropReverser interface {
	ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(ctx context.Context, ownerUserID int64, adjustmentID int64) (SubsiteOwnerOfflineRebateReversalDetail, error)
}

type affiliateSubsiteOwnerCommissionDropReverser interface {
	ReverseSubsiteOwnerOfflineRebatesForCommissionDrop(ctx context.Context, subsiteID, ownerUserID int64, refID string) (SubsiteOwnerOfflineRebateReversalDetail, error)
}

type plannedAffiliateInviteRebate struct {
	eligible             bool
	inviterID            int64
	subsiteID            *int64
	ownerUserID          int64
	principalDec         decimal.Decimal
	platformAmtDec       decimal.Decimal
	ownerExcessAmtDec    decimal.Decimal
	effectiveRatePercent float64
	baselineRatePercent  float64
	freezeHours          int
	perInviteeCap        float64
}

// planAffiliateInviteRebate evaluates eligibility, subsite split rules,
// duration window, freeze hours, and per-invitee cap for an invitee recharge.
func (s *AffiliateService) planAffiliateInviteRebate(
	ctx context.Context,
	inviteeUserID int64,
	baseRechargeAmount float64,
) (plannedAffiliateInviteRebate, error) {
	if s == nil || s.repo == nil {
		return plannedAffiliateInviteRebate{}, nil
	}
	if inviteeUserID <= 0 || baseRechargeAmount <= 0 || math.IsNaN(baseRechargeAmount) || math.IsInf(baseRechargeAmount, 0) {
		return plannedAffiliateInviteRebate{}, nil
	}
	if !s.IsEnabled(ctx) {
		return plannedAffiliateInviteRebate{}, nil
	}

	inviteeSummary, err := s.repo.EnsureUserAffiliate(ctx, inviteeUserID)
	if err != nil {
		return plannedAffiliateInviteRebate{}, err
	}
	if inviteeSummary == nil || inviteeSummary.InviterID == nil || *inviteeSummary.InviterID <= 0 {
		return plannedAffiliateInviteRebate{}, nil
	}
	if *inviteeSummary.InviterID == inviteeUserID {
		return plannedAffiliateInviteRebate{}, nil
	}

	inviterSummary, err := s.repo.EnsureUserAffiliate(ctx, *inviteeSummary.InviterID)
	if err != nil {
		return plannedAffiliateInviteRebate{}, err
	}
	if inviterSummary == nil {
		return plannedAffiliateInviteRebate{}, nil
	}
	if s.settingService != nil {
		if durationDays := s.settingService.GetAffiliateRebateDurationDays(ctx); durationDays > 0 {
			if time.Now().After(inviteeSummary.CreatedAt.AddDate(0, 0, durationDays)) {
				return plannedAffiliateInviteRebate{}, nil
			}
		}
	}

	var perInviteeCap float64
	var freezeHours int
	if s.settingService != nil {
		perInviteeCap = s.settingService.GetAffiliateRebatePerInviteeCap(ctx)
		freezeHours = s.settingService.GetAffiliateRebateFreezeHours(ctx)
	}

	baseDec := decimal.NewFromFloat(baseRechargeAmount).Truncate(8)
	if !baseDec.IsPositive() {
		return plannedAffiliateInviteRebate{}, nil
	}
	hundred := decimal.NewFromInt(100)

	// Subsite split-funded path when invitee belongs to an active/non-closed subsite.
	if s.subsiteService != nil && s.subsiteService.Repository() != nil {
		inviteeSubID, subErr := s.subsiteService.GetUserSubsiteIDCached(ctx, inviteeUserID)
		if subErr != nil {
			return plannedAffiliateInviteRebate{}, subErr
		}
		if inviteeSubID != nil && *inviteeSubID > 0 {
			sub, getSubErr := s.subsiteService.Repository().GetSubsiteByID(ctx, *inviteeSubID)
			if getSubErr != nil && !errors.Is(getSubErr, ErrSubsiteNotFound) {
				return plannedAffiliateInviteRebate{}, getSubErr
			}
			if sub != nil && sub.Status != SubsiteStatusClosed {
				isSubsiteOwnerInviter := *inviteeSummary.InviterID == sub.OwnerUserID
				if isSubsiteAdminSpreadOnly(sub) {
					return plannedAffiliateInviteRebate{}, nil
				}
				if !isSubsiteOwnerInviter && !sub.IsInviteRebateEnabled() {
					return plannedAffiliateInviteRebate{}, nil
				}
				baselineRate := clampAffiliateRebateRate(s.globalRebateRatePercent(ctx))
				baseRateDec := decimal.NewFromFloat(baselineRate)

				var platRateDec, excessRateDec decimal.Decimal
				var effectiveCreditRate float64
				if isSubsiteOwnerInviter {
					platRateDec = baseRateDec
					excessRateDec = decimal.Zero
					effectiveCreditRate = baselineRate
				} else {
					effectiveRate := baselineRate
					userOverride, rateErr := s.subsiteService.Repository().GetSubsiteUserInviteRate(ctx, sub.ID, *inviteeSummary.InviterID)
					if rateErr != nil {
						return plannedAffiliateInviteRebate{}, rateErr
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
				if !platformAmtDec.IsPositive() && !ownerExcessAmtDec.IsPositive() {
					return plannedAffiliateInviteRebate{}, nil
				}
				subIDCopy := sub.ID
				return plannedAffiliateInviteRebate{
					eligible:             true,
					inviterID:            *inviteeSummary.InviterID,
					subsiteID:            &subIDCopy,
					ownerUserID:          sub.OwnerUserID,
					principalDec:         baseDec,
					platformAmtDec:       platformAmtDec,
					ownerExcessAmtDec:    ownerExcessAmtDec,
					effectiveRatePercent: effectiveCreditRate,
					baselineRatePercent:  baselineRate,
					freezeHours:          freezeHours,
					perInviteeCap:        perInviteeCap,
				}, nil
			}
		}
	}

	// Main-site path: inviter exclusive rate > global rate, pure platform-funded.
	rebateRatePercent := s.resolveRebateRatePercent(ctx, inviterSummary)
	rebateFloat := roundTo(baseRechargeAmount*(rebateRatePercent/100), 8)
	if rebateFloat <= 0 {
		return plannedAffiliateInviteRebate{}, nil
	}
	platformAmtDec := decimal.NewFromFloat(rebateFloat).Truncate(8)
	if !platformAmtDec.IsPositive() {
		return plannedAffiliateInviteRebate{}, nil
	}
	return plannedAffiliateInviteRebate{
		eligible:             true,
		inviterID:            *inviteeSummary.InviterID,
		principalDec:         baseDec,
		platformAmtDec:       platformAmtDec,
		ownerExcessAmtDec:    decimal.Zero,
		effectiveRatePercent: rebateRatePercent,
		baselineRatePercent:  rebateRatePercent,
		freezeHours:          freezeHours,
		perInviteeCap:        perInviteeCap,
	}, nil
}

// AccrueInviteRebateForAdminBalance accrues an invitee's affiliate rebate for an
// admin balance deposit (`operation == "add"`) with idempotent adjustment tracking
// (`admin_balance:<adjustmentID>`), subsite split handling, freeze window, and
// post-commit owner live-balance synchronization.
func (s *AffiliateService) AccrueInviteRebateForAdminBalance(
	ctx context.Context,
	inviteeUserID int64,
	baseRechargeAmount float64,
	adjustmentID int64,
) (AffiliateRebateAccrualDetail, error) {
	if s == nil || s.repo == nil {
		return AffiliateRebateAccrualDetail{}, nil
	}
	moneyCtx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()

	if s.settingService != nil && !s.settingService.IsAffiliateAdminRechargeEnabled(moneyCtx) {
		return AffiliateRebateAccrualDetail{}, nil
	}

	plan, err := s.planAffiliateInviteRebate(moneyCtx, inviteeUserID, baseRechargeAmount)
	if err != nil || !plan.eligible {
		return AffiliateRebateAccrualDetail{}, err
	}

	if adminAccruer, ok := s.repo.(affiliateAdminBalanceAccruer); ok {
		res, accErr := adminAccruer.AccrueAdminBalanceRebate(moneyCtx, AffiliateAdminBalanceAccrualRepoInput{
			AdjustmentID:         adjustmentID,
			SourceRefID:          FormatAdminBalanceRebateSourceRef(adjustmentID),
			InviterID:            plan.inviterID,
			InviteeUserID:        inviteeUserID,
			SubsiteID:            plan.subsiteID,
			OwnerUserID:          plan.ownerUserID,
			Principal:            plan.principalDec,
			PlatformAmount:       plan.platformAmtDec,
			OwnerExcessAmount:    plan.ownerExcessAmtDec,
			EffectiveRatePercent: plan.effectiveRatePercent,
			BaselineRatePercent:  plan.baselineRatePercent,
			FreezeHours:          plan.freezeHours,
			PerInviteeCap:        plan.perInviteeCap,
		})
		if accErr != nil {
			return AffiliateRebateAccrualDetail{}, accErr
		}
		detail := AffiliateRebateAccrualDetail{
			TotalAccrued:            res.TotalAccrued,
			SubsiteID:               plan.subsiteID,
			OwnerUserID:             plan.ownerUserID,
			OwnerCommissionDeducted: res.OwnerCommissionDeducted,
			OwnerBalanceDeducted:    res.OwnerBalanceDeducted,
			OwnerInsufficientFunds:  res.OwnerInsufficientFunds,
		}
		if dbent.TxFromContext(moneyCtx) == nil {
			s.NotifyCommittedRebateAccrual(moneyCtx, detail)
		}
		return detail, nil
	}

	// Fallback for lightweight unit-test repositories that do not implement AccrueAdminBalanceRebate.
	return s.AccrueInviteRebateForOrderDetailed(moneyCtx, inviteeUserID, baseRechargeAmount, nil)
}

// ReverseInviteRebateForAdminBalance proportionally claws back previously accrued
// admin_balance invite rebates when an admin deducts or lowers an invitee's balance.
// Always executes even if affiliate or admin-recharge rebate settings are currently off.
func (s *AffiliateService) ReverseInviteRebateForAdminBalance(
	ctx context.Context,
	inviteeUserID int64,
	clawbackPrincipal float64,
	adjustmentID int64,
) (AffiliateRebateReversalDetail, error) {
	if s == nil || s.repo == nil || inviteeUserID <= 0 || clawbackPrincipal <= 0 || math.IsNaN(clawbackPrincipal) || math.IsInf(clawbackPrincipal, 0) {
		return AffiliateRebateReversalDetail{}, nil
	}
	reverser, ok := s.repo.(affiliateAdminBalanceReverser)
	if !ok {
		return AffiliateRebateReversalDetail{}, nil
	}
	principalDec := decimal.NewFromFloat(clawbackPrincipal).Truncate(8)
	if !principalDec.IsPositive() {
		return AffiliateRebateReversalDetail{}, nil
	}

	moneyCtx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()

	detail, err := reverser.ReverseAdminBalanceRebateDetailed(moneyCtx, inviteeUserID, principalDec, adjustmentID)
	if err != nil {
		return AffiliateRebateReversalDetail{}, err
	}

	if detail.InviterID > 0 && detail.BalanceDeducted > 0 {
		syncCommittedLiveBalanceAdjustment(
			s.billingCacheService,
			detail.InviterID,
			newLiveBalanceAdjustmentEventID("affiliate-admin-balance-reversal"),
			-detail.BalanceDeducted,
		)
		cacheCtx, cacheCancel := detachPaymentMoneyContext(moneyCtx, liveBalanceAdjustmentTimeout)
		s.invalidateAffiliateCaches(cacheCtx, detail.InviterID)
		cacheCancel()
	}
	if detail.OwnerUserID > 0 && detail.OwnerBalanceRefunded > 0 {
		syncCommittedLiveBalanceAdjustment(
			s.billingCacheService,
			detail.OwnerUserID,
			newLiveBalanceAdjustmentEventID("affiliate-admin-owner-rebate-reversal"),
			detail.OwnerBalanceRefunded,
		)
		cacheCtx, cacheCancel := detachPaymentMoneyContext(moneyCtx, liveBalanceAdjustmentTimeout)
		s.invalidateAffiliateCaches(cacheCtx, detail.OwnerUserID)
		cacheCancel()
	}
	for _, extra := range detail.ExtraOwnerBalanceRefunds {
		if extra.OwnerUserID > 0 && extra.Amount > 0 {
			syncCommittedLiveBalanceAdjustment(
				s.billingCacheService,
				extra.OwnerUserID,
				newLiveBalanceAdjustmentEventID("affiliate-admin-owner-rebate-reversal"),
				extra.Amount,
			)
			cacheCtx, cacheCancel := detachPaymentMoneyContext(moneyCtx, liveBalanceAdjustmentTimeout)
			s.invalidateAffiliateCaches(cacheCtx, extra.OwnerUserID)
			cacheCancel()
		}
	}
	return detail, nil
}

// ReconcileSubsiteOwnerOfflineRebateForAdminBalance re-checks a subsite owner's
// external cash net cap (Lock #2) after an admin balance deduction and reclaims
// any offline funding rebates whose principal now exceeds ownerExtCash.
// Always executes even if affiliate or admin-recharge rebate settings are currently off.
func (s *AffiliateService) ReconcileSubsiteOwnerOfflineRebateForAdminBalance(
	ctx context.Context,
	ownerUserID int64,
	adjustmentID int64,
) (SubsiteOwnerOfflineRebateReversalDetail, error) {
	if s == nil || s.repo == nil || ownerUserID <= 0 {
		return SubsiteOwnerOfflineRebateReversalDetail{}, nil
	}
	reverser, ok := s.repo.(affiliateSubsiteOwnerCashDropReverser)
	if !ok {
		return SubsiteOwnerOfflineRebateReversalDetail{}, nil
	}

	moneyCtx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()

	detail, err := reverser.ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(moneyCtx, ownerUserID, adjustmentID)
	if err != nil {
		return SubsiteOwnerOfflineRebateReversalDetail{}, err
	}
	if detail.OwnerUserID > 0 && detail.BalanceDeducted > 0 {
		syncCommittedLiveBalanceAdjustment(
			s.billingCacheService,
			detail.OwnerUserID,
			newLiveBalanceAdjustmentEventID("affiliate-admin-owner-offline-reversal"),
			-detail.BalanceDeducted,
		)
		cacheCtx, cacheCancel := detachPaymentMoneyContext(moneyCtx, liveBalanceAdjustmentTimeout)
		s.invalidateAffiliateCaches(cacheCtx, detail.OwnerUserID)
		cacheCancel()
	}
	return detail, nil
}

// ReconcileSubsiteOwnerOfflineRebateForCommissionDrop re-checks a subsite
// owner's non-self-operated commission backing after an order refund reverses
// underlying subsite commission, reclaiming any active commission-funded
// (comm:%) offline rebates whose principal now exceeds remaining backing.
// Always executes in a detached money context regardless of current affiliate
// feature flags.
func (s *AffiliateService) ReconcileSubsiteOwnerOfflineRebateForCommissionDrop(
	ctx context.Context,
	subsiteID, ownerUserID int64,
	refID string,
) (SubsiteOwnerOfflineRebateReversalDetail, error) {
	if s == nil || s.repo == nil || subsiteID <= 0 || ownerUserID <= 0 {
		return SubsiteOwnerOfflineRebateReversalDetail{}, nil
	}
	reverser, ok := s.repo.(affiliateSubsiteOwnerCommissionDropReverser)
	if !ok {
		return SubsiteOwnerOfflineRebateReversalDetail{}, nil
	}

	moneyCtx, cancel := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancel()

	detail, err := reverser.ReverseSubsiteOwnerOfflineRebatesForCommissionDrop(moneyCtx, subsiteID, ownerUserID, refID)
	if err != nil {
		return SubsiteOwnerOfflineRebateReversalDetail{}, err
	}
	if detail.OwnerUserID > 0 && (detail.BalanceDeducted > 0 || detail.TotalReversed > 0) {
		if detail.BalanceDeducted > 0 {
			syncCommittedLiveBalanceAdjustment(
				s.billingCacheService,
				detail.OwnerUserID,
				newLiveBalanceAdjustmentEventID("affiliate-subsite-comm-drop-reversal"),
				-detail.BalanceDeducted,
			)
		}
		cacheCtx, cacheCancel := detachPaymentMoneyContext(moneyCtx, liveBalanceAdjustmentTimeout)
		s.invalidateAffiliateCaches(cacheCtx, detail.OwnerUserID)
		cacheCancel()
	}
	return detail, nil
}
