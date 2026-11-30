package service

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

// SetTeamRepository injects TeamRepository after NewBillingCacheService construction
// so existing callers and test constructors remain backward compatible.
func (s *BillingCacheService) SetTeamRepository(teamRepo TeamRepository) {
	if s != nil {
		s.teamRepo = teamRepo
	}
}

// GetTeamBalance reads the spendable team balance from Redis live team wallet (when
// preauthorization holds are active), short-lived billing:team_balance cache, or PG fallback.
func (s *BillingCacheService) GetTeamBalance(ctx context.Context, teamID int64) (float64, error) {
	if s == nil || teamID <= 0 {
		return 0, fmt.Errorf("invalid team id: %d", teamID)
	}
	if s.cfg != nil && s.cfg.RunMode == config.RunModeSimple {
		return 0, nil
	}
	useLiveBalance := s.cfg == nil ||
		(s.cfg.RunMode != config.RunModeSimple && s.BalanceHoldEnabled(ctx))
	if useLiveBalance && s.cache != nil {
		if liveWallet, ok := s.cache.(TeamLiveBalanceWallet); ok {
			liveBalance, exists, err := liveWallet.GetTeamLiveBalance(ctx, teamID)
			if err != nil {
				return 0, fmt.Errorf("get live team balance: %w", err)
			}
			if exists {
				return liveBalance, nil
			}
		}
	}

	if teamCache, ok := s.cache.(TeamBalanceCache); ok && s.cache != nil {
		balance, err := teamCache.GetTeamBalance(ctx, teamID)
		if err == nil {
			return balance, nil
		}
	}

	value, err, _ := s.teamBalanceLoadSF.Do(strconv.FormatInt(teamID, 10), func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.Background(), balanceLoadTimeout)
		defer cancel()

		localGen := s.currentLocalTeamBalanceGen(teamID)
		var redisGen int64
		var hasRedisGen bool
		var genReadFailed bool
		if genCache, ok := s.cache.(TeamBalanceGenerationCache); ok && s.cache != nil {
			if g, genErr := genCache.GetTeamBalanceGeneration(loadCtx, teamID); genErr == nil {
				redisGen = g
				hasRedisGen = true
			} else {
				genReadFailed = true
			}
		}

		balance, err := s.getTeamBalanceFromDB(loadCtx, teamID)
		if err != nil {
			return nil, err
		}

		if genReadFailed {
			return balance, nil
		}
		_ = s.enqueueCacheWrite(cacheWriteTask{
			kind:            cacheWriteSetTeamBalance,
			teamID:          teamID,
			balance:         balance,
			localTeamBalGen: localGen,
			redisTeamBalGen: redisGen,
			hasRedisTeamGen: hasRedisGen,
		})
		return balance, nil
	})
	if err != nil {
		return 0, err
	}
	balance, ok := value.(float64)
	if !ok {
		return 0, fmt.Errorf("unexpected team balance type: %T", value)
	}
	return balance, nil
}

type teamSpendableBalanceReader interface {
	GetTeamEffectiveBalance(ctx context.Context, teamID int64) (float64, error)
}

func (s *BillingCacheService) getTeamBalanceFromDB(ctx context.Context, teamID int64) (float64, error) {
	if s.teamRepo == nil {
		return 0, fmt.Errorf("team repository unavailable for team %d", teamID)
	}
	if s.mergeSettlementEnabled() {
		if reader, ok := s.teamRepo.(teamSpendableBalanceReader); ok {
			balance, err := reader.GetTeamEffectiveBalance(ctx, teamID)
			if err != nil {
				return 0, fmt.Errorf("get team effective balance: %w", err)
			}
			return balance, nil
		}
	}
	team, err := s.teamRepo.GetTeamByID(ctx, teamID)
	if err != nil {
		return 0, fmt.Errorf("get team balance: %w", err)
	}
	return team.Balance, nil
}

