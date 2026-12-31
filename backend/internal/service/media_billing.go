package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

type preparedMediaUsageKey struct{}
type asyncImageTaskIDKey struct{}

var ErrMediaBillingPending = errors.New("media billing is pending settlement")

func ContextWithAsyncImageTaskID(ctx context.Context, taskID string) context.Context {
	return context.WithValue(ctx, asyncImageTaskIDKey{}, strings.TrimSpace(taskID))
}

func (s *OpenAIGatewayService) IsImageTaskBillingComplete(ctx context.Context, taskID string) (bool, error) {
	if !s.HasDurableMediaBilling() {
		return false, nil
	}
	job, err := s.mediaBillingJobs.GetMediaBillingJobByID(ctx, "image:"+strings.TrimSpace(taskID))
	if errors.Is(err, ErrMediaBillingJobNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return job.Status == MediaBillingDone, nil
}

type preparedMediaUsage struct{ intent *MediaBillingIntent }

func capturePreparedMediaUsage(ctx context.Context, usage *UsageLog, input *OpenAIRecordUsageInput, cost *CostBreakdown, accountRate float64, subscriptionBill bool, subsiteFrozen bool, subsiteEff, subsiteFloor float64, subsiteEligible bool, subsiteSnap *SubsiteSelfOperatedSnapshot) bool {
	if ctx == nil {
		return false
	}
	capture, ok := ctx.Value(preparedMediaUsageKey{}).(*preparedMediaUsage)
	if !ok {
		return false
	}
	command := buildUsageBillingCommand(usage.RequestID, usage, &postUsageBillingParams{
		Cost: cost, APIKey: input.APIKey, User: input.User, Account: input.Account,
		Subscription: input.Subscription, IsSubscriptionBill: subscriptionBill,
		AccountRateMultiplier: accountRate, APIKeyService: input.APIKeyService,
		RequestPayloadHash: input.RequestPayloadHash, SubsiteSpreadEligible: subsiteEligible,
		SubsiteSnapshot: subsiteSnap,
	})
	if command != nil {
		if _, preauth := BalancePreauthorizationGuardFromContext(ctx); preauth && !IsSelfOperatedBonusOnly(subsiteSnap) {
			command.BalancePreauthorized = true
		}
		var selfOperated bool
		var selfOperatedMode string
		if subsiteSnap != nil && subsiteSnap.IsSelfOperated {
			selfOperated = true
			selfOperatedMode = subsiteSnap.FundingMode
		}
		capture.intent = &MediaBillingIntent{
			Command:               *command,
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
		capture.intent.Usage.User = nil
		capture.intent.Usage.APIKey = nil
		capture.intent.Usage.Account = nil
		capture.intent.Usage.Group = nil
		capture.intent.Usage.Subscription = nil
		if cost != nil {
			amounts := &capture.intent.RawAmounts
			if subscriptionBill {
				amounts[1] = cost.ActualCost
			} else {
				amounts[0] = cost.ActualCost
			}
			if input.APIKeyService != nil && input.APIKey.Quota > 0 {
				amounts[2] = cost.ActualCost
			}
			if input.APIKeyService != nil && input.APIKey.HasRateLimits() {
				amounts[3] = cost.ActualCost
			}
			if input.Account.SupportsAccountQuota() && input.Account.HasAnyQuotaLimit() {
				amounts[4] = cost.TotalCost * accountRate
			}
		}
	}
	return true
}

func (s *OpenAIGatewayService) prepareMediaUsage(ctx context.Context, input *OpenAIRecordUsageInput) (*MediaBillingIntent, error) {
	capture := &preparedMediaUsage{}
	// Synthetic pre-forward billing preparation must never mark a route healthy or claim a probe.
	prepareCtx := WithRouteHealthOutcomeSkipped(context.WithValue(ctx, preparedMediaUsageKey{}, capture))
	if err := s.RecordUsage(prepareCtx, input); err != nil {
		return nil, err
	}
	if capture.intent == nil {
		return nil, errors.New("media usage could not be prepared")
	}
	return capture.intent, nil
}

func (s *OpenAIGatewayService) HasDurableMediaBilling() bool {
	return s != nil && s.mediaBillingJobs != nil && (s.cfg == nil || s.cfg.RunMode != config.RunModeSimple)
}

// RecordMediaUsage makes the immutable charge recoverable before settling it.
// The caller must not publish an asynchronous result until this returns nil.
func (s *OpenAIGatewayService) RecordMediaUsage(ctx context.Context, input *OpenAIRecordUsageInput) error {
	if !s.HasDurableMediaBilling() {
		return s.RecordUsage(ctx, input)
	}
	if input != nil && input.Result != nil {
		s.SettleRouteGroupForwardResult(ctx, nil, input.APIKey, input.OriginalModel, input.Result, input.CyberBlocked)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	intent, err := s.prepareMediaUsage(ctx, input)
	if err != nil {
		return err
	}
	var fundingModePtr *string
	if intent.SubsiteFundingMode != "" {
		m := intent.SubsiteFundingMode
		fundingModePtr = &m
	}
	job := &MediaBillingJob{ID: "media_" + HashUsageRequestPayload([]byte(fmt.Sprintf("%d:%s", intent.Command.APIKeyID, intent.Command.RequestID))), Kind: MediaBillingKindImage,
		UserID: intent.Command.UserID, TeamID: cloneInt64Pointer(intent.Command.TeamID), APIKeyID: intent.Command.APIKeyID, AccountID: intent.Command.AccountID,
		GroupID: derefGroupID(intent.Usage.GroupID), SubsiteID: cloneInt64Pointer(intent.Usage.SubsiteID),
		SubsiteSelfOperated: intent.SubsiteSelfOperated, SubsiteFundingMode: fundingModePtr,
		SubscriptionID: intent.Command.SubscriptionID,
		Status:         MediaBillingReady, Intent: intent, CreatedAt: time.Now(), AvailableAt: time.Now()}
	if taskID, ok := ctx.Value(asyncImageTaskIDKey{}).(string); ok && taskID != "" {
		job.ID = "image:" + taskID
	}
	job, err = s.mediaBillingJobs.CreateMediaBillingJob(ctx, job)
	if err != nil {
		return err
	}
	var owned *BalancePreauthorizationGuard
	if guard, ok := BalancePreauthorizationGuardFromContext(ctx); ok {
		var transferred bool
		owned, transferred = guard.TransferToWorker()
		if !transferred {
			return ErrBalancePreauthorizationOwnershipTransferred
		}
	}
	if err := s.settleMediaBillingJob(ctx, job, owned); err != nil {
		return errors.Join(ErrMediaBillingPending, err)
	}
	return nil
}

func (s *OpenAIGatewayService) settleMediaBillingJob(ctx context.Context, job *MediaBillingJob, guard *BalancePreauthorizationGuard) error {
	if job == nil || job.Intent == nil {
		return errors.New("media settlement intent is missing")
	}
	result, err := s.mediaBillingJobs.ApplyMediaBillingJob(ctx, job.ID)
	if err != nil {
		return err
	}
	job.Status = MediaBillingBilled
	intent := job.Intent
	cmd := &intent.Command
	isBonusOnly := intent.SubsiteSelfOperated && intent.SubsiteFundingMode == SubsiteFundingModeBonusOnly
	// Apply all Applied-only accounting side effects (API key quota mirror,
	// exhausted-key auth eviction, rate-limit counters, and user-platform quota)
	// as soon as ApplyMediaBillingJob commits, before guard.Finalize / preauth
	// recovery can fail transiently and return early (a subsequent retry sees Applied=false).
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
			params := s.mediaBillingPostUsageParams(ctx, job)
			// Balance and subscription caches below are invalidated from the committed
			// ledger; do not enqueue a second subscription increment here.
			params.IsSubscriptionBill = false
			if cmd.SubscriptionID != nil {
				params.Cost.ActualCost = 0
			}
			// API-key rate counters already updated immediately above.
			if params.APIKey != nil {
				params.APIKey.RateLimit5h = 0
			}
			finalizePostUsageBilling(ctx, params, s.billingDeps(), result, true)
		} else if isBonusOnly && s.deferredService != nil {
			s.deferredService.ScheduleLastUsedUpdate(cmd.AccountID)
		}
		if !result.TeamUsageDailyRecorded {
			mediaUsage := intent.Usage
			if mediaUsage.TeamID == nil && cmd.TeamID != nil {
				mediaUsage.TeamID = cloneInt64Pointer(cmd.TeamID)
			}
			recordTeamUsageDailyBestEffort(ctx, s.teamUsageRecorder, &mediaUsage)
		}
	}
	isSubBill := cmd.SubscriptionID != nil && cmd.BalanceCost <= 0
	spreadSettled := false
	var spreadErr error
	settleMediaSpread := func(skipRollupWhenNoSpread bool) {
		if result == nil || s.subsiteService == nil || isBonusOnly {
			return
		}
		collectedUSD := resolveSubsiteSpreadCollectedAmount(result, intent.Usage.ActualCost, isSubBill)
		sourceType := SubsiteLedgerSourceMedia
		if job.Kind == MediaBillingKindGrokVideo {
			sourceType = SubsiteLedgerSourceVideo
		}
		var gidPtr *int64
		if intent.Usage.GroupID != nil {
			gidPtr = intent.Usage.GroupID
		} else if job.GroupID > 0 {
			g := job.GroupID
			gidPtr = &g
		}
		spreadSettled = true
		if err := s.subsiteService.SettleConsumptionSpread(ctx, SubsiteSpreadSettlementInput{
			UserID:                  cmd.UserID,
			IsTeamScope:             cmd.TeamID != nil && *cmd.TeamID > 0,
			TeamID:                  cloneInt64Pointer(cmd.TeamID),
			TeamSubsiteID:           cloneInt64Pointer(intent.TeamSubsiteID),
			GroupID:                 gidPtr,
			SourceType:              sourceType,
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
	if isBonusOnly && guard != nil {
		if finErr := guard.Finalize(ctx, cmd.SubsiteBonusCost, cmd.RequestFingerprint); finErr != nil {
			return finErr
		}
	} else if cmd.BalancePreauthorized {
		var (
			live    LiveBalanceResult
			hasLive bool
		)
		onSettled := func(settled LiveBalanceResult) {
			applyPreauthFinalizedCollection(result, cmd.BalanceCost, settled, true)
			if result != nil && (result.Applied || result.BalanceFinalizationPending) {
				settleMediaSpread(false)
			}
		}
		if guard != nil {
			err = guard.FinalizeWithHook(ctx, cmd.BalanceCost, cmd.RequestFingerprint, onSettled)
			if err == nil {
				live, hasLive = guard.FinalizedLiveBalanceResult()
			}
		} else if result != nil && (result.Applied || result.BalanceFinalizationPending) {
			preauthorizer := NewBalancePreauthorizationService(s.cfg, s.billingService, s.billingCacheService, s.usageBillingRepo)
			live, hasLive, err = preauthorizer.recoverBalancePreauthorizationWithHook(ctx, BalancePreauthorizationRecord{
				RequestID: cmd.RequestID, APIKeyID: cmd.APIKeyID, UserID: cmd.UserID, TeamID: cloneInt64Pointer(cmd.TeamID),
				RequestFingerprint: cmd.RequestFingerprint, Amount: cmd.BalanceCost, Status: BalanceSettlementFinalizationPending,
			}, onSettled)
		} else if result != nil && s.subsiteService != nil && !isBonusOnly {
			// Crash/out-of-band recovery fallback: PG settlement already left FinalizationPending
			// before job completion. Read the retained finalized attempt (with wallet_after) and
			// idempotently recover any uncredited spread commission without duplicating zero-spread rollups.
			preauthorizer := NewBalancePreauthorizationService(s.cfg, s.billingService, s.billingCacheService, s.usageBillingRepo)
			if attempt, ok := preauthorizer.readFinalizedAttempt(ctx, cmd.RequestID, cmd.APIKeyID, cmd.UserID, cmd.TeamID); ok {
				applyPreauthFinalizedCollection(result, cmd.BalanceCost, attempt, true)
				settleMediaSpread(true)
			}
		}
		if err != nil {
			return err
		}
		if !spreadSettled {
			applyPreauthFinalizedCollection(result, cmd.BalanceCost, live, hasLive)
		}
	}
	if !spreadSettled && result != nil {
		if result.Applied || (cmd.BalancePreauthorized && result.BalanceFinalizationPending) {
			settleMediaSpread(false)
		} else if !cmd.BalancePreauthorized {
			// Retry of a non-preauthorized billed media job whose balance deduction already
			// committed (Applied=false), e.g., after a transient spread credit failure on
			// Attempt 1: idempotently settle any uncredited spread commission before
			// CompleteMediaBillingJob without duplicating zero-spread usage rollups.
			settleMediaSpread(true)
		}
	}
	if s.billingCacheService != nil && !isBonusOnly {
		if cmd.TeamID != nil && *cmd.TeamID > 0 {
			teamID := *cmd.TeamID
			if result != nil && result.FallbackChargedUserID > 0 {
				syncFallbackOwnerBalanceCache(
					ctx, s.billingCacheService, s.billingDeps().mergeSettlementEnabled(),
					result.FallbackChargedUserID, cmd.BalanceCost, result.NewBalance, "service.media_billing",
				)
				_ = s.billingCacheService.InvalidateTeamBalance(ctx, teamID)
			} else if result != nil && result.NewBalance != nil && s.billingCacheService.balanceBelowEligibilityThreshold(*result.NewBalance) {
				s.billingCacheService.setTeamBalanceCacheAtMost(ctx, teamID, *result.NewBalance)
			} else if !cmd.BalancePreauthorized {
				if result != nil && result.NewBalance != nil && !s.billingDeps().mergeSettlementEnabled() {
					s.billingCacheService.QueueSetTeamBalance(teamID, *result.NewBalance)
				} else if s.billingDeps().mergeSettlementEnabled() {
					s.syncMediaSettlementBalanceCache(ctx, job, cmd, result)
				} else {
					_ = s.billingCacheService.InvalidateTeamBalance(ctx, teamID)
				}
			}
		} else if result != nil && result.NewBalance != nil && s.billingCacheService.balanceBelowEligibilityThreshold(*result.NewBalance) {
			s.billingCacheService.setBalanceCacheAtMost(ctx, cmd.UserID, *result.NewBalance)
		} else if !cmd.BalancePreauthorized {
			if result != nil && result.BalanceSettlementDeferred {
				if result.Applied && cmd.BalanceCost > 0 {
					s.billingCacheService.deductBalanceCacheRelative(ctx, cmd.UserID, cmd.BalanceCost, "service.media_billing")
				}
			} else if s.billingDeps().mergeSettlementEnabled() {
				s.syncMediaSettlementBalanceCache(ctx, job, cmd, result)
			} else {
				_ = s.billingCacheService.InvalidateUserBalance(ctx, cmd.UserID)
			}
		}
		if cmd.SubscriptionID != nil {
			_ = s.billingCacheService.InvalidateSubscription(ctx, cmd.UserID, job.GroupID)
		}
	}
	if s.usageLogRepo == nil {
		return errors.New("media usage log repository is unavailable")
	}
	usage := intent.Usage
	if _, err := s.usageLogRepo.Create(ctx, &usage); err != nil {
		return err
	}
	if spreadErr != nil {
		return spreadErr
	}
	return s.mediaBillingJobs.CompleteMediaBillingJob(ctx, job.ID)
}

// SetAuthCacheInvalidator wires the API key auth cache invalidator so async
// media settlements can immediately evict keys whose USD quota becomes exhausted.
func (s *OpenAIGatewayService) SetAuthCacheInvalidator(inv APIKeyAuthCacheInvalidator) {
	if s == nil {
		return
	}
	if inv == nil {
		s.authCacheInvalidator.Store(nil)
		return
	}
	s.authCacheInvalidator.Store(&inv)
}

// SetBalancePreauthorizationService wires the shared Redis live_wallet
// preauthorization service so async video reservations unify onto live_wallet
// when PREAUTH=true.
func (s *OpenAIGatewayService) SetBalancePreauthorizationService(svc *BalancePreauthorizationService) {
	if s == nil {
		return
	}
	s.balancePreauthorization = svc
}

func (s *OpenAIGatewayService) getAuthCacheInvalidator() APIKeyAuthCacheInvalidator {
	if s == nil {
		return nil
	}
	if ptr := s.authCacheInvalidator.Load(); ptr != nil {
		return *ptr
	}
	return nil
}

// syncMediaSettlementBalanceCache updates billing:balance:{uid} for synchronous
// media settlements while merge settlement is enabled without invalidating on
// debits or no-op retries (which would resurrect unsettled text/image charges).
func mediaBillingTeamID(job *MediaBillingJob) *int64 {
	if job == nil {
		return nil
	}
	if job.TeamID != nil && *job.TeamID > 0 {
		return cloneInt64Pointer(job.TeamID)
	}
	if job.Intent != nil && job.Intent.Command.TeamID != nil && *job.Intent.Command.TeamID > 0 {
		return cloneInt64Pointer(job.Intent.Command.TeamID)
	}
	if len(job.Snapshot) > 0 {
		var snapshot grokVideoBillingSnapshot
		if json.Unmarshal(job.Snapshot, &snapshot) == nil && snapshot.Unit.Command.TeamID != nil && *snapshot.Unit.Command.TeamID > 0 {
			return cloneInt64Pointer(snapshot.Unit.Command.TeamID)
		}
	}
	return nil
}

func (s *OpenAIGatewayService) syncMediaSettlementBalanceCache(
	ctx context.Context,
	job *MediaBillingJob,
	cmd *UsageBillingCommand,
	result *UsageBillingApplyResult,
) {
	if s == nil || s.billingCacheService == nil || job == nil || cmd == nil || result == nil {
		return
	}
	if cmd.TeamID != nil && *cmd.TeamID > 0 {
		teamID := *cmd.TeamID
		if job.Kind == MediaBillingKindGrokVideo {
			if result.Applied {
				if cmd.SubscriptionID != nil {
					return
				}
				delta := QuantizeUsageBillingAmount(cmd.BalanceCost - job.ReservedAmount)
				if delta > 0 {
					s.billingCacheService.deductTeamBalanceCacheRelative(ctx, teamID, delta, "service.media_billing")
				} else if delta < 0 {
					_ = s.billingCacheService.InvalidateTeamBalance(ctx, teamID)
				}
				return
			}
			if result.NewBalance != nil {
				_ = s.billingCacheService.InvalidateTeamBalance(ctx, teamID)
			}
			return
		}
		if result.Applied && cmd.BalanceCost > 0 {
			s.billingCacheService.deductTeamBalanceCacheRelative(ctx, teamID, cmd.BalanceCost, "service.media_billing")
		}
		return
	}
	if job.Kind == MediaBillingKindGrokVideo {
		if result.Applied {
			if cmd.SubscriptionID != nil {
				return
			}
			delta := QuantizeUsageBillingAmount(cmd.BalanceCost - job.ReservedAmount)
			if delta > 0 {
				s.billingCacheService.deductBalanceCacheRelative(ctx, cmd.UserID, delta, "service.media_billing")
			} else if delta < 0 {
				// Partial hold refund increased users.balance: invalidate so the
				// credit is immediately visible, matching positive outbox deltas.
				_ = s.billingCacheService.InvalidateUserBalance(ctx, cmd.UserID)
			}
			return
		}
		if result.NewBalance != nil {
			// Unclaimed video settlement released the hold back to users.balance.
			_ = s.billingCacheService.InvalidateUserBalance(ctx, cmd.UserID)
		}
		return
	}
	if result.Applied && cmd.BalanceCost > 0 {
		s.billingCacheService.deductBalanceCacheRelative(ctx, cmd.UserID, cmd.BalanceCost, "service.media_billing")
	}
}

func (s *OpenAIGatewayService) mediaBillingPostUsageParams(ctx context.Context, job *MediaBillingJob) *postUsageBillingParams {
	intent, cmd := job.Intent, &job.Intent.Command
	key := &APIKey{ID: cmd.APIKeyID, UserID: cmd.UserID, TeamID: cloneInt64Pointer(cmd.TeamID), GroupID: &job.GroupID}
	if cmd.APIKeyRateLimitCost > 0 {
		key.RateLimit5h = 1
	}
	params := &postUsageBillingParams{Cost: &CostBreakdown{ActualCost: intent.Usage.ActualCost, TotalCost: intent.Usage.TotalCost},
		User: &User{ID: cmd.UserID}, APIKey: key, Account: &Account{ID: cmd.AccountID, Type: cmd.AccountType},
		AccountRateMultiplier: 1, IsSubscriptionBill: cmd.SubscriptionID != nil, Platform: intent.QuotaPlatform}
	if intent.Usage.AccountRateMultiplier != nil {
		params.AccountRateMultiplier = *intent.Usage.AccountRateMultiplier
	}
	if s.balanceNotifyService == nil {
		return params
	}
	// Resolve current notification preferences without putting contact details
	// or account credentials in the durable billing snapshot.
	lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if !params.IsSubscriptionBill && params.Cost.ActualCost > 0 && s.userRepo != nil {
		user, err := s.userRepo.GetByID(lookupCtx, cmd.UserID)
		if err != nil {
			logger.L().Warn("media_billing.notification_user_unavailable", zap.String("job_id", job.ID), zap.Error(err))
		} else if user != nil && user.ID == cmd.UserID {
			params.User = user
		}
	}
	if params.Cost.TotalCost > 0 && params.Account.SupportsAccountQuota() && s.accountRepo != nil {
		account, err := s.accountRepo.GetByID(lookupCtx, cmd.AccountID)
		if err != nil {
			logger.L().Warn("media_billing.notification_account_unavailable", zap.String("job_id", job.ID), zap.Error(err))
		} else if account != nil && account.ID == cmd.AccountID {
			params.Account = account
		}
	}
	return params
}

type grokVideoBillingSnapshot struct {
	Pending                  GrokVideoPendingBilling    `json:"pending"`
	Unit                     MediaBillingIntent         `json:"unit"`
	PerSecond                bool                       `json:"per_second"`
	TokenBilled              bool                       `json:"token_billed,omitempty"`
	DurationUnits            map[int]MediaBillingIntent `json:"duration_units,omitempty"`
	StrictDurationTiers      bool                       `json:"strict_duration_tiers,omitempty"`
	InputImageSurcharge      *MediaBillingIntent        `json:"input_image_surcharge,omitempty"`
	InputVideoPerSecond      *MediaBillingIntent        `json:"input_video_per_second,omitempty"`
	InputVideoConfigured     bool                       `json:"input_video_configured,omitempty"`
	InputVideoReserveSeconds int                        `json:"input_video_reserve_seconds,omitempty"`
}

// VideoCreateAddonPricing carries create-time frozen input-image (#1503) and
// input-reference-video (#1505) add-on parameters resolved from ChannelVideoPricing.
type VideoCreateAddonPricing struct {
	ImageSurcharge           float64
	HasInputVideo            bool
	InputVideoConfigured     bool
	InputVideoUnitPrice      float64
	InputVideoReserveSeconds int
	TimeMultiplier           float64
}

// channelVideoPricingHasInputMediaAddons reports whether a channel video card
// configures input-image surcharge (#1503) or input-reference-video pricing (#1505).
func channelVideoPricingHasInputMediaAddons(vp *ChannelVideoPricing) bool {
	return vp != nil && (vp.InputImagePrice != nil || len(vp.InputVideoPrices) > 0)
}

// ResolveVideoCreateAddonPricing validates and freezes create-time input-image
// surcharge (#1503) and input-reference-video pricing (#1505) BEFORE upstream
// submission so missing output-resolution rates fail fast and mid-flight price
// edits never affect in-flight settlements.
func (s *OpenAIGatewayService) ResolveVideoCreateAddonPricing(
	ctx context.Context,
	billingModel, upstreamModel, provider string,
	apiKey *APIKey,
	info GrokMediaRequestInfo,
	pricingAt time.Time,
) (*VideoCreateAddonPricing, error) {
	out := &VideoCreateAddonPricing{
		HasInputVideo:  info.HasInputVideo,
		TimeMultiplier: 1.0,
	}
	if s == nil {
		return out, nil
	}
	resolved := s.resolveVideoAddonChannelPricing(ctx, billingModel, upstreamModel, provider, apiKey)
	if resolved == nil || resolved.Mode != BillingModeVideo || resolved.channelPricing == nil || resolved.channelPricing.VideoPricing == nil {
		return out, nil
	}
	vp := resolved.channelPricing.VideoPricing
	if provider != VideoProviderMiniMaxH3 || channelVideoPricingHasInputMediaAddons(vp) {
		if tm := resolvedChannelTimeMultiplier(resolved, pricingAt); tm > 0 {
			out.TimeMultiplier = tm
		}
	}
	if img := CalculateVideoInputImageSurcharge(vp, info.TotalInputImageCount()); img.IsPositive() {
		out.ImageSurcharge = img.InexactFloat64()
	}
	if info.HasInputVideo && len(vp.InputVideoPrices) > 0 {
		if provider == VideoProviderMiniMaxH3 && info.ResolutionErr != nil {
			return nil, info.ResolutionErr
		}
		effectiveRes := NormalizeVideoBillingResolutionForProvider(provider, billingModel, info.Resolution)
		unitPrice, configured, matched := LookupInputVideoUnitPrice(vp, provider, billingModel, info.Resolution)
		if configured && !matched {
			return nil, fmt.Errorf("input video price is not configured for output resolution %q", effectiveRes)
		}
		if configured && matched {
			reserveSec := 0
			if vp.InputVideoReserveSeconds != nil && *vp.InputVideoReserveSeconds > 0 {
				reserveSec = *vp.InputVideoReserveSeconds
			}
			if unitPrice > 0 && reserveSec <= 0 {
				return nil, fmt.Errorf("input_video_reserve_seconds must be greater than 0 when input_video_prices has a positive rate")
			}
			out.InputVideoConfigured = true
			out.InputVideoUnitPrice = unitPrice
			out.InputVideoReserveSeconds = reserveSec
		}
	}
	return out, nil
}

func asyncVideoMaxDurationSecondsForProvider(provider string) int {
	if provider == VideoProviderSeedance {
		return SeedanceVideoBillingMaxDurationSeconds
	}
	return VideoBillingMaxDurationSeconds
}

// hasExplicitFreeVideoTier reports whether a BillingModeVideo card explicitly configures
// a zero price for the requested video (either a matched duration_tier with Price == 0
// or an explicitly matched zero-priced resolution interval alongside a positive default),
// distinguishing an intentional free tier from an unconfigured/zero-cost Seedance card.
func (s *OpenAIGatewayService) hasExplicitFreeVideoTier(ctx context.Context, billingModel string, apiKey *APIKey, resolution string, durationSeconds int, withAudio bool) bool {
	resolved := s.resolveOpenAIChannelPricing(ctx, billingModel, apiKey)
	if resolved == nil || resolved.Mode != BillingModeVideo || resolved.channelPricing == nil || resolved.channelPricing.VideoPricing == nil {
		return false
	}
	vp := resolved.channelPricing.VideoPricing
	if tier := matchVideoDurationTier(vp.DurationTiers, resolution, durationSeconds, withAudio); tier != nil {
		return tier.Price == 0
	}
	if s.resolver != nil && strings.TrimSpace(resolution) != "" {
		if price, ok := s.resolver.LookupRequestTierPrice(resolved, resolution); ok && price == 0 && resolved.DefaultPerRequestPrice > 0 {
			return true
		}
	}
	return false
}

// hasEffectiveGroupVideoPriceFallback reports whether the group's dedicated video
// price fields (VideoPrice* / VideoModelPrices) are active for this request rather
// than shadowed by a higher-precedence group ModelPricing card.
func (s *OpenAIGatewayService) hasEffectiveGroupVideoPriceFallback(ctx context.Context, billingModel string, apiKey *APIKey, resolution string) bool {
	if !apiKeyHasConfiguredVideoPrice(apiKey, billingModel, resolution) {
		return false
	}
	resolved := s.resolveOpenAIChannelPricing(ctx, billingModel, apiKey)
	return resolved == nil || resolved.Source != PricingSourceGroup
}

// hasExplicitFreeGroupVideoPrice reports whether an effective (unshadowed) group
// video price field was explicitly configured to 0 by the operator.
func (s *OpenAIGatewayService) hasExplicitFreeGroupVideoPrice(ctx context.Context, billingModel string, apiKey *APIKey, resolution string) bool {
	if !s.hasEffectiveGroupVideoPriceFallback(ctx, billingModel, apiKey, resolution) {
		return false
	}
	price := apiKey.Group.GetVideoPriceForModel(billingModel, resolution)
	return price != nil && *price == 0
}

// resolveStrictDurationTierFallback selects a deterministic non-refund billing
// intent when an async video completed successfully with a duration that does not
// exactly match any frozen tier on a StrictDurationTiers schedule. It prefers the
// nearest valid positive-cost tier in snapshot.DurationUnits (breaking ties toward
// the longer duration so midpoint completions cannot underbill) and falls back to
// the frozen submission-time reserved unit when no positive tier is present.
func resolveStrictDurationTierFallback(snapshot *grokVideoBillingSnapshot, actualSeconds int) (MediaBillingIntent, int, string) {
	bestDur := 0
	bestDist := 0
	var bestIntent MediaBillingIntent
	found := false
	for dur, tierIntent := range snapshot.DurationUnits {
		if tierIntent.Usage.TotalCost <= 0 && tierIntent.Usage.ActualCost <= 0 {
			continue
		}
		dist := dur - actualSeconds
		if dist < 0 {
			dist = -dist
		}
		if !found || dist < bestDist || (dist == bestDist && dur > bestDur) {
			found = true
			bestDur = dur
			bestDist = dist
			bestIntent = tierIntent
		}
	}
	if found {
		return bestIntent, bestDur, "nearest_tier"
	}
	return snapshot.Unit, snapshot.Pending.VideoDurationSeconds, "frozen_reserved_unit"
}

func (s *OpenAIGatewayService) collectAsyncVideoTierDurations(ctx context.Context, billingModel string, apiKey *APIKey) []int {
	seen := make(map[int]struct{})
	if resolved := s.resolveOpenAIChannelPricing(ctx, billingModel, apiKey); resolved != nil &&
		resolved.channelPricing != nil && resolved.channelPricing.VideoPricing != nil {
		for _, tier := range resolved.channelPricing.VideoPricing.DurationTiers {
			if tier.DurationSeconds > 0 {
				seen[tier.DurationSeconds] = struct{}{}
			}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]int, 0, len(seen))
	for sec := range seen {
		out = append(out, sec)
	}
	sort.Ints(out)
	return out
}

type videoMediaIntentTerm struct {
	intent MediaBillingIntent
	factor float64
}

func combineVideoMediaIntents(base MediaBillingIntent, baseFactor float64, seconds int, extras ...videoMediaIntentTerm) MediaBillingIntent {
	i := base
	terms := make([]videoMediaIntentTerm, 0, 1+len(extras))
	terms = append(terms, videoMediaIntentTerm{intent: base, factor: baseFactor})
	terms = append(terms, extras...)

	var rawSums [5]float64
	for n := range rawSums {
		sumDec := decimal.Zero
		for _, t := range terms {
			if t.factor != 0 && t.intent.RawAmounts[n] != 0 {
				sumDec = sumDec.Add(decimal.NewFromFloat(t.intent.RawAmounts[n]).Mul(decimal.NewFromFloat(t.factor)))
			}
		}
		rawSums[n] = sumDec.InexactFloat64()
	}
	i.RawAmounts = rawSums
	for n, amount := range []*float64{&i.Command.BalanceCost, &i.Command.SubscriptionCost, &i.Command.APIKeyQuotaCost,
		&i.Command.APIKeyRateLimitCost, &i.Command.AccountQuotaCost} {
		*amount = QuantizeUsageBillingAmount(rawSums[n])
	}

	sumField := func(extract func(MediaBillingIntent) float64) float64 {
		sumDec := decimal.Zero
		for _, t := range terms {
			v := extract(t.intent)
			if t.factor != 0 && v != 0 {
				sumDec = sumDec.Add(decimal.NewFromFloat(v).Mul(decimal.NewFromFloat(t.factor)))
			}
		}
		return sumDec.InexactFloat64()
	}
	i.Usage.InputCost = sumField(func(m MediaBillingIntent) float64 { return m.Usage.InputCost })
	i.Usage.OutputCost = sumField(func(m MediaBillingIntent) float64 { return m.Usage.OutputCost })
	i.Usage.ImageInputCost = sumField(func(m MediaBillingIntent) float64 { return m.Usage.ImageInputCost })
	i.Usage.ImageOutputCost = sumField(func(m MediaBillingIntent) float64 { return m.Usage.ImageOutputCost })
	i.Usage.CacheCreationCost = sumField(func(m MediaBillingIntent) float64 { return m.Usage.CacheCreationCost })
	i.Usage.CacheReadCost = sumField(func(m MediaBillingIntent) float64 { return m.Usage.CacheReadCost })
	i.Usage.TotalCost = sumField(func(m MediaBillingIntent) float64 { return m.Usage.TotalCost })
	i.Usage.ActualCost = sumField(func(m MediaBillingIntent) float64 { return m.Usage.ActualCost })

	if i.SubsiteSelfOperated && i.SubsiteFundingMode == SubsiteFundingModeBonusOnly {
		i.Command.SubsiteBonusCost = i.Command.BalanceCost
		i.Command.BalanceCost = 0
		i.Usage.ActualCost = i.Command.SubsiteBonusCost
		i.Usage.SubsiteBonusDeducted = i.Command.SubsiteBonusCost
	} else {
		i.Usage.ActualCost = i.Command.BalanceCost + i.Command.SubscriptionCost
	}

	hasAccountStats := false
	accountStatsSum := decimal.Zero
	for _, t := range terms {
		if t.intent.Usage.AccountStatsCost != nil {
			hasAccountStats = true
			if t.factor != 0 && *t.intent.Usage.AccountStatsCost != 0 {
				accountStatsSum = accountStatsSum.Add(decimal.NewFromFloat(*t.intent.Usage.AccountStatsCost).Mul(decimal.NewFromFloat(t.factor)))
			}
		}
	}
	if hasAccountStats {
		value := accountStatsSum.InexactFloat64()
		i.Usage.AccountStatsCost = &value
	} else {
		i.Usage.AccountStatsCost = nil
	}

	i.Usage.VideoDurationSeconds = &seconds
	if i.Command.TeamID != nil && *i.Command.TeamID > 0 {
		i.Command.TeamUsageTotalCost = i.Usage.TotalCost
		i.Command.TeamUsageActualCost = i.Usage.ActualCost
	}
	i.Command.RequestFingerprint = ""
	i.Command.Normalize()
	return i
}

func scaleVideoMediaIntent(unit MediaBillingIntent, factor float64, seconds int) MediaBillingIntent {
	return combineVideoMediaIntents(unit, factor, seconds)
}

// AsyncVideoTokenBilled reports whether an asynchronous video model is charged
// by the upstream-reported completion tokens.
//
// Only Ark Seedance returns a token usage payload, but the operator tariff
// decides the billed unit (#436): a group/channel card with per_request (a fixed
// price per task) or video (a price per output second) mode must take precedence
// over the provider default. Without any operator card the legacy Seedance token
// billing is kept, so an unconfigured deployment still fails closed on missing
// token pricing instead of silently billing zero.
func (s *OpenAIGatewayService) AsyncVideoTokenBilled(ctx context.Context, provider, billingModel string, apiKey *APIKey) bool {
	if provider != VideoProviderSeedance {
		return false
	}
	model := strings.TrimSpace(billingModel)
	if model == "" || apiKey == nil || apiKey.Group == nil {
		return true
	}
	resolved := s.resolveOpenAIChannelPricing(ctx, model, apiKey)
	if resolved == nil {
		return true
	}
	return resolved.Mode == "" || resolved.Mode == BillingModeToken
}

// hasExplicitFreeMiniMaxH3Price reports whether the group's MiniMax-H3 tariff
// explicitly quotes $0 for (seconds, resolution) via QuoteMiniMaxH3Video (e.g.
// minimax-h3: {"per_request": 0} or {"768p": 0}). Missing/invalid pricing returns false.
func hasExplicitFreeMiniMaxH3Price(apiKey *APIKey, seconds int, resolution string) bool {
	if apiKey == nil || apiKey.Group == nil || len(apiKey.Group.VideoModelPrices) == 0 {
		return false
	}
	quote, err := QuoteMiniMaxH3Video(apiKey.Group.VideoModelPrices, seconds, resolution)
	if err != nil {
		normalized := NormalizeVideoModelPrices(apiKey.Group.VideoModelPrices)
		quote, err = QuoteMiniMaxH3Video(normalized, seconds, resolution)
	}
	return err == nil && quote == 0
}

func (s *OpenAIGatewayService) CreateGrokVideoBillingJob(ctx context.Context, input *OpenAIRecordUsageInput, pending GrokVideoPendingBilling) (*MediaBillingJob, error) {
	if !s.HasDurableMediaBilling() {
		return nil, nil
	}
	if pending.Provider == VideoProviderMiniMaxH3 && pending.MiniMaxH3BaseCost == nil {
		return nil, errors.New("MiniMax-H3 video price is not configured")
	}
	copyInput := *input
	result := *input.Result
	result.RequestID = "grok-video-pending:" + uuid.NewString()
	result.ResponseID = result.RequestID
	billingModel := firstNonEmptyString(pending.BillingModel, pending.Model, result.BillingModel, result.Model)
	upstreamModel := firstNonEmptyString(pending.UpstreamModel, result.UpstreamModel)
	result.VideoCount, result.VideoDurationSeconds = 1, 1
	result.VideoProvider = pending.Provider
	result.VideoResolution = NormalizeVideoBillingResolutionForProvider(pending.Provider, billingModel, pending.VideoResolution)
	result.VideoWithAudio = pending.VideoWithAudio
	// Clear input media fields on the output-video probe result so output-video
	// unit/duration scaling stays strictly proportional to output duration while
	// image surcharge (#1503) and input reference video (#1505) are frozen as
	// independent additive intents.
	result.VideoInputImageCount = 0
	result.VideoInputImageSurcharge = nil
	result.VideoHasInputVideo = false
	result.VideoInputSeconds = nil
	result.VideoInputReserveSeconds = 0
	result.VideoInputUnitPrice = nil
	result.VideoTimeMultiplier = nil
	result.VideoAddonsFrozen = false
	result.videoDirectComponentCost = nil

	// Resolve and freeze input-image surcharge (#1503) and input-video pricing (#1505)
	// if not already pre-resolved on pending (covers both handler & direct service callers).
	timeMult := 1.0
	if pending.VideoTimeMultiplier != nil && *pending.VideoTimeMultiplier > 0 {
		timeMult = *pending.VideoTimeMultiplier
	}
	imageSurcharge := 0.0
	if pending.VideoInputImageSurcharge != nil && *pending.VideoInputImageSurcharge > 0 {
		imageSurcharge = *pending.VideoInputImageSurcharge
	}
	inputVideoConfigured := pending.InputVideoConfigured
	inputVideoUnitPrice := 0.0
	if pending.InputVideoUnitPrice != nil && *pending.InputVideoUnitPrice >= 0 {
		inputVideoUnitPrice = *pending.InputVideoUnitPrice
	}
	inputVideoReserveSeconds := pending.InputVideoReserveSeconds
	if !pending.VideoAddonsFrozen {
		addon, addonErr := s.ResolveVideoCreateAddonPricing(ctx, billingModel, upstreamModel, pending.Provider, input.APIKey, GrokMediaRequestInfo{
			Model:           billingModel,
			Resolution:      pending.VideoResolution,
			DurationSeconds: pending.VideoDurationSeconds,
			WithAudio:       pending.VideoWithAudio,
			InputImageCount: pending.VideoInputImageCount,
			HasInputVideo:   pending.HasInputVideo,
		}, input.PricingAt)
		if addonErr != nil {
			return nil, addonErr
		}
		if addon != nil {
			timeMult = addon.TimeMultiplier
			imageSurcharge = addon.ImageSurcharge
			inputVideoConfigured = addon.InputVideoConfigured
			inputVideoUnitPrice = addon.InputVideoUnitPrice
			inputVideoReserveSeconds = addon.InputVideoReserveSeconds
			pending.VideoAddonsFrozen = true
			imgVal := imageSurcharge
			pending.VideoInputImageSurcharge = &imgVal
			if inputVideoConfigured {
				pending.InputVideoConfigured = true
				v := inputVideoUnitPrice
				pending.InputVideoUnitPrice = &v
				pending.InputVideoReserveSeconds = inputVideoReserveSeconds
			}
			tmVal := timeMult
			pending.VideoTimeMultiplier = &tmVal
		}
	}

	// Ark reports completion tokens on completion, but the tariff decides the
	// billed unit. Forcing token billing would reject per_request / video cards
	// at submission time and made Seedance impossible to price per task/second.
	tokenBilled := s.AsyncVideoTokenBilled(ctx, pending.Provider, billingModel, input.APIKey)
	if tokenBilled {
		result.VideoTokenBilling = true
		result.Usage = OpenAIUsage{OutputTokens: 1}
	}
	if pending.Provider == VideoProviderMiniMaxH3 {
		// Output video base cost for MiniMax-H3 multiplies by channel timeMult
		// (default 1.0) while image surcharge (#1503) stays independent of timeMult.
		outputBase := decimal.NewFromFloat(*pending.MiniMaxH3BaseCost)
		if timeMult != 1 {
			outputBase = outputBase.Mul(decimal.NewFromFloat(timeMult))
		}
		outputCost := outputBase.InexactFloat64()
		result.MiniMaxH3BaseCost = &outputCost
		one := 1.0
		result.VideoTimeMultiplier = &one
		result.VideoAddonsFrozen = true
	} else if !tokenBilled {
		// Freeze the create-time channel time multiplier onto the output probe
		// (with zero add-ons since add-ons are priced as separate intents) so
		// output and input-video intents cannot drift across a time-pricing boundary.
		tm := timeMult
		zero := 0.0
		result.VideoTimeMultiplier = &tm
		result.VideoInputImageSurcharge = &zero
		result.VideoAddonsFrozen = true
	}
	copyInput.Result = &result
	seconds := NormalizeVideoBillingDurationSecondsForProvider(pending.Provider, pending.VideoDurationSeconds)
	perSecond := false
	strictDurationTiers := false
	var unit *MediaBillingIntent
	var durationUnits map[int]MediaBillingIntent
	var outputBaseIntent MediaBillingIntent
	var outputBaseFactor float64

	if tokenBilled || pending.Provider == VideoProviderMiniMaxH3 {
		var err error
		unit, err = s.prepareMediaUsage(ctx, &copyInput)
		if err != nil {
			return nil, err
		}
		if unit.Usage.BillingMode == nil || (!tokenBilled && *unit.Usage.BillingMode == string(BillingModeToken)) || (tokenBilled && *unit.Usage.BillingMode != string(BillingModeToken)) {
			return nil, errors.New("asynchronous video requires duration or request pricing")
		}
		explicitFreeMiniMax := pending.Provider == VideoProviderMiniMaxH3 &&
			unit.Usage.TotalCost == 0 &&
			pending.MiniMaxH3BaseCost != nil && *pending.MiniMaxH3BaseCost == 0 &&
			hasExplicitFreeMiniMaxH3Price(input.APIKey, pending.VideoDurationSeconds, result.VideoResolution)
		if unit.Usage.TotalCost <= 0 && !explicitFreeMiniMax {
			return nil, errors.New("asynchronous video price must be greater than zero")
		}
		factor := 1.0
		// Ark's final completion tokens are unknown at submission, but freezing zero
		// lets a $0.01 balance submit unlimited expensive jobs. Reserve a conservative
		// token estimate based on resolution and duration; final settlement captures
		// actual upstream completion tokens and refunds any excess hold.
		if tokenBilled {
			factor = seedanceTokenBillingReserveTokens(pending.VideoResolution, pending.VideoDurationSeconds)
		}
		outputBaseIntent = *unit
		outputBaseFactor = factor
	} else {
		probed := make(map[int]*MediaBillingIntent, 4)
		probeDuration := func(dur int) (*MediaBillingIntent, error) {
			if cached, ok := probed[dur]; ok {
				return cached, nil
			}
			result.VideoDurationSeconds = dur
			intent, err := s.prepareMediaUsage(ctx, &copyInput)
			if err != nil {
				return nil, err
			}
			probed[dur] = intent
			return intent, nil
		}

		exact, err := probeDuration(seconds)
		if err != nil {
			return nil, err
		}
		if exact.Usage.BillingMode == nil || *exact.Usage.BillingMode == string(BillingModeToken) {
			return nil, errors.New("asynchronous video requires duration or request pricing")
		}
		// Every non-token async video provider must carry a positive price for the
		// requested video unless an operator explicitly configured a free tier
		// (0-priced duration_tier, 0-priced resolution tier alongside a positive
		// default, or an unshadowed group video price override set to 0).
		explicitFreeExact := s.hasExplicitFreeVideoTier(ctx, billingModel, input.APIKey, result.VideoResolution, seconds, result.VideoWithAudio) ||
			s.hasExplicitFreeGroupVideoPrice(ctx, billingModel, input.APIKey, result.VideoResolution)
		if exact.Usage.TotalCost <= 0 && !explicitFreeExact {
			return nil, errors.New("asynchronous video price must be greater than zero")
		}

		maxDuration := asyncVideoMaxDurationSecondsForProvider(pending.Provider)
		tierDurations := s.collectAsyncVideoTierDurations(ctx, billingModel, input.APIKey)
		tierDurationSet := make(map[int]struct{}, len(tierDurations))
		for _, d := range tierDurations {
			tierDurationSet[d] = struct{}{}
		}

		// Pick up to two distinct non-tier probe durations strictly within [1, maxDuration]
		// so provider duration clamping can never collapse both probes onto the ceiling.
		nonTierProbes := make([]int, 0, 2)
		for d := 1; d <= maxDuration && len(nonTierProbes) < 2; d++ {
			if _, isTier := tierDurationSet[d]; !isTier {
				nonTierProbes = append(nonTierProbes, d)
			}
		}

		var nonTierUnit *MediaBillingIntent
		if len(nonTierProbes) == 2 {
			p1, p2 := nonTierProbes[0], nonTierProbes[1]
			i1, err := probeDuration(p1)
			if err != nil {
				return nil, err
			}
			i2, err := probeDuration(p2)
			if err != nil {
				return nil, err
			}
			explicitFreeFallback := s.hasExplicitFreeVideoTier(ctx, billingModel, input.APIKey, result.VideoResolution, p1, result.VideoWithAudio) ||
				s.hasEffectiveGroupVideoPriceFallback(ctx, billingModel, input.APIKey, result.VideoResolution)
			perSecond = (i1.Usage.TotalCost > 0 || i1.Usage.ActualCost > 0) &&
				(i2.Usage.TotalCost != i1.Usage.TotalCost || i2.Usage.ActualCost != i1.Usage.ActualCost)
			if i1.Usage.TotalCost > 0 || i1.Usage.ActualCost > 0 || explicitFreeFallback {
				if perSecond && p1 != 1 {
					normalized := scaleVideoMediaIntent(*i1, 1.0/float64(p1), 1)
					for idx := range normalized.RawAmounts {
						normalized.RawAmounts[idx] = i1.RawAmounts[idx] / float64(p1)
					}
					nonTierUnit = &normalized
				} else {
					nonTierUnit = i1
				}
			}
		}

		// Freeze every configured duration_tier intent (and the sole remaining non-tier
		// duration when 1..maxDuration is almost completely covered by tiers) into
		// snapshot.DurationUnits so reservation and settlement honor exact duration tiers.
		if len(tierDurations) > 0 || len(nonTierProbes) == 1 {
			durationUnits = make(map[int]MediaBillingIntent, len(tierDurations)+2)
			for _, d := range tierDurations {
				if d > maxDuration {
					continue
				}
				tierIntent, err := probeDuration(d)
				if err != nil {
					return nil, err
				}
				if tierIntent.Usage.TotalCost > 0 || tierIntent.Usage.ActualCost > 0 ||
					s.hasExplicitFreeVideoTier(ctx, billingModel, input.APIKey, result.VideoResolution, d, result.VideoWithAudio) ||
					s.hasEffectiveGroupVideoPriceFallback(ctx, billingModel, input.APIKey, result.VideoResolution) {
					durationUnits[d] = *tierIntent
				}
			}
			if len(nonTierProbes) == 1 {
				onlyNonTier := nonTierProbes[0]
				onlyIntent, err := probeDuration(onlyNonTier)
				if err != nil {
					return nil, err
				}
				if onlyIntent.Usage.TotalCost > 0 || onlyIntent.Usage.ActualCost > 0 ||
					s.hasExplicitFreeVideoTier(ctx, billingModel, input.APIKey, result.VideoResolution, onlyNonTier, result.VideoWithAudio) ||
					s.hasEffectiveGroupVideoPriceFallback(ctx, billingModel, input.APIKey, result.VideoResolution) {
					durationUnits[onlyNonTier] = *onlyIntent
				}
			}
		}

		// Choose the base non-tier fallback intent for snapshot.Unit.
		// When a card defines only narrow duration tiers without any non-tier fallback,
		// mark StrictDurationTiers so settlement refuses to mischarge unmatched durations.
		if nonTierUnit != nil {
			unit = nonTierUnit
		} else {
			unit = exact
			strictDurationTiers = len(durationUnits) > 0
		}

		// If the submission duration diverges from the baseline (e.g. matches an
		// implicit tier or non-linear rule), freeze it in durationUnits as well.
		baselineTotal := unit.Usage.TotalCost
		baselineActual := unit.Usage.ActualCost
		if perSecond {
			baselineTotal *= float64(seconds)
			baselineActual *= float64(seconds)
		}
		if math.Abs(exact.Usage.TotalCost-baselineTotal) > 1e-9 || math.Abs(exact.Usage.ActualCost-baselineActual) > 1e-9 {
			if durationUnits == nil {
				durationUnits = make(map[int]MediaBillingIntent, 1)
			}
			durationUnits[seconds] = *exact
		}

		if tierIntent, ok := durationUnits[seconds]; ok {
			outputBaseIntent = tierIntent
			outputBaseFactor = 1.0
		} else if perSecond {
			outputBaseIntent = *unit
			outputBaseFactor = float64(seconds)
		} else {
			outputBaseIntent = *unit
			outputBaseFactor = 1.0
		}
	}

	// Freeze independent add-on intents (#1503 input image surcharge & #1505 input video per-second)
	// so reservation and settlement share identical accounting rules and mid-flight price edits
	// never alter in-flight jobs.
	prepareAddonIntent := func(cost float64) (*MediaBillingIntent, error) {
		addonInput := *input
		addonRes := *input.Result
		addonRes.RequestID = "grok-video-pending-addon:" + uuid.NewString()
		addonRes.ResponseID = addonRes.RequestID
		addonRes.VideoCount, addonRes.VideoDurationSeconds = 1, 1
		addonRes.VideoProvider = pending.Provider
		addonRes.VideoResolution = result.VideoResolution
		addonRes.VideoTokenBilling = false
		addonRes.MiniMaxH3BaseCost = nil
		addonRes.videoDirectComponentCost = &cost
		addonInput.Result = &addonRes
		return s.prepareMediaUsage(ctx, &addonInput)
	}
	var (
		inputImageSurchargeIntent *MediaBillingIntent
		inputVideoPerSecondIntent *MediaBillingIntent
		reserveExtras             []videoMediaIntentTerm
	)
	if !tokenBilled {
		if imageSurcharge > 0 {
			var err error
			inputImageSurchargeIntent, err = prepareAddonIntent(imageSurcharge)
			if err != nil {
				return nil, err
			}
			reserveExtras = append(reserveExtras, videoMediaIntentTerm{intent: *inputImageSurchargeIntent, factor: 1.0})
		}
		if inputVideoConfigured && pending.HasInputVideo && inputVideoUnitPrice > 0 {
			perSecCost := decimal.NewFromFloat(inputVideoUnitPrice).Mul(decimal.NewFromFloat(timeMult)).InexactFloat64()
			var err error
			inputVideoPerSecondIntent, err = prepareAddonIntent(perSecCost)
			if err != nil {
				return nil, err
			}
			if inputVideoReserveSeconds > 0 {
				reserveExtras = append(reserveExtras, videoMediaIntentTerm{
					intent: *inputVideoPerSecondIntent,
					factor: float64(inputVideoReserveSeconds),
				})
			}
		}
	}
	estimated := combineVideoMediaIntents(outputBaseIntent, outputBaseFactor, seconds, reserveExtras...)
	reservedAmount := estimated.Command.BalanceCost + estimated.Command.SubsiteBonusCost + estimated.Command.SubscriptionCost
	if tokenBilled && (unit.RawAmounts[0]+unit.RawAmounts[1]) > 0 && reservedAmount <= 0 {
		reservedAmount = QuantizeUsageBillingAmount(minSeedanceTokenReserveUSD)
	}
	snapshot, err := json.Marshal(grokVideoBillingSnapshot{
		Pending:                  pending,
		Unit:                     *unit,
		PerSecond:                perSecond,
		TokenBilled:              tokenBilled,
		DurationUnits:            durationUnits,
		StrictDurationTiers:      strictDurationTiers,
		InputImageSurcharge:      inputImageSurchargeIntent,
		InputVideoPerSecond:      inputVideoPerSecondIntent,
		InputVideoConfigured:     inputVideoConfigured,
		InputVideoReserveSeconds: inputVideoReserveSeconds,
	})
	if err != nil {
		return nil, err
	}
	var fundingModePtr *string
	if unit.SubsiteFundingMode != "" {
		m := unit.SubsiteFundingMode
		fundingModePtr = &m
	}
	isBonusOnly := unit.SubsiteSelfOperated && unit.SubsiteFundingMode == SubsiteFundingModeBonusOnly
	job := &MediaBillingJob{ID: "video_" + uuid.NewString(), Kind: MediaBillingKindGrokVideo,
		UserID: input.User.ID, TeamID: cloneInt64Pointer(unit.Command.TeamID), APIKeyID: input.APIKey.ID, AccountID: input.Account.ID, GroupID: pending.GroupID,
		SubsiteID: cloneInt64Pointer(unit.Usage.SubsiteID), SubsiteSelfOperated: unit.SubsiteSelfOperated, SubsiteFundingMode: fundingModePtr,
		SubscriptionID: unit.Command.SubscriptionID, Status: MediaBillingCreating,
		ReservedAmount: reservedAmount, Snapshot: snapshot,
		CreatedAt: time.Now(), AvailableAt: time.Now().Add(time.Minute)}
	var preauthGuard *BalancePreauthorizationGuard
	if !isBonusOnly && unit.Command.SubscriptionID == nil && reservedAmount > 0 &&
		s.balancePreauthorization != nil && s.balancePreauthorization.RequiresPreauthorization(BillingTypeBalance) {
		preauthGuard, err = s.balancePreauthorization.PreauthorizeDirectPGHoldForTeam(
			ctx,
			"media-video:"+job.ID,
			job.APIKeyID,
			job.UserID,
			job.TeamID,
			reservedAmount,
		)
		if err != nil {
			return nil, err
		}
		if preauthGuard != nil {
			job.PreauthRequestID = preauthGuard.RequestID()
		}
	}
	job, err = s.mediaBillingJobs.CreateMediaBillingJob(ctx, job)
	if preauthGuard != nil {
		if err != nil || job == nil || strings.TrimSpace(job.PreauthRequestID) == "" {
			refundCtx, refundCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if refundErr := preauthGuard.Refund(refundCtx); refundErr != nil && !errors.Is(refundErr, ErrBalancePreauthorizationAlreadyFinalized) {
				logger.L().Warn("media_billing.direct_pg_hold_refund_failed", zap.Error(refundErr))
			}
			refundCancel()
		} else {
			finalizeCtx, finalizeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if finErr := preauthGuard.FinalizeDirectPGHold(finalizeCtx); finErr != nil {
				logger.L().Warn("media_billing.direct_pg_hold_finalize_failed", zap.String("job_id", job.ID), zap.Error(finErr))
			}
			finalizeCancel()
		}
	}
	if err == nil && s.billingCacheService != nil && !isBonusOnly {
		if teamID := mediaBillingTeamID(job); teamID != nil && *teamID > 0 {
			if s.billingDeps().mergeSettlementEnabled() {
				if job != nil && job.SubscriptionID == nil && job.ReservedAmount > 0 {
					s.billingCacheService.deductTeamBalanceCacheRelative(ctx, *teamID, job.ReservedAmount, "service.media_billing")
				}
			} else {
				_ = s.billingCacheService.InvalidateTeamBalance(ctx, *teamID)
			}
		} else if s.billingDeps().mergeSettlementEnabled() {
			if job != nil && job.SubscriptionID == nil && job.ReservedAmount > 0 {
				s.billingCacheService.deductBalanceCacheRelative(ctx, input.User.ID, job.ReservedAmount, "service.media_billing")
			}
		} else {
			_ = s.billingCacheService.InvalidateUserBalance(ctx, input.User.ID)
		}
	}
	return job, err
}

func (s *OpenAIGatewayService) SubmitGrokVideoBillingJob(ctx context.Context, job *MediaBillingJob, taskID string, pending GrokVideoPendingBilling) error {
	if job == nil {
		return nil
	}
	var snapshot grokVideoBillingSnapshot
	if err := json.Unmarshal(job.Snapshot, &snapshot); err != nil {
		return err
	}
	snapshot.Pending = pending
	snapshot.Pending.DurableJobID = job.ID
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return s.mediaBillingJobs.SubmitMediaBillingJob(ctx, job.ID, taskID, payload)
}

func (s *OpenAIGatewayService) FailGrokVideoBillingJob(ctx context.Context, job *MediaBillingJob) error {
	if job == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	result, err := s.mediaBillingJobs.FailMediaBillingJob(ctx, job.ID)
	isBonusOnly := job.SubsiteSelfOperated && job.SubsiteFundingMode != nil && *job.SubsiteFundingMode == SubsiteFundingModeBonusOnly
	if err == nil && s.billingCacheService != nil && !isBonusOnly {
		if !s.billingDeps().mergeSettlementEnabled() || (result != nil && result.Applied && job.SubscriptionID == nil && job.ReservedAmount > 0) {
			if teamID := mediaBillingTeamID(job); teamID != nil && *teamID > 0 {
				_ = s.billingCacheService.InvalidateTeamBalance(ctx, *teamID)
			} else {
				_ = s.billingCacheService.InvalidateUserBalance(ctx, job.UserID)
			}
		}
	}
	return err
}

func (s *OpenAIGatewayService) LoadGrokVideoBillingJob(ctx context.Context, userID, keyID int64, taskID string) (*MediaBillingJob, error) {
	if !s.HasDurableMediaBilling() {
		return nil, nil
	}
	job, err := s.mediaBillingJobs.GetMediaBillingJob(ctx, userID, keyID, taskID)
	if errors.Is(err, ErrMediaBillingJobNotFound) {
		return nil, nil
	}
	return job, err
}

func GrokVideoBillingJobPending(job *MediaBillingJob) (*GrokVideoPendingBilling, error) {
	if job == nil {
		return nil, nil
	}
	var snapshot grokVideoBillingSnapshot
	if err := json.Unmarshal(job.Snapshot, &snapshot); err != nil {
		return nil, err
	}
	pending := snapshot.Pending
	pending.DurableJobID = job.ID
	return &pending, nil
}

func (s *OpenAIGatewayService) SettleGrokVideoBillingJob(ctx context.Context, job *MediaBillingJob, result *OpenAIForwardResult) error {
	if job == nil || result == nil {
		return nil
	}
	if job.Intent == nil && (job.Status == MediaBillingSubmitted || job.Status == MediaBillingReconciliation) {
		switch result.VideoStatus {
		case "failed", "cancelled", "canceled":
			return s.FailGrokVideoBillingJob(ctx, job)
		}
	}
	if result.VideoCount <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if job.Status == MediaBillingDone {
		return nil
	}
	if job.Status == MediaBillingFailed {
		return errors.New("video task was already refunded")
	}
	if job.Intent == nil {
		var snapshot grokVideoBillingSnapshot
		if err := json.Unmarshal(job.Snapshot, &snapshot); err != nil {
			return err
		}
		seconds := result.VideoDurationSeconds
		if snapshot.Pending.Provider == VideoProviderMiniMaxH3 {
			seconds = snapshot.Pending.VideoDurationSeconds
		}
		if seconds <= 0 {
			seconds = snapshot.Pending.VideoDurationSeconds
		}
		seconds = NormalizeVideoBillingDurationSecondsForProvider(snapshot.Pending.Provider, seconds)
		var baseIntent MediaBillingIntent
		baseFactor := 1.0
		if snapshot.TokenBilled {
			if !result.VideoTokenBilling || result.VideoStatus != "succeeded" || result.Usage.OutputTokens < 0 {
				return errors.New("completed video usage is unavailable")
			}
			baseIntent = snapshot.Unit
			baseFactor = float64(result.Usage.OutputTokens)
		} else if tierIntent, ok := snapshot.DurationUnits[seconds]; ok {
			baseIntent = tierIntent
			baseFactor = 1.0
		} else if snapshot.StrictDurationTiers {
			// The video was already generated successfully upstream; never refund a
			// completed video via FailGrokVideoBillingJob on a duration-tier mismatch.
			// Settle deterministically at the nearest valid configured tier (falling
			// back to the frozen submission-time reserved unit) and emit a structured
			// audit warning for operator follow-up.
			fallbackIntent, matchedTierSeconds, fallbackSource := resolveStrictDurationTierFallback(&snapshot, seconds)
			logger.L().Warn("media_billing.strict_duration_tier_unmatched_fallback",
				zap.String("component", "service.media_billing"),
				zap.String("job_id", job.ID),
				zap.String("upstream_task_id", job.UpstreamTaskID),
				zap.String("provider", snapshot.Pending.Provider),
				zap.String("model", snapshot.Pending.BillingModel),
				zap.Int("submitted_duration_seconds", snapshot.Pending.VideoDurationSeconds),
				zap.Int("actual_duration_seconds", seconds),
				zap.Int("fallback_tier_seconds", matchedTierSeconds),
				zap.String("fallback_source", fallbackSource),
				zap.Float64("reserved_amount", job.ReservedAmount),
				zap.Float64("settled_actual_cost", fallbackIntent.Usage.ActualCost),
			)
			baseIntent = fallbackIntent
			baseFactor = 1.0
		} else {
			baseIntent = snapshot.Unit
			if snapshot.PerSecond {
				baseFactor = float64(seconds)
			}
		}
		var extras []videoMediaIntentTerm
		if !snapshot.TokenBilled {
			if snapshot.InputImageSurcharge != nil {
				extras = append(extras, videoMediaIntentTerm{intent: *snapshot.InputImageSurcharge, factor: 1.0})
			}
			if snapshot.InputVideoConfigured && snapshot.Pending.HasInputVideo && snapshot.InputVideoPerSecond != nil {
				inputSeconds := result.VideoInputSeconds
				if inputSeconds == nil && strings.TrimSpace(result.VideoStatus) == "" &&
					snapshot.Pending.Provider == VideoProviderMiniMaxH3 &&
					job.AccountID > 0 && strings.TrimSpace(job.UpstreamTaskID) != "" {
					if account, accErr := s.GetVideoProviderBoundAccount(ctx, job.AccountID, snapshot.Pending.Provider); accErr == nil && account != nil {
						inputSeconds = s.FetchVideoStatusInputSeconds(ctx, account, snapshot.Pending.Provider, job.UpstreamTaskID)
					}
				}
				var settledInputSecs float64
				if inputSeconds != nil && !math.IsNaN(*inputSeconds) && !math.IsInf(*inputSeconds, 0) && *inputSeconds >= 0 {
					settledInputSecs = *inputSeconds
				} else {
					settledInputSecs = float64(snapshot.InputVideoReserveSeconds)
					logger.L().Warn("media_billing.input_video_seconds_fallback_to_reserve",
						zap.String("component", "service.media_billing"),
						zap.String("job_id", job.ID),
						zap.String("upstream_task_id", job.UpstreamTaskID),
						zap.String("provider", snapshot.Pending.Provider),
						zap.String("model", snapshot.Pending.BillingModel),
						zap.Int("reserve_seconds", snapshot.InputVideoReserveSeconds),
					)
				}
				if settledInputSecs > 0 {
					extras = append(extras, videoMediaIntentTerm{intent: *snapshot.InputVideoPerSecond, factor: settledInputSecs})
				}
			}
		}
		intent := combineVideoMediaIntents(baseIntent, baseFactor, seconds, extras...)
		if snapshot.TokenBilled {
			intent.Usage.OutputTokens = result.Usage.OutputTokens
			intent.Usage.VideoCount = 1
			intent.Usage.VideoDurationSeconds = nil
			if result.VideoDurationSeconds > 0 {
				duration := result.VideoDurationSeconds
				intent.Usage.VideoDurationSeconds = &duration
			}
		}
		intent.Command.RequestID = StableGrokVideoBillingRequestID(job.UpstreamTaskID)
		intent.Command.RequestPayloadHash = HashUsageRequestPayload([]byte(job.UpstreamTaskID))
		intent.Command.RequestFingerprint = ""
		intent.Command.Normalize()
		intent.Usage.RequestID = intent.Command.RequestID
		intent.Usage.CreatedAt = time.Now()
		if intent.Command.TeamID != nil && *intent.Command.TeamID > 0 {
			intent.Command.TeamUsageBucketDate = teamUsageBucketDate(intent.Usage.CreatedAt)
			intent.Command.TeamUsageTotalCost = intent.Usage.TotalCost
			intent.Command.TeamUsageActualCost = intent.Usage.ActualCost
		}
		duration := int(time.Since(job.CreatedAt).Milliseconds())
		intent.Usage.DurationMs = &duration
		var err error
		job.Intent, err = s.mediaBillingJobs.PrepareMediaBillingIntent(ctx, job.ID, &intent)
		if err != nil {
			return err
		}
		job.Status = MediaBillingReady
		job.Attempts = 0
	}
	return s.settleMediaBillingJob(ctx, job, nil)
}

type grokMediaBeforePublishKey struct{}
type GrokMediaBeforePublish func(context.Context, *OpenAIForwardResult) error

func ContextWithGrokMediaBeforePublish(ctx context.Context, callback GrokMediaBeforePublish) context.Context {
	return context.WithValue(ctx, grokMediaBeforePublishKey{}, callback)
}

func runGrokMediaBeforePublish(ctx context.Context, result *OpenAIForwardResult) error {
	if callback, ok := ctx.Value(grokMediaBeforePublishKey{}).(GrokMediaBeforePublish); ok && callback != nil {
		if err := callback(ctx, result); err != nil {
			return ErrBillingServiceUnavailable.WithCause(err)
		}
	}
	return nil
}

const (
	mediaBillingRecoveryPollEveryTicks = 12
	mediaBillingMaxJobsPerPass         = 16
	mediaBillingRecoveryReservedJobs   = 4
)

func (s *OpenAIGatewayService) StartMediaBillingWorker() {
	if BackgroundJobsDisabled() {
		return
	}
	if !s.HasDurableMediaBilling() {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mediaBillingCancel = cancel
	s.mediaBillingDone = make(chan struct{})
	go func() {
		defer close(s.mediaBillingDone)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		tickCount := 0
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if tickCount%mediaBillingRecoveryPollEveryTicks == 0 {
				s.recoverMediaBillingJobs(ctx)
			} else {
				s.recoverMediaBillingJobsWithMode(ctx, false)
			}
			tickCount++
		}
	}()
}

func (s *OpenAIGatewayService) recoverMediaBillingJobs(ctx context.Context) {
	s.recoverMediaBillingJobsWithMode(ctx, true)
}

func (s *OpenAIGatewayService) recoverMediaBillingJobsWithMode(ctx context.Context, includeRecovery bool) {
	// Acquire each lease just before processing so slower jobs cannot exhaust
	// the leases of other jobs waiting in the same batch.
	if splitter, ok := s.mediaBillingJobs.(MediaBillingSplitJobLister); ok {
		if !includeRecovery {
			s.drainMediaBillingJobs(ctx, mediaBillingMaxJobsPerPass, splitter.ListActiveMediaBillingJobs)
			return
		}
		activeBudget := mediaBillingMaxJobsPerPass - mediaBillingRecoveryReservedJobs
		activeProcessed := s.drainMediaBillingJobs(ctx, activeBudget, splitter.ListActiveMediaBillingJobs)
		if ctx.Err() != nil {
			return
		}
		recoveryProcessed := s.drainMediaBillingJobs(ctx, mediaBillingMaxJobsPerPass-activeProcessed, splitter.ListRecoveryMediaBillingJobs)
		if activeProcessed == activeBudget && activeProcessed+recoveryProcessed < mediaBillingMaxJobsPerPass && ctx.Err() == nil {
			s.drainMediaBillingJobs(ctx, mediaBillingMaxJobsPerPass-activeProcessed-recoveryProcessed, splitter.ListActiveMediaBillingJobs)
		}
		return
	}
	s.drainMediaBillingJobs(ctx, mediaBillingMaxJobsPerPass, s.mediaBillingJobs.ListMediaBillingJobs)
}

func (s *OpenAIGatewayService) drainMediaBillingJobs(
	ctx context.Context,
	maxJobs int,
	lister func(context.Context, int) ([]*MediaBillingJob, error),
) int {
	processed := 0
	for ; processed < maxJobs && ctx.Err() == nil; processed++ {
		listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		jobs, err := lister(listCtx, 1)
		cancel()
		if err != nil {
			logger.L().Error("media_billing.list_failed", zap.Error(err))
			return processed
		}
		if len(jobs) == 0 {
			return processed
		}
		for _, job := range jobs {
			if ctx.Err() != nil {
				return processed
			}
			workCtx, stop := context.WithTimeout(ctx, 30*time.Second)
			if job.Status == MediaBillingCreating {
				if !job.CreatedAt.IsZero() && time.Since(job.CreatedAt) >= mediaBillingCreatingGrace {
					// The freeze happened but the task was never submitted upstream;
					// nothing was delivered, so return the whole reservation.
					err = s.FailGrokVideoBillingJob(workCtx, job)
				}
			} else if job.Intent != nil {
				err = s.settleMediaBillingJob(workCtx, job, nil)
			} else if grokVideoAutomaticPollExpired(job, time.Now()) {
				err = s.reconcileGrokVideoBillingJob(workCtx, job, "automatic_poll_expired")
			} else {
				err = s.pollGrokVideoBillingJob(workCtx, job)
			}
			stop()
			if err != nil {
				logger.L().Warn("media_billing.retry", zap.String("job_id", job.ID), zap.Error(err))
				if shouldAbandonMediaBillingSettlement(job, err) {
					abandonCtx, abandonCancel := context.WithTimeout(ctx, 3*time.Second)
					abandoned, abandonErr := s.mediaBillingJobs.AbandonMediaBillingJob(abandonCtx, job.ID)
					abandonCancel()
					if abandonErr == nil {
						if abandoned {
							logger.L().Error("media_billing.settlement_abandoned_reconciliation_required",
								zap.String("job_id", job.ID),
								zap.String("kind", job.Kind),
								zap.Int64("user_id", job.UserID),
								zap.Int64("api_key_id", job.APIKeyID),
								zap.Int("attempts", job.Attempts+1),
								zap.Float64("reserved_amount", job.ReservedAmount),
								zap.Error(err),
							)
							continue
						}
					} else {
						logger.L().Warn("media_billing.abandon_failed", zap.String("job_id", job.ID), zap.Error(abandonErr))
					}
				}
			}
			retryCtx, retryCancel := context.WithTimeout(ctx, 3*time.Second)
			delay := mediaBillingRecoveryDelay(job, err)
			_ = s.mediaBillingJobs.RetryMediaBillingJob(retryCtx, job.ID, delay)
			retryCancel()
		}
	}
	return processed
}

const (
	// This is the gateway's automatic polling budget, not a guarantee about
	// how long a provider retains a video. Unknown outcomes retain their hold
	// until completion or failure is actually observed.
	grokVideoAutomaticPollMaxAge = 24 * time.Hour
	grokVideoMissingTaskGrace    = 5 * time.Minute
	// A job stuck in "creating" never reached the provider; refund after this.
	mediaBillingCreatingGrace = 10 * time.Minute

	minSeedanceTokenReserveUSD                 = 0.01
	seedanceTokenReserveDefaultDurationSeconds = 10
	seedanceTokensPerSecond480P                = 11_000
	seedanceTokensPerSecond720P                = 24_000
	seedanceTokensPerSecond1080P               = 50_000

	mediaBillingBalanceWithholdingMaxAttempts = 6
	mediaBillingTerminalSettlementMaxAttempts = 3
)

var mediaBillingSettlementBackoff = []time.Duration{
	1 * time.Minute,
	2 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	60 * time.Minute,
}

func seedanceTokenBillingReserveTokens(resolution string, durationSeconds int) float64 {
	seconds := durationSeconds
	if seconds <= 0 {
		seconds = seedanceTokenReserveDefaultDurationSeconds
	} else {
		seconds = NormalizeVideoBillingDurationSecondsForProvider(VideoProviderSeedance, seconds)
	}
	var tokensPerSecond float64
	if strings.TrimSpace(resolution) == "" {
		// Unspecified resolution must not fold down to 480p; reserve conservatively at 720p.
		tokensPerSecond = seedanceTokensPerSecond720P
	} else if normalized, ok := LookupVideoBillingResolution(resolution); ok {
		switch normalized {
		case VideoBillingResolution480P:
			tokensPerSecond = seedanceTokensPerSecond480P
		case VideoBillingResolution1080P:
			tokensPerSecond = seedanceTokensPerSecond1080P
		default:
			tokensPerSecond = seedanceTokensPerSecond720P
		}
	} else {
		// Unknown/higher resolution conservatively defaults to at least 720p.
		tokensPerSecond = seedanceTokensPerSecond720P
	}
	return tokensPerSecond * float64(seconds)
}

func shouldAbandonMediaBillingSettlement(job *MediaBillingJob, err error) bool {
	if job == nil || err == nil || job.Status != MediaBillingReady || job.Intent == nil {
		return false
	}
	failedAttempts := job.Attempts + 1
	switch {
	case errors.Is(err, ErrBalanceWithholdingFailed):
		return failedAttempts >= mediaBillingBalanceWithholdingMaxAttempts
	case errors.Is(err, ErrUsageBillingRequestConflict),
		errors.Is(err, ErrSubscriptionInvalid),
		errors.Is(err, ErrMediaBillingJobNotFound):
		return failedAttempts >= mediaBillingTerminalSettlementMaxAttempts
	default:
		// Generic transient DB/network errors stay on bounded 60m exponential backoff
		// rather than abandoning paid revenue.
		return false
	}
}

func grokVideoAutomaticPollExpired(job *MediaBillingJob, now time.Time) bool {
	return job != nil && job.Kind == MediaBillingKindGrokVideo &&
		job.Status == MediaBillingSubmitted && job.Intent == nil &&
		(job.CreatedAt.IsZero() || !now.Before(job.CreatedAt.Add(grokVideoAutomaticPollMaxAge)))
}

func mediaBillingRecoveryDelay(job *MediaBillingJob, err error) time.Duration {
	if err == nil {
		return 15 * time.Second
	}
	if job != nil && job.Kind == MediaBillingKindGrokVideo && job.Status == MediaBillingSubmitted && job.Intent == nil {
		// Attempts counts all polls, including successful pending observations.
		// Use it only to pace retries, never as evidence that a task failed.
		attempts := job.Attempts
		delay := time.Minute
		for attempts > 0 && delay < 15*time.Minute {
			delay *= 2
			attempts--
		}
		if delay > 15*time.Minute {
			delay = 15 * time.Minute
		}
		return delay
	}
	attempts := 0
	if job != nil && job.Attempts > 0 {
		attempts = job.Attempts
	}
	if attempts >= len(mediaBillingSettlementBackoff) {
		attempts = len(mediaBillingSettlementBackoff) - 1
	}
	return mediaBillingSettlementBackoff[attempts]
}

func (s *OpenAIGatewayService) reconcileGrokVideoBillingJob(ctx context.Context, job *MediaBillingJob, reason string) error {
	if err := s.mediaBillingJobs.ReconcileMediaBillingJob(ctx, job.ID); err != nil {
		return err
	}
	logger.L().Warn("media_billing.reconciliation_required", zap.String("job_id", job.ID), zap.String("reason", reason))
	return nil
}

type mediaStatusWriter struct {
	headers http.Header
	body    []byte
	status  int
}

func (w *mediaStatusWriter) Header() http.Header    { return w.headers }
func (w *mediaStatusWriter) WriteHeader(status int) { w.status = status }
func (w *mediaStatusWriter) Write(body []byte) (int, error) {
	if len(w.body)+len(body) > 1<<20 {
		return 0, errors.New("video status too large")
	}
	w.body = append(w.body, body...)
	return len(body), nil
}

// settleSucceededVideoStatus converts a terminal "succeeded" status into a
// settlement. Some providers report success without embedding the asset URL, so
// the previous implementation kept the hold until reconciliation even though
// the video existed; this settles the actual duration and releases the rest.
func (s *OpenAIGatewayService) settleSucceededVideoStatus(ctx context.Context, job *MediaBillingJob, body []byte) error {
	var status struct {
		Duration float64 `json:"duration"`
		Seconds  float64 `json:"seconds"`
		Usage    struct {
			OutputTokens float64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &status); err != nil {
		return err
	}
	seconds := int(status.Duration)
	if seconds <= 0 {
		seconds = int(status.Seconds)
	}
	result := &OpenAIForwardResult{
		VideoStatus:          "succeeded",
		VideoCount:           1,
		VideoDurationSeconds: seconds,
		VideoInputSeconds:    parseVideoUsageInputSeconds(body),
	}
	if status.Usage.OutputTokens > 0 {
		result.VideoTokenBilling = true
		result.Usage.OutputTokens = int(status.Usage.OutputTokens)
	}
	return s.SettleGrokVideoBillingJob(ctx, job, result)
}

// FetchVideoStatusInputSeconds queries the provider's status endpoint once to
// recover upstream usage.input_seconds (#1505) when completion is first observed
// on a binary /content download that carries no usage metadata.
func (s *OpenAIGatewayService) FetchVideoStatusInputSeconds(
	ctx context.Context,
	account *Account,
	provider, taskID string,
) *float64 {
	if s == nil || account == nil || strings.TrimSpace(taskID) == "" {
		return nil
	}
	endpoint := GrokMediaEndpointVideoStatus
	switch provider {
	case VideoProviderSeedance:
		endpoint = SeedanceEndpointStatus
	case VideoProviderMiniMaxH3:
		endpoint = MiniMaxH3EndpointStatus
	}
	// Strip any caller-installed before-publish settlement hook to prevent recursion.
	statusCtx, cancel := context.WithTimeout(ContextWithGrokMediaBeforePublish(ctx, nil), 10*time.Second)
	defer cancel()
	writer := &mediaStatusWriter{headers: make(http.Header)}
	c, _ := gin.CreateTestContext(writer)
	req, err := http.NewRequestWithContext(statusCtx, http.MethodGet, "/v1/videos/"+taskID, nil)
	if err != nil {
		return nil
	}
	c.Request = req
	statusResult, err := s.ForwardGrokMedia(statusCtx, c, account, endpoint, taskID, nil, "")
	if err != nil {
		return nil
	}
	if statusResult != nil && statusResult.VideoInputSeconds != nil &&
		!math.IsNaN(*statusResult.VideoInputSeconds) && !math.IsInf(*statusResult.VideoInputSeconds, 0) &&
		*statusResult.VideoInputSeconds >= 0 {
		v := *statusResult.VideoInputSeconds
		return &v
	}
	if parsed := parseVideoUsageInputSeconds(writer.body); parsed != nil &&
		!math.IsNaN(*parsed) && !math.IsInf(*parsed, 0) && *parsed >= 0 {
		v := *parsed
		return &v
	}
	return nil
}

func (s *OpenAIGatewayService) pollGrokVideoBillingJob(ctx context.Context, job *MediaBillingJob) error {
	if job.Kind != MediaBillingKindGrokVideo || job.UpstreamTaskID == "" {
		return errors.New("video job has no upstream task")
	}
	pending, err := GrokVideoBillingJobPending(job)
	if err != nil || pending == nil {
		return errors.New("video billing snapshot is invalid")
	}
	account, err := s.GetVideoProviderBoundAccount(ctx, job.AccountID, pending.Provider)
	if err != nil {
		return err
	}
	writer := &mediaStatusWriter{headers: make(http.Header)}
	c, _ := gin.CreateTestContext(writer)
	c.Request, err = http.NewRequestWithContext(ctx, http.MethodGet, "/v1/videos/"+job.UpstreamTaskID, nil)
	if err != nil {
		return err
	}
	endpoint := GrokMediaEndpointVideoStatus
	if pending.Provider == VideoProviderSeedance {
		endpoint = SeedanceEndpointStatus
	}
	if pending.Provider == VideoProviderMiniMaxH3 {
		endpoint = MiniMaxH3EndpointStatus
	}
	result, err := s.ForwardGrokMedia(ctx, c, account, endpoint, job.UpstreamTaskID, nil, "")
	if err != nil {
		// The forwarding context carries the provider's status before any
		// client error envelope or passthrough rule can rewrite it. A missing
		// task may be briefly inconsistent after creation; do not quarantine
		// it during that grace period, and never infer a refund from a 404.
		status := c.GetInt(OpsUpstreamStatusCodeKey)
		if job.Intent == nil &&
			(status == http.StatusNotFound || status == http.StatusGone) &&
			!job.CreatedAt.IsZero() && time.Since(job.CreatedAt) >= grokVideoMissingTaskGrace {
			switch job.Status {
			case MediaBillingSubmitted:
				return s.reconcileGrokVideoBillingJob(ctx, job, "upstream_task_missing")
			case MediaBillingReconciliation:
				// A reconciled job whose upstream task is still missing has
				// no completion evidence left to wait for. Release the hold
				// instead of retrying the same 404 forever.
				return s.FailGrokVideoBillingJob(ctx, job)
			}
		}
		return err
	}
	if result != nil && result.VideoCount > 0 {
		return s.SettleGrokVideoBillingJob(ctx, job, result)
	}
	var body struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(writer.body, &body) != nil {
		return errors.New("invalid video status response")
	}
	switch strings.ToLower(body.Status) {
	case "failed", "cancelled", "canceled":
		return s.FailGrokVideoBillingJob(ctx, job)
	case "expired":
		// The provider no longer holds the asset, so nothing can be delivered:
		// release the hold instead of parking it in reconciliation forever.
		return s.FailGrokVideoBillingJob(ctx, job)
	case "succeeded", "success", "completed", "finished":
		return s.settleSucceededVideoStatus(ctx, job, writer.body)
	case "pending", "processing", "running", "queued", "in_progress", "":
		return nil
	default:
		return fmt.Errorf("unrecognized video task state")
	}
}
