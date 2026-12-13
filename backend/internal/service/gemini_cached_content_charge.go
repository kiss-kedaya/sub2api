package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

type preparedCachedContentChargeKey struct{}
type preparedCachedContentCharge struct{ intent *MediaBillingIntent }

func capturePreparedCachedContentCharge(ctx context.Context, usage *UsageLog, input *recordUsageCoreInput, cost *CostBreakdown, accountRate float64, subscriptionBill bool, subsiteFrozen bool, subsiteEff, subsiteFloor float64, subsiteEligible bool, subsiteSnap *SubsiteSelfOperatedSnapshot) bool {
	capture, ok := ctx.Value(preparedCachedContentChargeKey{}).(*preparedCachedContentCharge)
	if !ok {
		return false
	}
	cmd := buildUsageBillingCommand(usage.RequestID, usage, &postUsageBillingParams{
		Cost: cost, User: input.User, APIKey: input.APIKey, Account: input.Account, Subscription: input.Subscription,
		IsSubscriptionBill: subscriptionBill, AccountRateMultiplier: accountRate, APIKeyService: input.APIKeyService,
		RequestPayloadHash: input.RequestPayloadHash, SubsiteSpreadEligible: subsiteEligible, SubsiteSnapshot: subsiteSnap,
	})
	if cmd == nil {
		return true
	}
	if input.Result == nil || !strings.HasPrefix(cmd.RequestID, GeminiCachedContentUsageRequestIDPrefix) {
		return true
	}
	if input.APIKey == nil || usage.UserID != cmd.UserID {
		return true
	}
	if _, preauth := BalancePreauthorizationGuardFromContext(ctx); preauth && !subscriptionBill && !IsSelfOperatedBonusOnly(subsiteSnap) {
		cmd.BalancePreauthorized = true
	}
	if capture != nil {
		var selfOperated bool
		var selfOperatedMode string
		if subsiteSnap != nil && subsiteSnap.IsSelfOperated {
			selfOperated = true
			selfOperatedMode = subsiteSnap.FundingMode
		}
		capture.intent = &MediaBillingIntent{
			Command:               *cmd,
			Usage:                 *usage,
			QuotaPlatform:         input.QuotaPlatform,
			SubsiteHasFrozenRates: subsiteFrozen,
			SubsiteEffectiveRate:  subsiteEff,
			SubsiteFloorRate:      subsiteFloor,
			SubsiteSpreadEligible: subsiteEligible,
			SubsiteSelfOperated:   selfOperated,
			SubsiteFundingMode:    selfOperatedMode,
			TeamSubsiteID:         teamSubsiteIDFromAPIKey(input.APIKey),
		}
		capture.intent.Usage.User, capture.intent.Usage.APIKey, capture.intent.Usage.Account, capture.intent.Usage.Group, capture.intent.Usage.Subscription = nil, nil, nil, nil, nil
	}
	return true
}

// PrepareCachedContentCharge freezes model prices and the existing multiplier
// rules. It executes no ledger effects and persists no usage row.
func (s *GatewayService) PrepareCachedContentCharge(ctx context.Context, input *RecordUsageInput) (*MediaBillingIntent, error) {
	if input == nil || input.APIKey == nil || input.Account == nil {
		return nil, errors.New("cached content billing identity is missing")
	}
	copyInput := *input
	if copyInput.User == nil {
		copyInput.User = copyInput.APIKey.User
	}
	if copyInput.User == nil {
		return nil, errors.New("cached content billing user is missing")
	}
	capture := &preparedCachedContentCharge{}
	prepareCtx := WithRouteHealthOutcomeSkipped(context.WithValue(ctx, preparedCachedContentChargeKey{}, capture))
	if err := s.RecordUsage(prepareCtx, &copyInput); err != nil {
		return nil, err
	}
	if capture.intent == nil {
		return nil, errors.New("cached content charge could not be prepared")
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		capture.intent.Command.BalanceCost, capture.intent.Command.SubscriptionCost, capture.intent.Command.APIKeyQuotaCost, capture.intent.Command.APIKeyRateLimitCost, capture.intent.Command.AccountQuotaCost = 0, 0, 0, 0, 0
		capture.intent.Command.RequestFingerprint = ""
		capture.intent.Command.Normalize()
	}
	return capture.intent, nil
}

// SetAuthCacheInvalidator wires the API key auth cache invalidator so cached
// content settlements can immediately evict keys whose USD quota becomes exhausted.
func (s *GatewayService) SetAuthCacheInvalidator(inv APIKeyAuthCacheInvalidator) {
	if s == nil {
		return
	}
	if inv == nil {
		s.authCacheInvalidator.Store(nil)
		return
	}
	s.authCacheInvalidator.Store(&inv)
}