func (s *BillingCacheService) currentLocalTeamBalanceGen(teamID int64) int64 {
	if s == nil || teamID <= 0 {
		return 0
	}
	v, ok := s.teamBalanceGen.Load(teamID)
	if !ok {
		return 0
	}
	counter, ok := v.(*atomic.Int64)
	if !ok || counter == nil {
		return 0
	}
	return counter.Load()
}

func (s *BillingCacheService) bumpLocalTeamBalanceGen(teamID int64) {
	if s == nil || teamID <= 0 {
		return
	}
	v, _ := s.teamBalanceGen.LoadOrStore(teamID, &atomic.Int64{})
	if counter, ok := v.(*atomic.Int64); ok && counter != nil {
		counter.Add(1)
	}
}

func (s *BillingCacheService) setTeamBalanceCacheIfAbsent(ctx context.Context, teamID int64, balance float64) {
	teamCache, ok := s.cache.(TeamBalanceCache)
	if !ok || s.cache == nil {
		return
	}
	if err := teamCache.SetTeamBalanceIfAbsent(ctx, teamID, balance); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: set-if-absent team balance cache failed for team %d: %v", teamID, err)
	}
}

func (s *BillingCacheService) setTeamBalanceCacheIfAbsentAtGeneration(
	ctx context.Context,
	teamID int64,
	balance float64,
	localGen int64,
	redisGen int64,
	hasRedisGen bool,
) {
	if s.currentLocalTeamBalanceGen(teamID) != localGen {
		return
	}
	if genCache, ok := s.cache.(TeamBalanceGenerationCache); ok && s.cache != nil && hasRedisGen {
		if err := genCache.SetTeamBalanceIfAbsentAtGeneration(ctx, teamID, balance, redisGen); err != nil {
			logger.LegacyPrintf("service.billing_cache", "Warning: generation-guarded team balance cache update failed for team %d: %v", teamID, err)
		}
		return
	}
	s.setTeamBalanceCacheIfAbsent(ctx, teamID, balance)
}

func (s *BillingCacheService) setTeamBalanceCacheAtMost(ctx context.Context, teamID int64, balance float64) {
	s.bumpLocalTeamBalanceGen(teamID)
	teamCache, ok := s.cache.(TeamBalanceCache)
	if !ok || s.cache == nil {
		return
	}
	targetBalance := balance
	if s.teamRepo != nil {
		dbBalance, err := s.getTeamBalanceFromDB(ctx, teamID)
		if err != nil {
			logger.LegacyPrintf("service.billing_cache", "Warning: skipped team balance monotonic publish for team %d after DB read failure: %v", teamID, err)
			return
		}
		if dbBalance > balance {
			// A newer deposit/credit raised the ledger balance above our snapshot; never restore the older lower balance.
			return
		}
		targetBalance = dbBalance
	}
	if err := teamCache.SetTeamBalanceAtMost(ctx, teamID, targetBalance); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: monotonic team balance cache update failed for team %d: %v", teamID, err)
	}
}

func (s *BillingCacheService) setTeamBalanceCacheAtMostFenced(
	ctx context.Context,
	teamID int64,
	balance float64,
	localGen int64,
	redisGen int64,
	hasRedisGen bool,
) {
	if s.currentLocalTeamBalanceGen(teamID) != localGen {
		return
	}
	teamCache, ok := s.cache.(TeamBalanceCache)
	if !ok || s.cache == nil {
		return
	}
	targetBalance := balance
	if s.teamRepo != nil {
		dbBalance, err := s.getTeamBalanceFromDB(ctx, teamID)
		if err != nil {
			logger.LegacyPrintf("service.billing_cache", "Warning: skipped fenced team balance publish for team %d after DB read failure: %v", teamID, err)
			return
		}
		if dbBalance > balance || s.currentLocalTeamBalanceGen(teamID) != localGen {
			return
		}
		targetBalance = dbBalance
	}
	if hasRedisGen {
		if atMostGenCache, ok := s.cache.(TeamBalanceAtMostGenerationCache); ok {
			if err := atMostGenCache.SetTeamBalanceAtMostAtGeneration(ctx, teamID, targetBalance, redisGen); err != nil {
				logger.LegacyPrintf("service.billing_cache", "Warning: generation-fenced team balance update failed for team %d: %v", teamID, err)
			}
			return
		}
	}
	if s.currentLocalTeamBalanceGen(teamID) != localGen {
		return
	}
	if err := teamCache.SetTeamBalanceAtMost(ctx, teamID, targetBalance); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: monotonic team balance cache update failed for team %d: %v", teamID, err)
	}
}

