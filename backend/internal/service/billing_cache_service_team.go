package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

const (
	teamBalanceInvalidationRetryInitialBackoff = 50 * time.Millisecond
	teamBalanceInvalidationRetryMaxBackoff     = 5 * time.Second
	teamBalanceInvalidationMaxRetries          = 30
)

type teamBalanceInvalidationRetry struct {
	rev           uint64
	attempts      int
	nextAttemptAt time.Time
}

type teamBalanceInvalidationDueItem struct {
	teamID int64
	rev    uint64
}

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

	// Capture both local and Redis generations BEFORE joining singleflight so a load
	// started before a wallet invalidation cannot share its stale result with requests
	// arriving in a newer generation, while same-generation requests stay deduplicated.
	localGen := s.currentLocalTeamBalanceGen(teamID)
	var redisGen int64
	var hasRedisGen bool
	var genReadFailed bool
	if genCache, ok := s.cache.(TeamBalanceGenerationCache); ok && s.cache != nil {
		genCtx, genCancel := context.WithTimeout(context.Background(), balanceLoadTimeout)
		if g, genErr := genCache.GetTeamBalanceGeneration(genCtx, teamID); genErr == nil {
			redisGen = g
			hasRedisGen = true
		} else {
			genReadFailed = true
		}
		genCancel()
	}

	if genReadFailed {
		loadCtx, cancel := context.WithTimeout(context.Background(), balanceLoadTimeout)
		defer cancel()
		return s.getTeamBalanceFromDB(loadCtx, teamID)
	}

	flightKey := strconv.FormatInt(teamID, 10) + ":" + strconv.FormatInt(localGen, 10)
	if hasRedisGen {
		flightKey += ":" + strconv.FormatInt(redisGen, 10)
	}

	value, err, _ := s.teamBalanceLoadSF.Do(flightKey, func() (any, error) {
		loadCtx, cancel := context.WithTimeout(context.Background(), balanceLoadTimeout)
		defer cancel()

		balance, err := s.getTeamBalanceFromDB(loadCtx, teamID)
		if err != nil {
			return nil, err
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
	localGen := s.currentLocalTeamBalanceGen(teamID)
	teamCache, ok := s.cache.(TeamBalanceCache)
	if !ok || s.cache == nil {
		return
	}
	// Capture the Redis generation BEFORE reading PostgreSQL so a deposit +
	// invalidation that commits between the DB read and cache publish rejects the
	// stale exhausted balance, while an unchanged generation still publishes
	// synchronously.
	var redisGen int64
	var hasRedisGen bool
	if genCache, ok := s.cache.(TeamBalanceGenerationCache); ok {
		g, genErr := genCache.GetTeamBalanceGeneration(ctx, teamID)
		if genErr != nil {
			logger.LegacyPrintf("service.billing_cache", "Warning: skipped unfenced synchronous team balance publish for team %d after generation read failure, scheduling reconciliation invalidation: %v", teamID, genErr)
			s.scheduleTeamBalanceReconcileInvalidation(teamID)
			return
		}
		redisGen = g
		hasRedisGen = true
	}

	targetBalance := balance
	if s.teamRepo != nil {
		dbBalance, err := s.getTeamBalanceFromDB(ctx, teamID)
		if err != nil {
			logger.LegacyPrintf("service.billing_cache", "Warning: skipped team balance monotonic publish for team %d after DB read failure, scheduling reconciliation invalidation: %v", teamID, err)
			s.scheduleTeamBalanceReconcileInvalidation(teamID)
			return
		}
		if dbBalance > balance || s.currentLocalTeamBalanceGen(teamID) != localGen {
			// A newer deposit/credit raised the ledger balance above our snapshot; never restore the older lower balance.
			return
		}
		targetBalance = dbBalance
	}
	if hasRedisGen {
		if atMostGenCache, ok := s.cache.(TeamBalanceAtMostGenerationCache); ok {
			if err := atMostGenCache.SetTeamBalanceAtMostAtGeneration(ctx, teamID, targetBalance, redisGen); err != nil {
				logger.LegacyPrintf("service.billing_cache", "Warning: generation-fenced synchronous team balance publish failed for team %d, scheduling reconciliation invalidation: %v", teamID, err)
				s.scheduleTeamBalanceReconcileInvalidation(teamID)
			}
			return
		}
	}
	if s.currentLocalTeamBalanceGen(teamID) != localGen {
		return
	}
	if err := teamCache.SetTeamBalanceAtMost(ctx, teamID, targetBalance); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: monotonic team balance cache update failed for team %d, scheduling reconciliation invalidation: %v", teamID, err)
		s.scheduleTeamBalanceReconcileInvalidation(teamID)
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
			logger.LegacyPrintf("service.billing_cache", "Warning: skipped fenced team balance publish for team %d after DB read failure, scheduling reconciliation invalidation: %v", teamID, err)
			s.scheduleTeamBalanceReconcileInvalidation(teamID)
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
				logger.LegacyPrintf("service.billing_cache", "Warning: generation-fenced team balance update failed for team %d, scheduling reconciliation invalidation: %v", teamID, err)
				s.scheduleTeamBalanceReconcileInvalidation(teamID)
			}
			return
		}
	}
	if s.currentLocalTeamBalanceGen(teamID) != localGen {
		return
	}
	if err := teamCache.SetTeamBalanceAtMost(ctx, teamID, targetBalance); err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: monotonic team balance cache update failed for team %d, scheduling reconciliation invalidation: %v", teamID, err)
		s.scheduleTeamBalanceReconcileInvalidation(teamID)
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
		// Keep unfenced writes disabled, but schedule retryable invalidation so a
		// pre-charge cached balance cannot remain eligible indefinitely.
		s.scheduleTeamBalanceReconcileInvalidation(teamID)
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
		logger.LegacyPrintf("service.billing_cache", "Warning: deduct team balance cache fallback failed for team %d, scheduling reconciliation invalidation: %v", teamID, err)
		s.scheduleTeamBalanceReconcileInvalidation(teamID)
	}
}