func (s *GatewayService) getAuthCacheInvalidator() APIKeyAuthCacheInvalidator {
	if s == nil {
		return nil
	}
	if ptr := s.authCacheInvalidator.Load(); ptr != nil {
		return *ptr
	}
	return nil
}

// ApplyCachedContentCharge replays only frozen, credential-free ledger data.
// A ledger commit followed by a process crash is safe: Apply's durable dedup key
// and UsageLogRepository's unique request key make recovery idempotent.
func (s *GatewayService) ApplyCachedContentCharge(ctx context.Context, intent *MediaBillingIntent) error {
	if s == nil || intent == nil || s.usageBillingRepo == nil || s.usageLogRepo == nil {
		return errors.New("cached content settlement is unavailable")
	}
	cmd := &intent.Command
	if !strings.HasPrefix(cmd.RequestID, GeminiCachedContentUsageRequestIDPrefix) || cmd.RequestID != intent.Usage.RequestID || cmd.UserID != intent.Usage.UserID || cmd.APIKeyID != intent.Usage.APIKeyID || cmd.AccountID != intent.Usage.AccountID {
		return errors.New("cached content charge identity conflict")
	}
	isBonusOnly := intent.SubsiteSelfOperated && intent.SubsiteFundingMode == SubsiteFundingModeBonusOnly
	if !isBonusOnly && !cmd.BalancePreauthorized && cmd.SubscriptionCost <= 0 &&
		cmd.BalanceCost > 0 && (cmd.TeamID == nil || *cmd.TeamID <= 0) {
		if intent.SubsiteSpreadEligible ||
			(intent.SubsiteSelfOperated && intent.SubsiteFundingMode == SubsiteFundingModeBalanceOnly) ||
			(intent.Usage.SubsiteID != nil && *intent.Usage.SubsiteID > 0) {
			cmd.SyncBalanceForSubsiteSpread = true
		} else if !cmd.SyncBalanceForSubsiteSpread && s.subsiteService != nil {
			if sid, sidErr := s.subsiteService.GetUserSubsiteIDCached(ctx, cmd.UserID); sidErr == nil && sid != nil && *sid > 0 {
				cmd.SyncBalanceForSubsiteSpread = true
			}
		}
	}
	result, err := s.usageBillingRepo.Apply(ctx, cmd)
	if err != nil {
		return err
	}
	// Apply all Applied-only accounting side effects (API key quota mirror,
	// exhausted-key auth eviction, rate-limit counters, and user-platform quota)
	// as soon as Apply commits, before guard.Finalize / preauth recovery can fail
	// transiently and return early (a subsequent retry sees Applied=false).
	if result != nil && isBonusOnly && cmd.SubsiteID != nil && *cmd.SubsiteID > 0 && (result.Applied || cmd.SubsiteBonusCost > 0) {
		if s.billingCacheService != nil {
			_ = s.billingCacheService.InvalidateSubsiteBonusBalance(ctx, *cmd.SubsiteID, cmd.UserID)
		} else if s.subsiteService != nil {
			s.subsiteService.InvalidateBonusBalanceCache(ctx, *cmd.SubsiteID, cmd.UserID)
		}
	}
	if result != nil && result.Applied {
		if isBonusOnly {
			intent.Usage.SubsiteBonusDeducted = result.SubsiteBonusDeducted
		}
		if s.billingCacheService != nil && cmd.APIKeyQuotaCost > 0 {
			s.billingCacheService.IncrementAPIKeyQuotaUsage(cmd.APIKeyID, cmd.APIKeyQuotaCost)
		}
		if result.APIKeyQuotaExhausted {
			invalidateExhaustedAPIKeyAuthCache(ctx, s.getAuthCacheInvalidator(), cmd.UserID, cmd.APIKeyID)
		}
		if cmd.TeamID != nil && *cmd.TeamID > 0 {
			if result.TeamBudgetExhausted {
				if teamInv, ok := s.getAuthCacheInvalidator().(interface {
					InvalidateAuthCacheByTeamID(context.Context, int64)
				}); ok {
					teamInv.InvalidateAuthCacheByTeamID(ctx, *cmd.TeamID)
				}
			} else if result.TeamMemberQuotaExhausted {
				if memberInv, ok := s.getAuthCacheInvalidator().(interface {
					InvalidateAuthCacheByTeamAndUserID(context.Context, int64, int64)
				}); ok {
					memberInv.InvalidateAuthCacheByTeamAndUserID(ctx, *cmd.TeamID, cmd.UserID)
				}
			}
		}
		if s.billingCacheService != nil && cmd.APIKeyRateLimitCost > 0 {
			s.billingCacheService.QueueUpdateAPIKeyRateLimitUsage(cmd.APIKeyID, cmd.APIKeyRateLimitCost)
		}
		if s.billingCacheService != nil && s.deferredService != nil && !isBonusOnly {
			// Reuse existing quota/notification updates after the authoritative
			// ledger commit. Subscription counters below are invalidated rather
			// than incremented, so suppress that one optimistic update here.
			key := &APIKey{ID: cmd.APIKeyID, UserID: cmd.UserID, TeamID: cloneInt64Pointer(cmd.TeamID), GroupID: intent.Usage.GroupID}
			cost := &CostBreakdown{ActualCost: intent.Usage.ActualCost, TotalCost: intent.Usage.TotalCost}
			params := &postUsageBillingParams{Cost: cost, User: &User{ID: cmd.UserID}, APIKey: key, Account: &Account{ID: cmd.AccountID, Type: cmd.AccountType}, AccountRateMultiplier: 1, Platform: intent.QuotaPlatform}
			if intent.Usage.AccountRateMultiplier != nil {
				params.AccountRateMultiplier = *intent.Usage.AccountRateMultiplier
			}
			if cmd.SubscriptionID != nil {
				cost.ActualCost = 0
				params.Platform = ""
			}
			// API-key rate counters already updated immediately above.
			key.RateLimit5h = 0
			finalizePostUsageBilling(ctx, params, s.billingDeps(), result, true)
		} else if isBonusOnly && s.deferredService != nil {
			s.deferredService.ScheduleLastUsedUpdate(cmd.AccountID)
		}
		if !result.TeamUsageDailyRecorded {
			cachedUsage := intent.Usage
			if cachedUsage.TeamID == nil && cmd.TeamID != nil {
				cachedUsage.TeamID = cloneInt64Pointer(cmd.TeamID)
			}
			recordTeamUsageDailyBestEffort(ctx, s.teamUsageRecorder, &cachedUsage)
		}
	}
	isSubBill := cmd.SubscriptionID != nil && cmd.BalanceCost <= 0
	spreadSettled := false
	var spreadErr error
	settleCachedSpread := func(skipRollupWhenNoSpread bool) {
		if result == nil || s.subsiteService == nil || isBonusOnly {
			return
		}
		collectedUSD := resolveSubsiteSpreadCollectedAmount(result, intent.Usage.ActualCost, isSubBill)
		spreadSettled = true
		if err := s.subsiteService.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			UserID:                  cmd.UserID,
			IsTeamScope:             cmd.TeamID != nil && *cmd.TeamID > 0,
			TeamID:                  cloneInt64Pointer(cmd.TeamID),
			TeamSubsiteID:           cloneInt64Pointer(intent.TeamSubsiteID),
			GroupID:                 intent.Usage.GroupID,
			SourceType:              SubsiteLedgerSourceUsage,
			SourceRefID:             cmd.RequestID,
			BaseCostUSD:             intent.Usage.TotalCost,
			BilledAmountUSD:         intent.Usage.ActualCost,
			CollectedAmountUSD:      collectedUSD,
			Tokens:                  int64(intent.Usage.TotalTokens()),
			OccurredAt:              intent.Usage.CreatedAt,
			IsSubscription:          isSubBill,
			HasFrozenRates:          intent.SubsiteHasFrozenRates,
			AppliedEffectiveRate:    intent.SubsiteEffectiveRate,
			AppliedFloorRate:        intent.SubsiteFloorRate,
			SpreadEligible:          intent.SubsiteSpreadEligible,
			SelfOperated:            intent.SubsiteSelfOperated,
			SelfOperatedFundingMode: intent.SubsiteFundingMode,
			SkipRollupWhenNoSpread:  skipRollupWhenNoSpread,
		}); err != nil {
			spreadErr = err
		}
	}
	if isBonusOnly {
		if guard, ok := BalancePreauthorizationGuardFromContext(ctx); ok {
			if finalizeErr := guard.Finalize(ctx, cmd.SubsiteBonusCost, cmd.RequestFingerprint); finalizeErr != nil {
				return finalizeErr
			}
		}
	} else if cmd.BalancePreauthorized {
		var (
			finalizeErr error
			live        LiveBalanceResult
			hasLive     bool
		)
		onSettled := func(settled LiveBalanceResult) {
			applyPreauthFinalizedCollection(result, cmd.BalanceCost, settled, true)
			if result != nil && (result.Applied || result.BalanceFinalizationPending) {
				settleCachedSpread(false)
			}
		}
		if guard, ok := BalancePreauthorizationGuardFromContext(ctx); ok {
			finalizeErr = guard.FinalizeWithHook(ctx, cmd.BalanceCost, cmd.RequestFingerprint, onSettled)
			if finalizeErr == nil {
				live, hasLive = guard.FinalizedLiveBalanceResult()
			}
		} else if result != nil && (result.Applied || result.BalanceFinalizationPending) {
			preauthorizer := NewBalancePreauthorizationService(s.cfg, s.billingService, s.billingCacheService, s.usageBillingRepo)
			live, hasLive, finalizeErr = preauthorizer.recoverBalancePreauthorizationWithHook(ctx, BalancePreauthorizationRecord{
				RequestID:          cmd.RequestID,
				APIKeyID:           cmd.APIKeyID,
				UserID:             cmd.UserID,
				TeamID:             cloneInt64Pointer(cmd.TeamID),
				RequestFingerprint: cmd.RequestFingerprint,
				Amount:             cmd.BalanceCost,
				Status:             BalanceSettlementFinalizationPending,
			}, onSettled)
		} else if result != nil && s.subsiteService != nil && !isBonusOnly {
			// Crash/out-of-band recovery fallback: PG settlement already left FinalizationPending
			// before CompleteCharge ran. Read the retained finalized attempt (with wallet_after) and
			// idempotently recover any uncredited spread commission without duplicating zero-spread rollups.
			preauthorizer := NewBalancePreauthorizationService(s.cfg, s.billingService, s.billingCacheService, s.usageBillingRepo)
			if attempt, ok := preauthorizer.readFinalizedAttempt(ctx, cmd.RequestID, cmd.APIKeyID, cmd.UserID, cmd.TeamID); ok {
				applyPreauthFinalizedCollection(result, cmd.BalanceCost, attempt, true)
				settleCachedSpread(true)
			}
		}
		if finalizeErr != nil {
			return finalizeErr
		}
		if !spreadSettled {
			applyPreauthFinalizedCollection(result, cmd.BalanceCost, live, hasLive)
		}
	}
	if !spreadSettled && result != nil {
		if result.Applied || (cmd.BalancePreauthorized && result.BalanceFinalizationPending) {
			settleCachedSpread(false)
		} else if !cmd.BalancePreauthorized {
			// Retry of a non-preauthorized charge whose balance deduction already committed
			// (Applied=false), e.g., after a transient spread credit failure on Attempt 1:
			// idempotently settle any uncredited spread commission before CompleteCharge
			// without duplicating zero-spread usage rollups.
			settleCachedSpread(true)
		}
	}
	if s.billingCacheService != nil && !isBonusOnly {
		if !cmd.BalancePreauthorized {
			if cmd.TeamID != nil && *cmd.TeamID > 0 {
				teamID := *cmd.TeamID
				if result != nil && result.FallbackChargedUserID > 0 {
					syncFallbackOwnerBalanceCache(
						ctx, s.billingCacheService, s.billingDeps().mergeSettlementEnabled(),
						result.FallbackChargedUserID, cmd.BalanceCost, result.NewBalance, "service.gemini_cached_content",
					)
					_ = s.billingCacheService.InvalidateTeamBalance(ctx, teamID)
				} else if result != nil && result.NewBalance != nil && s.billingCacheService.balanceBelowEligibilityThreshold(*result.NewBalance) {
					s.billingCacheService.setTeamBalanceCacheAtMost(ctx, teamID, *result.NewBalance)
				} else if result != nil && result.NewBalance != nil && !s.billingDeps().mergeSettlementEnabled() {
					s.billingCacheService.QueueSetTeamBalance(teamID, *result.NewBalance)
				} else if result != nil && result.Applied && cmd.BalanceCost > 0 {
					s.billingCacheService.deductTeamBalanceCacheRelative(ctx, teamID, cmd.BalanceCost, "service.gemini_cached_content")
				}
			} else if result != nil && result.BalanceSettlementDeferred {
				if result.Applied && cmd.BalanceCost > 0 {
					s.billingCacheService.deductBalanceCacheRelative(ctx, cmd.UserID, cmd.BalanceCost, "service.gemini_cached_content")
				}
			} else if s.billingDeps().mergeSettlementEnabled() {
				if result != nil && result.NewBalance != nil && s.billingCacheService.balanceBelowEligibilityThreshold(*result.NewBalance) {
					s.billingCacheService.setBalanceCacheAtMost(ctx, cmd.UserID, *result.NewBalance)
				} else if result != nil && result.Applied && cmd.BalanceCost > 0 {
					s.billingCacheService.deductBalanceCacheRelative(ctx, cmd.UserID, cmd.BalanceCost, "service.gemini_cached_content")
				}
			} else {
				_ = s.billingCacheService.InvalidateUserBalance(ctx, cmd.UserID)
			}
		}
		if cmd.SubscriptionID != nil && intent.Usage.GroupID != nil {
			_ = s.billingCacheService.InvalidateSubscription(ctx, cmd.UserID, *intent.Usage.GroupID)
		}
	}
	usage := intent.Usage
	if _, err := s.usageLogRepo.Create(ctx, &usage); err != nil {
		return err
	}
	if spreadErr != nil {
		return spreadErr
	}
	return nil
}

