package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/shopspring/decimal"
)

const (
	// subsiteBonusBalanceCacheTTL bounds Redis cache residency for subsite_bonus_wallets.balance.
	// Short TTL limits blast radius even if an out-of-band DB change bypasses invalidation,
	// while eliminating synchronous PostgreSQL SELECTs on hot bonus_only gateway & /auth/me paths.
	subsiteBonusBalanceCacheTTL = 15 * time.Second

	subsiteBonusBalanceInvalidateTimeout = 3 * time.Second
)

// SubsiteBonusBalanceCache is an optional extension on BillingCache that caches
// subsite_bonus_wallets.balance in cluster-shared Redis (never process-local L1)
// with an atomic invalidation epoch to prevent stale pre-commit DB reads from
// repopulating the cache after a debit, redeem, or clawback commits.
type SubsiteBonusBalanceCache interface {
	GetSubsiteBonusBalance(ctx context.Context, subsiteID, userID int64) (balance decimal.Decimal, found bool, err error)
	GetSubsiteBonusBalanceEpoch(ctx context.Context, subsiteID, userID int64) (int64, error)
	SetSubsiteBonusBalanceIfEpoch(ctx context.Context, subsiteID, userID int64, balance decimal.Decimal, expectedEpoch int64, ttl time.Duration) (bool, error)
	InvalidateSubsiteBonusBalanceAtomic(ctx context.Context, subsiteID, userID int64) error
}

// GetSubsiteBonusBalance reads subsite_bonus_wallets.balance using the short-TTL
// cluster-shared Redis cache when available, falling back to PostgreSQL under
// singleflight on cache miss or Redis error. Always fails closed when the
// backing repository is unavailable or returns an error.
func (s *BillingCacheService) GetSubsiteBonusBalance(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error) {
	if s == nil {
		return decimal.Zero, ErrBillingServiceUnavailable
	}
	return s.getSubsiteBonusBalanceWithRepo(ctx, s.subsiteBonusRepo, subsiteID, userID, false)
}

// GetSubsiteBonusBalanceFresh reads subsite_bonus_wallets.balance directly from
// PostgreSQL, bypassing Redis cache (used by /auth/me?fresh=1 and explicit fresh reads).
func (s *BillingCacheService) GetSubsiteBonusBalanceFresh(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error) {
	if s == nil {
		return decimal.Zero, ErrBillingServiceUnavailable
	}
	return s.getSubsiteBonusBalanceWithRepo(ctx, s.subsiteBonusRepo, subsiteID, userID, true)
}

func (s *BillingCacheService) getSubsiteBonusBalanceWithRepo(
	ctx context.Context,
	repo SubsiteBonusRepository,
	subsiteID, userID int64,
	bypassCache bool,
) (decimal.Decimal, error) {
	if subsiteID <= 0 || userID <= 0 {
		return decimal.Zero, nil
	}
	if repo == nil {
		return decimal.Zero, ErrBillingServiceUnavailable
	}
	ctx = nonNilContext(ctx)
	if ctx.Err() != nil {
		return decimal.Zero, ctx.Err()
	}
	if bypassCache || s == nil || s.cache == nil {
		return repo.GetBalance(ctx, subsiteID, userID)
	}
	bbCache, hasCache := s.cache.(SubsiteBonusBalanceCache)
	if !hasCache || bbCache == nil {
		return repo.GetBalance(ctx, subsiteID, userID)
	}

	cachedBal, found, cacheErr := bbCache.GetSubsiteBonusBalance(ctx, subsiteID, userID)
	if cacheErr == nil && found {
		if s.circuitBreaker != nil {
			s.circuitBreaker.OnSuccess()
		}
		return cachedBal, nil
	}
	if cacheErr != nil {
		logger.LegacyPrintf("service.billing_cache", "Warning: subsite bonus balance cache read failed subsite=%d user=%d (falling back to DB): %v", subsiteID, userID, cacheErr)
	}

	sfKey := fmt.Sprintf("subsite_bonus:%d:%d", subsiteID, userID)
	val, sfErr, _ := s.bonusBalanceLoadSF.Do(sfKey, func() (any, error) {
		dbCtx, cancel := context.WithTimeout(context.Background(), balanceLoadTimeout)
		defer cancel()

		canCache := cacheErr == nil
		var epochBefore int64
		if canCache {
			ep, epErr := bbCache.GetSubsiteBonusBalanceEpoch(dbCtx, subsiteID, userID)
			if epErr != nil {
				canCache = false
			} else {
				epochBefore = ep
			}
		}

		freshBal, dbErr := repo.GetBalance(dbCtx, subsiteID, userID)
		if dbErr != nil {
			return decimal.Zero, dbErr
		}
		if canCache {
			_, _ = bbCache.SetSubsiteBonusBalanceIfEpoch(dbCtx, subsiteID, userID, freshBal, epochBefore, subsiteBonusBalanceCacheTTL)
		}
		return freshBal, nil
	})
	if sfErr != nil {
		if s.circuitBreaker != nil {
			s.circuitBreaker.OnFailure(sfErr)
		}
		return decimal.Zero, sfErr
	}
	if s.circuitBreaker != nil {
		s.circuitBreaker.OnSuccess()
	}
	if bal, ok := val.(decimal.Decimal); ok {
		return bal, nil
	}
	return decimal.Zero, ErrBillingServiceUnavailable
}