func (s *BillingCacheService) scheduleTeamBalanceReconcileInvalidation(teamID int64) {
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
	if err := s.InvalidateTeamBalance(ctx, teamID); err != nil {
		s.markTeamBalanceInvalidationRetry(teamID)
	}
}

func teamBalanceInvalidationRetryDelay(attempts int) time.Duration {
	if attempts <= 1 {
		return teamBalanceInvalidationRetryInitialBackoff
	}
	delay := teamBalanceInvalidationRetryInitialBackoff
	for i := 1; i < attempts; i++ {
		if delay >= teamBalanceInvalidationRetryMaxBackoff {
			return teamBalanceInvalidationRetryMaxBackoff
		}
		delay *= 2
	}
	if delay > teamBalanceInvalidationRetryMaxBackoff {
		return teamBalanceInvalidationRetryMaxBackoff
	}
	return delay
}

func (s *BillingCacheService) markTeamBalanceInvalidationRetry(teamID int64) {
	if s == nil || teamID <= 0 || s.stopped.Load() {
		return
	}
	now := time.Now()
	s.teamRetryMu.Lock()
	if s.teamRetryPending == nil {
		s.teamRetryPending = make(map[int64]teamBalanceInvalidationRetry)
	}
	s.teamRetryNextRev++
	entry := s.teamRetryPending[teamID]
	entry.rev = s.teamRetryNextRev
	entry.attempts = 1
	entry.nextAttemptAt = now.Add(teamBalanceInvalidationRetryDelay(1))
	s.teamRetryPending[teamID] = entry
	wakeCh := s.teamRetryWakeCh
	s.teamRetryMu.Unlock()
	if wakeCh != nil {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
}

func (s *BillingCacheService) clearTeamBalanceInvalidationRetry(teamID int64, rev uint64) {
	if s == nil || teamID <= 0 || rev == 0 {
		return
	}
	s.teamRetryMu.Lock()
	if entry, ok := s.teamRetryPending[teamID]; ok && entry.rev == rev {
		delete(s.teamRetryPending, teamID)
	}
	s.teamRetryMu.Unlock()
}

func (s *BillingCacheService) teamBalanceInvalidationReconciler(stopCh <-chan struct{}, wakeCh <-chan struct{}) {
	defer s.cacheWriteWg.Done()
	var timer *time.Timer
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
		}
	}
	defer stopTimer()

	for {
		due, _ := s.collectDueTeamBalanceInvalidations(time.Now())
		for _, item := range due {
			if s.stopped.Load() {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
			err := s.invalidateTeamBalanceAtRevision(ctx, item.teamID, item.rev)
			cancel()
			if err != nil {
				s.rescheduleTeamBalanceInvalidationRetry(item.teamID, item.rev, err)
			}
		}

		_, nextWait := s.collectDueTeamBalanceInvalidations(time.Now())
		stopTimer()
		if nextWait < 0 {
			select {
			case <-stopCh:
				return
			case <-wakeCh:
			}
			continue
		}
		if nextWait == 0 {
			select {
			case <-stopCh:
				return
			default:
				continue
			}
		}
		timer = time.NewTimer(nextWait)
		select {
		case <-stopCh:
			return
		case <-wakeCh:
		case <-timer.C:
		}
	}
}