// Additional repository contract is separate from legacy metadata fixtures.
// Production implementations must support this contract; no charged operation
// falls back to a non-durable save.
type GeminiCachedContentChargeRepository interface {
	CommitChargedMutation(context.Context, int64, string, time.Time, *MediaBillingIntent) error
	CompleteCharge(context.Context, int64, string) error
	ListPendingCharges(context.Context, int) ([]*GeminiCachedContent, error)
}

func (s *GeminiCachedContentService) SetBillingGateway(gateway *GatewayService) {
	s.billingGateway = gateway
}

func (s *GeminiCachedContentService) SaveCharged(ctx context.Context, record *GeminiCachedContent, intent *MediaBillingIntent) error {
	if _, ok := s.repo.(GeminiCachedContentChargeRepository); !ok {
		return errors.New("durable cached content charges are unsupported")
	}
	if intent == nil {
		return errors.New("cached content charge is missing")
	}
	if intent.Command.UserID != record.UserID || intent.Command.APIKeyID != record.APIKeyID || intent.Command.AccountID != record.AccountID {
		return errors.New("cached content charge owner conflict")
	}
	record.BillingPending, record.ChargeIntent = true, intent
	target := record.ExpireTime
	record.ChargeTargetExpire = &target
	return s.repo.Create(ctx, record)
}

