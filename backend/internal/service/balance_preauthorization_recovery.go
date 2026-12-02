package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
)

// RecoverBalancePreauthorization resumes one durable nonterminal record. It is
// safe to call concurrently across instances because every Redis operation and
// PG transition is idempotent. Callers should source records from
// ListRecoverableBalancePreauthorizations so active requests are not raced.
func (s *BalancePreauthorizationService) RecoverBalancePreauthorization(
	ctx context.Context,
	record BalancePreauthorizationRecord,
) error {
	_, _, err := s.recoverBalancePreauthorizationWithResult(ctx, record)
	return err
}

func (s *BalancePreauthorizationService) recoverBalancePreauthorizationWithResult(
	ctx context.Context,
	record BalancePreauthorizationRecord,
) (LiveBalanceResult, bool, error) {
	if s == nil || s.wallet == nil || s.repo == nil {
		return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(errors.New("balance preauthorization recovery dependency is unavailable"))
	}
	if strings.TrimSpace(record.RequestID) == "" || record.APIKeyID <= 0 || record.UserID <= 0 ||
		record.HoldAmount < 0 || record.Amount < 0 ||
		math.IsNaN(record.HoldAmount) || math.IsInf(record.HoldAmount, 0) ||
		math.IsNaN(record.Amount) || math.IsInf(record.Amount, 0) {
		return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(ErrInvalidBillingPreauthorizationEstimate)
	}
	ctx = nonNilContext(ctx)
	switch record.Status {
	case BalanceSettlementPrepared:
		if err := s.repo.BeginBalancePreauthorizationRefund(ctx, record.RequestID, record.APIKeyID); err != nil {
			return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(err)
		}
		return LiveBalanceResult{}, false, s.recoverBalancePreauthorizationRefund(ctx, record)
	case BalanceSettlementAuthorized:
		if strings.HasPrefix(strings.TrimSpace(record.RequestID), BalancePreauthorizationDirectPGHoldPrefix) {
			// Direct PG holds (batch image / async video) atomically transition
			// Authorized -> FinalizationPending inside the PG balance-freeze tx.
			// Reaching recovery in Authorized therefore proves the process
			// crashed BEFORE the PG hold tx committed, so refunding Redis is
			// exact and avoids charging for a hold that never occurred in PG.
			if err := s.repo.BeginBalancePreauthorizationRefund(ctx, record.RequestID, record.APIKeyID); err != nil {
				return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(err)
			}
			return LiveBalanceResult{}, false, s.recoverBalancePreauthorizationRefund(ctx, record)
		}
		var err error
		record, err = s.reconcileAuthorizedBalancePreauthorizationHold(ctx, record)
		if err != nil {
			return LiveBalanceResult{}, false, err
		}
		// Redis authorization succeeded, but the process may have crashed after
		// returning a successful provider response and before its in-memory usage
		// task reached repo.Apply. The exact spend is unknowable here; refunding
		// would turn that crash window into a free call. Conservatively settle the
		// durable hold. Prepared remains the only state eligible for an abandoned
		// authorization refund.
		record.Amount = QuantizeUsageBillingAmount(record.HoldAmount)
		record.RequestFingerprint = balancePreauthorizationRecoveryHoldFingerprint(record)
		if err := s.repo.BeginBalancePreauthorizationFinalization(
			ctx, record.RequestID, record.APIKeyID, record.Amount, record.RequestFingerprint,
		); err != nil {
			return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(err)
		}
		if record.Amount == 0 {
			return LiveBalanceResult{}, false, s.recoverBalancePreauthorizationRefund(ctx, record)
		}
		return s.recoverBalancePreauthorizationSettlementWithResult(ctx, record)
	case BalanceSettlementFinalizationPending:
		if QuantizeUsageBillingAmount(record.Amount) == 0 {
			return LiveBalanceResult{}, false, s.recoverBalancePreauthorizationRefund(ctx, record)
		}
		return s.recoverBalancePreauthorizationSettlementWithResult(ctx, record)
	default:
		return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(fmt.Errorf("unsupported recoverable balance preauthorization status %d", record.Status))
	}
}