func (s *BillingCacheService) collectDueTeamBalanceInvalidations(now time.Time) ([]teamBalanceInvalidationDueItem, time.Duration) {
	s.teamRetryMu.Lock()
	defer s.teamRetryMu.Unlock()
	if len(s.teamRetryPending) == 0 {
		return nil, -1
	}
	var due []teamBalanceInvalidationDueItem
	var minWait time.Duration = -1
	for teamID, entry := range s.teamRetryPending {
		if !entry.nextAttemptAt.After(now) {
			due = append(due, teamBalanceInvalidationDueItem{teamID: teamID, rev: entry.rev})
			continue
		}
		wait := entry.nextAttemptAt.Sub(now)
		if minWait < 0 || wait < minWait {
			minWait = wait
		}
	}
	if len(due) > 0 {
		return due, 0
	}
	return nil, minWait
}

func (s *BillingCacheService) rescheduleTeamBalanceInvalidationRetry(teamID int64, rev uint64, cause error) {
	now := time.Now()
	s.teamRetryMu.Lock()
	defer s.teamRetryMu.Unlock()
	entry, exists := s.teamRetryPending[teamID]
	if !exists || entry.rev != rev {
		return
	}
	entry.attempts++
	if entry.attempts > teamBalanceInvalidationMaxRetries {
		delete(s.teamRetryPending, teamID)
		logger.LegacyPrintf("service.billing_cache", "Warning: team balance reconciliation invalidation exhausted %d retries for team %d: %v", teamBalanceInvalidationMaxRetries, teamID, cause)
		return
	}
	entry.nextAttemptAt = now.Add(teamBalanceInvalidationRetryDelay(entry.attempts))
	s.teamRetryPending[teamID] = entry
}