// QueueSetTeamBalance publishes the authoritative post-billing balance for a team.
func (s *BillingCacheService) QueueSetTeamBalance(teamID int64, balance float64) {
	if s == nil || teamID <= 0 || s.cache == nil {
		return
	}
	s.bumpLocalTeamBalanceGen(teamID)
	localGen := s.currentLocalTeamBalanceGen(teamID)
	var redisGen int64
	var hasRedisGen bool
	var genReadFailed bool
	if genCache, ok := s.cache.(TeamBalanceGenerationCache); ok {
		genCtx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
		if g, err := genCache.GetTeamBalanceGeneration(genCtx, teamID); err == nil {
			redisGen = g
			hasRedisGen = true
		} else {
			genReadFailed = true
		}
		cancel()
	}
	if genReadFailed {
		return
	}
	if s.enqueueCacheWrite(cacheWriteTask{
		kind:            cacheWriteSetTeamBalance,
		teamID:          teamID,
		balance:         balance,
		authoritative:   true,
		localTeamBalGen: localGen,
		redisTeamBalGen: redisGen,
		hasRedisTeamGen: hasRedisGen,
	}) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
	defer cancel()
	s.setTeamBalanceCacheAtMostFenced(ctx, teamID, balance, localGen, redisGen, hasRedisGen)
}

// DeductTeamBalanceCache synchronously deducts amount from billing:team_balance:{teamID}.
func (s *BillingCacheService) DeductTeamBalanceCache(ctx context.Context, teamID int64, amount float64) error {
	if s == nil || teamID <= 0 || s.cache == nil {
		return nil
	}
	s.bumpLocalTeamBalanceGen(teamID)
	teamCache, ok := s.cache.(TeamBalanceCache)
	if !ok {
		return nil
	}
	return teamCache.DeductTeamBalance(ctx, teamID, amount)
}

// QueueDeductTeamBalance asynchronously deducts amount from the team balance cache.
func (s *BillingCacheService) QueueDeductTeamBalance(teamID int64, amount float64) {
	if s == nil || teamID <= 0 || s.cache == nil {
		return
	}
	s.bumpLocalTeamBalanceGen(teamID)
	if s.enqueueCacheWrite(cacheWriteTask{
		kind:   cacheWriteDeductTeamBalance,
		teamID: teamID,
		amount: amount,
	}) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
	defer cancel()
	if err := s.DeductTeamBalanceCache(ctx, teamID, amount); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: deduct team balance cache fallback failed for team %d: %v", teamID, err)
	}
}

func (s *BillingCacheService) queueInvalidateTeamBalance(teamID int64) {
	if s == nil || teamID <= 0 || s.cache == nil {
		return
	}
	s.bumpLocalTeamBalanceGen(teamID)
	if s.enqueueCacheWrite(cacheWriteTask{
		kind:   cacheWriteInvalidateTeamBalance,
		teamID: teamID,
	}) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
	defer cancel()
	_ = s.InvalidateTeamBalance(ctx, teamID)
}