func (s *BalancePreauthorizationService) reconcileAuthorizedBalancePreauthorizationHold(
	ctx context.Context,
	record BalancePreauthorizationRecord,
) (BalancePreauthorizationRecord, error) {
	holdRepo, ok := s.repo.(balancePreauthorizationHoldRepository)
	if !ok {
		return record, balancePreauthorizationUnavailable(errors.New("balance preauthorization hold repository is unavailable"))
	}

	attemptID := BalancePreauthorizationAttemptID(record.RequestID, record.APIKeyID)
	var result LiveBalanceResult
	var err error
	if record.TeamID != nil && *record.TeamID > 0 {
		teamWallet, ok := s.wallet.(TeamLiveBalanceWallet)
		if !ok {
			return record, balancePreauthorizationUnavailable(errors.New("team live balance wallet is unavailable"))
		}
		result, err = teamWallet.ReadTeamLiveBalanceAttempt(ctx, *record.TeamID, attemptID)
	} else {
		reader, ok := s.wallet.(balancePreauthorizationAttemptReader)
		if !ok {
			return record, balancePreauthorizationUnavailable(errors.New("balance preauthorization attempt reader is unavailable"))
		}
		result, err = reader.ReadLiveBalanceAttempt(ctx, record.UserID, attemptID)
	}
	if err != nil {
		return record, balancePreauthorizationUnavailable(err)
	}
	if result.Outcome == LiveBalanceOutcomeNotFound {
		// Preserve the existing fail-closed path. Finalize will also return
		// NotFound, leaving the durable row recoverable instead of inventing state.
		return record, nil
	}
	if !liveBalanceAuthorizationSucceeded(result, record.HoldAmount) {
		// A terminal Redis attempt means finalize/refund won the race. A fresh PG
		// read will expose its durable transition; this stale recovery must stop.
		return record, balancePreauthorizationUnavailable(fmt.Errorf(
			"recover hold returned outcome=%d state=%d",
			result.Outcome,
			result.State,
		))
	}

	cumulativeHold := QuantizeUsageBillingAmount(result.ReservedAmount)
	if err := holdRepo.AdvanceBalancePreauthorizationHold(
		ctx,
		record.RequestID,
		record.APIKeyID,
		cumulativeHold,
	); err != nil {
		return record, balancePreauthorizationUnavailable(err)
	}
	record.HoldAmount = math.Max(record.HoldAmount, cumulativeHold)
	return record, nil
}

func balancePreauthorizationRecoveryHoldFingerprint(record BalancePreauthorizationRecord) string {
	cmd := &UsageBillingCommand{
		UserID:             record.UserID,
		TeamID:             cloneInt64Pointer(record.TeamID),
		APIKeyID:           record.APIKeyID,
		BillingType:        BillingTypeBalance,
		BalanceCost:        QuantizeUsageBillingAmount(record.HoldAmount),
		RequestPayloadHash: "authorized-hold-recovery:v1:" + strings.TrimSpace(record.RequestID) + ":" + strings.TrimSpace(record.AuthorizationFingerprint),
	}
	cmd.Normalize()
	return cmd.RequestFingerprint
}

func (s *BalancePreauthorizationService) recoverBalancePreauthorizationRefund(
	ctx context.Context,
	record BalancePreauthorizationRecord,
) error {
	attemptID := BalancePreauthorizationAttemptID(record.RequestID, record.APIKeyID)
	var result LiveBalanceResult
	var err error
	if record.TeamID != nil && *record.TeamID > 0 {
		teamWallet, ok := s.wallet.(TeamLiveBalanceWallet)
		if !ok {
			return balancePreauthorizationUnavailable(errors.New("team live balance wallet is unavailable"))
		}
		result, err = teamWallet.RefundTeamLiveBalance(ctx, *record.TeamID, attemptID)
	} else {
		result, err = s.wallet.RefundLiveBalance(ctx, record.UserID, attemptID)
	}
	if err != nil {
		return balancePreauthorizationUnavailable(err)
	}
	// NotFound is safe here: live attempts no longer expire. It means no hold was
	// ever created (prepared crash) or Redis lost the whole wallet, while PG has
	// not deducted this request's amount.
	if result.Outcome != LiveBalanceOutcomeNotFound && !liveBalanceRefundSucceeded(result) {
		return balancePreauthorizationUnavailable(fmt.Errorf("recover refund returned outcome=%d state=%d", result.Outcome, result.State))
	}
	if err := s.repo.CompleteBalancePreauthorizationRefund(ctx, record.RequestID, record.APIKeyID); err != nil {
		return balancePreauthorizationUnavailable(err)
	}
	return nil
}

func (s *BalancePreauthorizationService) recoverBalancePreauthorizationSettlementWithResult(
	ctx context.Context,
	record BalancePreauthorizationRecord,
) (LiveBalanceResult, bool, error) {
	actual := QuantizeUsageBillingAmount(record.Amount)
	if strings.TrimSpace(record.RequestFingerprint) == "" {
		return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(ErrInvalidBillingPreauthorizationEstimate)
	}
	attemptID := BalancePreauthorizationAttemptID(record.RequestID, record.APIKeyID)
	var result LiveBalanceResult
	var err error
	if record.TeamID != nil && *record.TeamID > 0 {
		teamWallet, ok := s.wallet.(TeamLiveBalanceWallet)
		if !ok {
			return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(errors.New("team live balance wallet is unavailable"))
		}
		result, err = teamWallet.FinalizeTeamLiveBalance(ctx, *record.TeamID, attemptID, actual)
	} else {
		result, err = s.wallet.FinalizeLiveBalance(ctx, record.UserID, attemptID, actual)
	}
	if err != nil {
		return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(err)
	}
	if !liveBalanceFinalizationSucceeded(result, actual) {
		return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(fmt.Errorf("recover settlement returned outcome=%d state=%d", result.Outcome, result.State))
	}
	if err := s.repo.CompleteBalancePreauthorizationSettlement(ctx, record.RequestID, record.APIKeyID); err != nil {
		return LiveBalanceResult{}, false, balancePreauthorizationUnavailable(err)
	}
	return result, true, nil
}