// InvalidateSubsiteBonusBalance atomically bumps the invalidation epoch and
// deletes the cached subsite bonus balance in Redis. Must be called AFTER
// committing any mutation to subsite_bonus_wallets (debit, redeem, refund,
// clawback, or disable-and-reclaim).
func (s *BillingCacheService) InvalidateSubsiteBonusBalance(ctx context.Context, subsiteID, userID int64) error {
	if s == nil || s.cache == nil || subsiteID <= 0 || userID <= 0 {
		return nil
	}
	bbCache, ok := s.cache.(SubsiteBonusBalanceCache)
	if !ok || bbCache == nil {
		return nil
	}
	baseCtx := context.WithoutCancel(nonNilContext(ctx))
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		invCtx, cancel := context.WithTimeout(baseCtx, subsiteBonusBalanceInvalidateTimeout)
		lastErr = bbCache.InvalidateSubsiteBonusBalanceAtomic(invCtx, subsiteID, userID)
		cancel()
		if lastErr == nil {
			return nil
		}
	}
	logger.LegacyPrintf("service.billing_cache", "ALERT: invalidate subsite bonus balance cache failed subsite=%d user=%d: %v", subsiteID, userID, lastErr)
	return lastErr
}

// SetBillingCacheService attaches BillingCacheService for Redis-backed subsite
// bonus balance reads and post-mutation invalidation.
func (s *SubsiteService) SetBillingCacheService(svc *BillingCacheService) {
	if s != nil {
		s.billingCacheService = svc
	}
}

// GetBonusBalanceCached reads the user's subsite bonus balance via Redis short-TTL
// cache (never process-local L1), falling back to PostgreSQL on miss/error.
func (s *SubsiteService) GetBonusBalanceCached(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error) {
	if s == nil || subsiteID <= 0 || userID <= 0 {
		return decimal.Zero, nil
	}
	if s.bonusRepo == nil {
		return decimal.Zero, nil
	}
	if s.billingCacheService != nil {
		return s.billingCacheService.getSubsiteBonusBalanceWithRepo(ctx, s.bonusRepo, subsiteID, userID, false)
	}
	return s.bonusRepo.GetBalance(nonNilContext(ctx), subsiteID, userID)
}

// GetBonusBalanceFresh reads the user's subsite bonus balance directly from
// PostgreSQL, bypassing Redis cache (for explicit ?fresh=1 / no-cache requests).
func (s *SubsiteService) GetBonusBalanceFresh(ctx context.Context, subsiteID, userID int64) (decimal.Decimal, error) {
	if s == nil || subsiteID <= 0 || userID <= 0 {
		return decimal.Zero, nil
	}
	if s.bonusRepo == nil {
		return decimal.Zero, nil
	}
	return s.bonusRepo.GetBalance(nonNilContext(ctx), subsiteID, userID)
}

// InvalidateBonusBalanceCache invalidates the Redis bonus balance cache entry
// after a committed subsite_bonus_wallets mutation.
func (s *SubsiteService) InvalidateBonusBalanceCache(ctx context.Context, subsiteID, userID int64) {
	if s == nil || s.billingCacheService == nil || subsiteID <= 0 || userID <= 0 {
		return
	}
	_ = s.billingCacheService.InvalidateSubsiteBonusBalance(ctx, subsiteID, userID)
}