func (s *BillingCacheService) deductTeamBalanceCacheRelative(ctx context.Context, teamID int64, amount float64, logTag string) {
	if s == nil || teamID <= 0 || amount <= 0 {
		return
	}
	if s.InflightReservationEnabled() {
		if err := s.DeductTeamBalanceCache(ctx, teamID, amount); err == nil {
			return
		} else {
			// DeductTeamBalanceCache is relative: an ambiguous error may have already
			// deducted Redis, so never retry as another relative deduction. Reconcile
			// via invalidation instead (preserving unsettled charges on DB reload).
			logger.LegacyPrintf(logTag, "Warning: sync deduct team balance cache failed for team %d, reconciling via invalidation: %v", teamID, err)
			s.queueInvalidateTeamBalance(teamID)
			return
		}
	}
	s.QueueDeductTeamBalance(teamID, amount)
}

// InvalidateTeamBalance deletes the cached balance for teamID (and implements TeamPlatformHooks' invalidator).
func (s *BillingCacheService) InvalidateTeamBalance(ctx context.Context, teamID int64) error {
	if s == nil || teamID <= 0 || s.cache == nil {
		return nil
	}
	s.bumpLocalTeamBalanceGen(teamID)
	teamCache, ok := s.cache.(TeamBalanceCache)
	if !ok {
		return nil
	}
	if err := teamCache.InvalidateTeamBalance(ctx, teamID); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: invalidate team balance cache failed for team %d: %v", teamID, err)
		return err
	}
	return nil
}

func (s *BillingCacheService) checkTeamBillingEligibility(ctx context.Context, apiKey *APIKey, group *Group) error {
	if apiKey == nil || apiKey.TeamID == nil || *apiKey.TeamID <= 0 {
		return ErrTeamNotMember
	}
	if group != nil && group.IsSubscriptionType() {
		return ErrTeamSubscriptionDenied
	}
	if apiKey.Team == nil || !apiKey.Team.IsActive() {
		return ErrTeamDisabled
	}
	if apiKey.TeamMember == nil || !apiKey.TeamMember.IsActive() {
		return ErrTeamNotMember
	}
	if apiKey.TeamMember.IsQuotaExhausted() {
		return ErrTeamMemberQuotaExhausted
	}
	if apiKey.Team.IsBudgetExhausted() {
		return ErrTeamBudgetExhausted
	}
	return s.checkTeamBalanceEligibility(ctx, *apiKey.TeamID)
}

func (s *BillingCacheService) checkTeamBalanceEligibility(ctx context.Context, teamID int64) error {
	var ownHold float64
	if ctx != nil && (s.cfg == nil || s.BalanceHoldEnabled(ctx)) {
		if keyID, ok := ctx.Value(apiKeyRouteBalanceEligibilityKey{}).(int64); ok {
			if guard, exists := BalancePreauthorizationGuardFromContext(ctx); exists && guard.core != nil {
				guard.core.mu.Lock()
				if guard.core.apiKeyID == keyID && guard.core.teamID != nil && *guard.core.teamID == teamID &&
					guard.core.ownerToken == guard.ownerToken && guard.core.terminalState == balancePreauthorizationGuardActive {
					defer guard.core.mu.Unlock()
					ownHold = guard.core.holdAmount
				} else {
					guard.core.mu.Unlock()
				}
			}
		}
	}

	var balance float64
	var err error
	if s.teamRepo != nil || s.cache != nil {
		balance, err = s.GetTeamBalance(ctx, teamID)
	}
	if err != nil {
		if s.circuitBreaker != nil {
			s.circuitBreaker.OnFailure(err)
		}
		logger.LegacyPrintf("service.billing_cache", "ALERT: billing team balance check failed for team %d: %v", teamID, err)
		return ErrBillingServiceUnavailable.WithCause(err)
	}
	if s.circuitBreaker != nil {
		s.circuitBreaker.OnSuccess()
	}

	if ownHold > 0 {
		balance = QuantizeUsageBillingAmount(balance + ownHold)
	}
	if s.balanceBelowEligibilityThreshold(balance) {
		return ErrInsufficientTeamBalance
	}
	return nil
}
