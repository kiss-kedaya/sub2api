package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	gocache "github.com/patrickmn/go-cache"
	"golang.org/x/sync/singleflight"
)

type userGroupRateResolver struct {
	repo           UserGroupRateRepository
	cache          *gocache.Cache
	cacheTTL       time.Duration
	sf             *singleflight.Group
	logComponent   string
	subsiteService *SubsiteService
}

func (r *userGroupRateResolver) SetSubsiteService(subsiteService *SubsiteService) {
	if r == nil {
		return
	}
	r.subsiteService = subsiteService
}

func newUserGroupRateResolver(repo UserGroupRateRepository, cache *gocache.Cache, cacheTTL time.Duration, sf *singleflight.Group, logComponent string) *userGroupRateResolver {
	if cacheTTL <= 0 {
		cacheTTL = defaultUserGroupRateCacheTTL
	}
	if cache == nil {
		cache = gocache.New(cacheTTL, time.Minute)
	}
	if logComponent == "" {
		logComponent = "service.gateway"
	}
	if sf == nil {
		sf = &singleflight.Group{}
	}

	return &userGroupRateResolver{
		repo:         repo,
		cache:        cache,
		cacheTTL:     cacheTTL,
		sf:           sf,
		logComponent: logComponent,
	}
}

func (r *userGroupRateResolver) Resolve(ctx context.Context, userID, groupID int64, groupDefaultMultiplier float64) float64 {
	rate, _ := r.ResolveWithSubsiteMeta(ctx, nil, nil, userID, groupID, groupDefaultMultiplier)
	return rate
}

// ResolveWithSubsiteMeta resolves the authoritative rate multiplier together with
// any frozen subsite pricing resolution so billing settlement never re-reads live
// subsite markups and loaded main-site users short-circuit without PG lookups.
func (r *userGroupRateResolver) ResolveWithSubsiteMeta(ctx context.Context, user *User, group *Group, userID, groupID int64, groupDefaultMultiplier float64) (float64, SubsiteRateResolution) {
	fallback := SubsiteRateResolution{
		Applied:       false,
		EffectiveRate: groupDefaultMultiplier,
		FloorRate:     groupDefaultMultiplier,
	}
	if r == nil || userID <= 0 || groupID <= 0 {
		return groupDefaultMultiplier, fallback
	}

	if r.subsiteService != nil {
		res := r.subsiteService.ResolveSubsiteRate(ctx, user, group, userID, groupID, groupDefaultMultiplier)
		if res.Applied {
			return res.EffectiveRate, res
		}
	}

	key := fmt.Sprintf("%d:%d", userID, groupID)
	if r.cache != nil {
		if cached, ok := r.cache.Get(key); ok {
			if multiplier, castOK := cached.(float64); castOK {
				userGroupRateCacheHitTotal.Add(1)
				return multiplier, SubsiteRateResolution{EffectiveRate: multiplier, FloorRate: multiplier}
			}
		}
	}
	if r.repo == nil {
		return groupDefaultMultiplier, fallback
	}
	userGroupRateCacheMissTotal.Add(1)

	value, err, shared := r.sf.Do(key, func() (any, error) {
		if r.cache != nil {
			if cached, ok := r.cache.Get(key); ok {
				if multiplier, castOK := cached.(float64); castOK {
					userGroupRateCacheHitTotal.Add(1)
					return multiplier, nil
				}
			}
		}

		userGroupRateCacheLoadTotal.Add(1)
		userRate, repoErr := r.repo.GetByUserAndGroup(ctx, userID, groupID)
		if repoErr != nil {
			return nil, repoErr
		}

		multiplier := groupDefaultMultiplier
		if userRate != nil {
			multiplier = *userRate
		}
		if r.cache != nil {
			r.cache.Set(key, multiplier, r.cacheTTL)
		}
		return multiplier, nil
	})
	if shared {
		userGroupRateCacheSFSharedTotal.Add(1)
	}
	if err != nil {
		userGroupRateCacheFallbackTotal.Add(1)
		logger.LegacyPrintf(r.logComponent, "get user group rate failed, fallback to group default: user=%d group=%d err=%v", userID, groupID, err)
		return groupDefaultMultiplier, fallback
	}

	multiplier, ok := value.(float64)
	if !ok {
		userGroupRateCacheFallbackTotal.Add(1)
		return groupDefaultMultiplier, fallback
	}
	return multiplier, SubsiteRateResolution{EffectiveRate: multiplier, FloorRate: multiplier}
}

// ResolveSnapshotOnly returns a user-specific multiplier only when it is
// already present in the process-local cache. It deliberately never invokes
// the repository. Scheduler/profit admission uses this variant on the
// snapshot-authoritative request path so a cold user×group override cannot
// turn an otherwise database-free model request into a PostgreSQL query.
// Billing paths must continue to use Resolve, which may perform the explicit
// durable lookup needed to calculate the final charge.
func (r *userGroupRateResolver) ResolveSnapshotOnly(userID, groupID int64, groupDefaultMultiplier float64) float64 {
	if r == nil || userID <= 0 || groupID <= 0 {
		return groupDefaultMultiplier
	}
	if r.subsiteService != nil {
		if rate, applied := r.subsiteService.ResolveSubsiteRateSnapshotOnly(userID, groupID, groupDefaultMultiplier); applied {
			return rate
		}
	}
	key := fmt.Sprintf("%d:%d", userID, groupID)
	if r.cache != nil {
		if cached, ok := r.cache.Get(key); ok {
			if multiplier, castOK := cached.(float64); castOK {
				userGroupRateCacheHitTotal.Add(1)
				return multiplier
			}
		}
	}
	return groupDefaultMultiplier
}