func (s *BillingCacheService) deductTeamBalanceCacheRelative(ctx context.Context, teamID int64, amount float64, logTag string) {
	if s == nil || teamID <= 0 || amount <= 0 {
		return
	}
	// When the team repository is available, reconcile from the authoritative effective
	// DB balance (which already includes this committed charge and any unsettled holds)
	// under a generation fence instead of subtracting a blind relative delta. Otherwise,
	// a concurrent cache fill that already read the post-charge effective balance would
	// have the same charge subtracted twice.
	if s.teamRepo != nil {
		s.bumpLocalTeamBalanceGen(teamID)
		localGen := s.currentLocalTeamBalanceGen(teamID)
		var redisGen int64
		var hasRedisGen bool
		if genCache, ok := s.cache.(TeamBalanceGenerationCache); ok && s.cache != nil {
			genCtx, genCancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
			g, genErr := genCache.GetTeamBalanceGeneration(genCtx, teamID)
			genCancel()
			if genErr != nil {
				logger.LegacyPrintf(logTag, "Warning: team balance generation read failed during post-charge reconciliation for team %d, scheduling invalidation: %v", teamID, genErr)
				s.scheduleTeamBalanceReconcileInvalidation(teamID)
				return
			}
			redisGen = g
			hasRedisGen = true
		}

		effectiveBalance, dbErr := s.getTeamBalanceFromDB(ctx, teamID)
		if dbErr != nil {
			logger.LegacyPrintf(logTag, "Warning: team effective balance read failed during post-charge reconciliation for team %d, scheduling invalidation: %v", teamID, dbErr)
			s.scheduleTeamBalanceReconcileInvalidation(teamID)
			return
		}
		if s.balanceBelowEligibilityThreshold(effectiveBalance) || s.InflightReservationEnabled() {
			s.setTeamBalanceCacheAtMostFenced(ctx, teamID, effectiveBalance, localGen, redisGen, hasRedisGen)
			return
		}
		if s.enqueueCacheWrite(cacheWriteTask{
			kind:            cacheWriteSetTeamBalance,
			teamID:          teamID,
			balance:         effectiveBalance,
			authoritative:   true,
			localTeamBalGen: localGen,
			redisTeamBalGen: redisGen,
			hasRedisTeamGen: hasRedisGen,
		}) {
			return
		}
		writeCtx, writeCancel := context.WithTimeout(context.Background(), cacheWriteTimeout)
		defer writeCancel()
		s.setTeamBalanceCacheAtMostFenced(writeCtx, teamID, effectiveBalance, localGen, redisGen, hasRedisGen)
		return
	}

	if s.InflightReservationEnabled() {
		if err := s.DeductTeamBalanceCache(ctx, teamID, amount); err == nil {
			return
		} else {
			// DeductTeamBalanceCache is relative: an ambiguous error may have already
			// deducted Redis, so never retry as another relative deduction. Reconcile
			// via retryable invalidation instead (preserving unsettled charges on DB reload).
			logger.LegacyPrintf(logTag, "Warning: sync deduct team balance cache failed for team %d, reconciling via invalidation: %v", teamID, err)
			s.scheduleTeamBalanceReconcileInvalidation(teamID)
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
	// Snapshot the currently pending retry revision BEFORE hitting Redis so a
	// newer invalidation retry registered concurrently while this call is in flight
	// can never be cleared when this earlier attempt finishes.
	var capturedRev uint64
	s.teamRetryMu.Lock()
	if entry, ok := s.teamRetryPending[teamID]; ok {
		capturedRev = entry.rev
	}
	s.teamRetryMu.Unlock()
	return s.invalidateTeamBalanceAtRevision(ctx, teamID, capturedRev)
}

func (s *BillingCacheService) invalidateTeamBalanceAtRevision(ctx context.Context, teamID int64, ownedRev uint64) error {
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
	if ownedRev > 0 {
		s.clearTeamBalanceInvalidationRetry(teamID, ownedRev)
	}
	return nil
}

const defaultInflightBalanceFenceTTL = 15 * time.Second

func generateInflightFenceToken() (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// AcquireTeamInflightBalanceFence atomically verifies no unexpired team in-flight
// reservation exists and installs a short-lived fence blocking concurrent admissions
// until the returned release callback runs. Falls back to HasActiveTeamInflightBalance
// when the underlying cache does not implement TeamInflightBalanceFence.
func (s *BillingCacheService) AcquireTeamInflightBalanceFence(ctx context.Context, teamID int64, ttl time.Duration) (bool, func(), error) {
	noop := func() {}
	if s == nil || s.cache == nil || teamID <= 0 {
		return true, noop, nil
	}
	if ttl <= 0 {
		ttl = defaultInflightBalanceFenceTTL
	}
	if fence, ok := s.cache.(TeamInflightBalanceFence); ok {
		token, err := generateInflightFenceToken()
		if err != nil {
			return false, noop, fmt.Errorf("generate team inflight fence token: %w", err)
		}
		acquired, err := fence.AcquireTeamInflightBalanceFence(ctx, teamID, token, ttl)
		if err != nil || !acquired {
			return acquired, noop, err
		}
		var once sync.Once
		release := func() {
			once.Do(func() {
				relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inflightReservationReleaseTimeout)
				defer cancel()
				if relErr := fence.ReleaseTeamInflightBalanceFence(relCtx, teamID, token); relErr != nil {
					logger.LegacyPrintf("service.billing_cache", "Warning: release team inflight fence failed for team %d: %v", teamID, relErr)
				}
			})
		}
		return true, release, nil
	}
	active, err := s.HasActiveTeamInflightBalance(ctx, teamID)
	if err != nil {
		return false, noop, err
	}
	return !active, noop, nil
}

// AcquireUserInflightBalanceFence atomically verifies no unexpired user in-flight
// reservation exists and installs a short-lived fence blocking concurrent admissions
// until the returned release callback runs. Falls back to HasActiveUserInflightBalance
// when the underlying cache does not implement InflightBalanceFence.
func (s *BillingCacheService) AcquireUserInflightBalanceFence(ctx context.Context, userID int64, ttl time.Duration) (bool, func(), error) {
	noop := func() {}
	if s == nil || s.cache == nil || userID <= 0 {
		return true, noop, nil
	}
	if ttl <= 0 {
		ttl = defaultInflightBalanceFenceTTL
	}
	if fence, ok := s.cache.(InflightBalanceFence); ok {
		token, err := generateInflightFenceToken()
		if err != nil {
			return false, noop, fmt.Errorf("generate user inflight fence token: %w", err)
		}
		acquired, err := fence.AcquireInflightBalanceFence(ctx, userID, token, ttl)
		if err != nil || !acquired {
			return acquired, noop, err
		}
		var (
			stopRenew   chan struct{}
			renewDone   chan struct{}
			cancelRenew context.CancelFunc
		)
		if renewer, ok := s.cache.(InflightBalanceFenceRenewer); ok && renewer != nil {
			interval := ttl / 3
			if interval <= 0 {
				interval = time.Millisecond
			}
			stopRenew = make(chan struct{})
			renewDone = make(chan struct{})
			var renewBaseCtx context.Context
			renewBaseCtx, cancelRenew = context.WithCancel(context.WithoutCancel(nonNilContext(ctx)))
			go func() {
				defer close(renewDone)
				ticker := time.NewTicker(interval)
				defer ticker.Stop()
				for {
					select {
					case <-stopRenew:
						return
					case <-ticker.C:
						callCtx, cancel := context.WithTimeout(renewBaseCtx, inflightReservationRenewTimeout)
						renewed, renewErr := renewer.RenewInflightBalanceFence(callCtx, userID, token, ttl)
						cancel()
						if renewErr != nil {
							if renewBaseCtx.Err() != nil {
								return
							}
							logger.LegacyPrintf("service.billing_cache", "Warning: renew user inflight fence failed for user %d: %v", userID, renewErr)
							continue
						}
						if !renewed {
							return
						}
					}
				}
			}()
		}
		var once sync.Once
		release := func() {
			once.Do(func() {
				if cancelRenew != nil {
					cancelRenew()
				}
				if stopRenew != nil {
					close(stopRenew)
					<-renewDone
				}
				relCtx, cancel := context.WithTimeout(context.WithoutCancel(nonNilContext(ctx)), inflightReservationReleaseTimeout)
				defer cancel()
				if relErr := fence.ReleaseInflightBalanceFence(relCtx, userID, token); relErr != nil {
					logger.LegacyPrintf("service.billing_cache", "Warning: release user inflight fence failed for user %d: %v", userID, relErr)
				}
			})
		}
		return true, release, nil
	}
	active, err := s.HasActiveUserInflightBalance(ctx, userID)
	if err != nil {
		return false, noop, err
	}
	return !active, noop, nil
}

// HasActiveTeamInflightBalance reports whether Redis holds any unexpired
// in-flight balance reservation for teamID.
func (s *BillingCacheService) HasActiveTeamInflightBalance(ctx context.Context, teamID int64) (bool, error) {
	if s == nil || s.cache == nil || teamID <= 0 {
		return false, nil
	}
	checker, ok := s.cache.(TeamInflightBalanceActivityChecker)
	if !ok {
		return false, nil
	}
	return checker.HasActiveTeamInflightBalance(ctx, teamID)
}

// HasActiveUserInflightBalance reports whether Redis holds any unexpired
// in-flight balance reservation for userID.
func (s *BillingCacheService) HasActiveUserInflightBalance(ctx context.Context, userID int64) (bool, error) {
	if s == nil || s.cache == nil || userID <= 0 {
		return false, nil
	}
	checker, ok := s.cache.(InflightBalanceActivityChecker)
	if !ok {
		return false, nil
	}
	return checker.HasActiveInflightBalance(ctx, userID)
}

// RetireTeamLiveBalanceIfIdle removes a dissolved team's persistent Redis live
// wallet when no active holds remain. Best-effort post-commit cleanup.
func (s *BillingCacheService) RetireTeamLiveBalanceIfIdle(ctx context.Context, teamID int64) {
	if s == nil || s.cache == nil || teamID <= 0 {
		return
	}
	retirer, ok := s.cache.(teamLiveBalanceRetirer)
	if !ok {
		return
	}
	retireCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cacheWriteTimeout)
	defer cancel()
	res, err := retirer.RetireTeamLiveBalanceIfIdle(retireCtx, teamID)
	if err != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: retire team live balance failed for team %d: %v", teamID, err)
		return
	}
	if res.Outcome == LiveBalanceOutcomeConflict {
		logger.LegacyPrintf("service.billing_cache", "Warning: retire team live balance deferred due to active holds for team %d", teamID)
	}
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