func (s *GeminiCachedContentService) CommitChargedMutation(ctx context.Context, m *GeminiCachedContentMutation, target time.Time, intent *MediaBillingIntent) error {
	repo, ok := s.repo.(GeminiCachedContentChargeRepository)
	if !ok || intent == nil {
		return errors.New("durable cached content charges are unsupported")
	}
	if intent.Command.UserID != m.record.UserID || intent.Command.APIKeyID != m.record.APIKeyID || intent.Command.AccountID != m.record.AccountID {
		return errors.New("cached content charge owner conflict")
	}
	if err := repo.CommitChargedMutation(ctx, m.record.ID, m.token, target, intent); err != nil {
		return err
	}
	m.record.BillingPending, m.record.ChargeIntent, m.record.ChargeTargetExpire = true, intent, &target
	return nil
}

func (s *GeminiCachedContentService) SettleCharge(ctx context.Context, record *GeminiCachedContent) error {
	if record.ChargeIntent == nil {
		return nil
	}
	cmd := &record.ChargeIntent.Command
	if cmd.UserID != record.UserID || cmd.APIKeyID != record.APIKeyID || cmd.AccountID != record.AccountID {
		return errors.New("cached content settlement owner conflict")
	}
	if s.billingGateway == nil {
		return errors.New("cached content billing service is unavailable")
	}
	repo, ok := s.repo.(GeminiCachedContentChargeRepository)
	if !ok {
		return errors.New("durable cached content charges are unsupported")
	}
	if err := s.billingGateway.ApplyCachedContentCharge(ctx, record.ChargeIntent); err != nil {
		return err
	}
	if err := repo.CompleteCharge(ctx, record.ID, record.ChargeIntent.Command.RequestID); err != nil {
		return err
	}
	if record.ChargeTargetExpire != nil {
		record.ExpireTime = *record.ChargeTargetExpire
	}
	record.BillingPending, record.ChargeIntent, record.ChargeTargetExpire = false, nil, nil
	return nil
}

func (s *GeminiCachedContentService) RecoverPendingCharges(ctx context.Context) (int, error) {
	repo, ok := s.repo.(GeminiCachedContentChargeRepository)
	if !ok {
		return 0, nil
	}
	records, err := repo.ListPendingCharges(ctx, geminiCachedContentMutationRecoveryBatch)
	if err != nil {
		return 0, err
	}
	count := 0
	var failures []error
	for _, record := range records {
		workCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.SettleCharge(workCtx, record)
		cancel()
		if err != nil {
			failures = append(failures, err)
		} else {
			count++
		}
	}
	return count, errors.Join(failures...)
}
